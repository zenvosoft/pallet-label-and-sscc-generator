package domain

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"zenvosoft.com/pallet-label-and-sscc-generator/internal/gs1"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/label"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/logistic"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/fault"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/store"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/printer"
)

// NewContent is what somebody puts on a pallet.
type NewContent struct {
	ItemID int64
	Lot    string
	Date   time.Time
	Cases  int // 0 = a full pallet
}

// NewPallet describes one pallet, or several equal ones.
type NewPallet struct {
	PoolID    int64
	PartnerID int64
	Order     string
	Place     string
	Gross     float64
	Count     int
	Ref       string
	Content   NewContent
}

// MaxSeries limits the pallets that are made at once.
const MaxSeries = 100

// maxContents limits the lines of a mixed pallet.
const maxContents = 50

// content checks a line against its item.
func (s *Service) content(tx *store.Tx, in NewContent) (Content, float64, error) {
	i, err := s.items.Get(tx, in.ItemID)
	if err != nil || !i.Active {
		return Content{}, 0, fault.Invalid("item_id", "Choose an item that is in use.")
	}
	if in.Cases == 0 {
		in.Cases = i.Cases
	}
	if in.Cases < 1 || in.Cases > 99_999_999 {
		return Content{}, 0, fault.Invalid("cases", "Enter the number of cases.")
	}
	if i.Lot && in.Lot == "" {
		return Content{}, 0, fault.Invalid("lot", "%s needs a lot.", i.Code)
	}
	if in.Lot != "" {
		if err := gs1.Check(gs1.Element{AI: "10", Value: in.Lot}); err != nil {
			return Content{}, 0, fault.Invalid("lot", "%s.", sentence(err))
		}
	}
	c := Content{ItemID: i.ID, Code: i.Code, Name: i.Name, GTIN: i.GTIN, Lot: in.Lot, Cases: in.Cases, Weight: i.Weight}
	switch {
	case i.Date == NoDate && !in.Date.IsZero():
		return Content{}, 0, fault.Invalid("date", "%s has no date.", i.Code)
	case i.Date != NoDate && in.Date.IsZero():
		return Content{}, 0, fault.Invalid("date", "%s needs its date.", i.Code)
	case i.Date != NoDate:
		// A barcode holds two digits of the year. Within 49 years they are clear.
		if y := in.Date.Year() - time.Now().Year(); y < -10 || y > 49 {
			return Content{}, 0, fault.Invalid("date", "The year is not possible.")
		}
		c.DateAI, c.Date = i.Date, time.Date(in.Date.Year(), in.Date.Month(), in.Date.Day(), 0, 0, 0, 0, time.UTC)
	}
	return c, i.Tare, nil
}

func (s *Service) contentsOf(tx *store.Tx, palletID int64) []Content {
	return s.contents.List(tx, func(c Content) bool { return c.PalletID == palletID })
}

// checkWeight compares weighed and calculated weight.
func checkWeight(conf Settings, gross, tare float64, contents []Content) error {
	kg := cmp.Or(gross, calculated(tare, contents))
	if kg > conf.MaxWeight {
		return fault.Invalid("gross", "The pallet weighs %.1f kg. At most %g kg are allowed.", kg, conf.MaxWeight)
	}
	want := calculated(tare, contents)
	if gross == 0 || want == 0 {
		return nil
	}
	if diff := (gross - want) / want * 100; math.Abs(diff) > conf.Tolerance {
		return fault.Invalid("gross", "Weighed %.1f kg, calculated %.1f kg: %+.1f %%. Count the cases.", gross, want, diff)
	}
	return nil
}

func (s *Service) partner(tx *store.Tx, id int64) (string, error) {
	if id == 0 {
		return "", nil
	}
	p, err := s.partners.Get(tx, id)
	if err != nil || !p.Active {
		return "", fault.Invalid("partner_id", "Choose a receiver that is in use.")
	}
	return p.Label(), nil
}

// CreatePallets numbers one or more equal pallets.
func (s *Service) CreatePallets(actor string, in NewPallet) ([]Pallet, error) {
	if in.Count < 1 || in.Count > MaxSeries {
		return nil, fault.Invalid("count", "Make 1 to %d pallets at once.", MaxSeries)
	}
	if in.Count > 1 && in.Gross > 0 {
		return nil, fault.Invalid("gross", "Each pallet has its own weight. Leave the field empty for a series.")
	}
	if in.Order != "" {
		if err := gs1.Check(gs1.Element{AI: "400", Value: in.Order}); err != nil {
			return nil, fault.Invalid("order", "%s.", sentence(err))
		}
	}
	var out []Pallet
	err := s.db.Update(func(tx *store.Tx) error {
		if in.Ref != "" {
			if p, ok := s.pallets.First(tx, func(p Pallet) bool { return p.Ref == in.Ref }); ok {
				out = []Pallet{p} // a repeated request gets its pallet again
				return nil
			}
		}
		name, err := s.partner(tx, in.PartnerID)
		if err != nil {
			return err
		}
		c, tare, err := s.content(tx, in.Content)
		if err != nil {
			return err
		}
		if err := checkWeight(s.config(tx), in.Gross, tare, []Content{c}); err != nil {
			return err
		}
		for range in.Count {
			p := Pallet{PoolID: in.PoolID, State: Building, PartnerID: in.PartnerID, Partner: name, Order: in.Order, Place: in.Place, Gross: in.Gross, Tare: tare, By: actor, Ref: in.Ref}
			if err := s.insert(tx, &p, []Content{c}); err != nil {
				return err
			}
			if len(out) == 0 { // no number is lost for a lot that fits on no label
				if _, err := drawing("a5", screenDPI, s.labelData(tx, p)); err != nil {
					return fault.Invalid("lot", "%v", err)
				}
			}
			if err := s.log.Add(tx, actor, "built", "pallet", p.ID, fmt.Sprintf("%s: %s", p.SSCC, c.brief())); err != nil {
				return err
			}
			out = append(out, p)
		}
		return nil
	})
	return out, err
}

// insert numbers a pallet and saves it with its contents.
func (s *Service) insert(tx *store.Tx, p *Pallet, contents []Content) error {
	var err error
	if p.SSCC, err = s.take(tx, p.PoolID); err != nil {
		return err
	}
	if err := s.pallets.Insert(tx, p); err != nil {
		return err
	}
	for _, c := range contents {
		c.Meta, c.PalletID = store.Meta{}, p.ID
		if err := s.contents.Insert(tx, &c); err != nil {
			return err
		}
	}
	return nil
}

// building returns a pallet whose contents may still change.
func (s *Service) building(tx *store.Tx, id int64) (Pallet, error) {
	p, err := s.pallets.Get(tx, id)
	if err != nil {
		return p, err
	}
	if !p.Open() {
		return p, fault.Invalid("", "The pallet has its label. Its contents are fixed: restack it, then the new pallet gets a new number.")
	}
	return p, nil
}

// AddContent puts more cases on a pallet without a label.
func (s *Service) AddContent(actor string, id int64, in NewContent) error {
	return s.db.Update(func(tx *store.Tx) error {
		p, err := s.building(tx, id)
		if err != nil {
			return err
		}
		c, _, err := s.content(tx, in)
		if err != nil {
			return err
		}
		all := s.contentsOf(tx, id)
		k := slices.IndexFunc(all, c.same)
		if k >= 0 {
			all[k].Cases += c.Cases
			err = s.contents.Update(tx, &all[k])
		} else {
			if len(all) >= maxContents {
				return fault.Invalid("", "A pallet has at most %d lines.", maxContents)
			}
			c.PalletID = id
			all = append(all, c)
			err = s.contents.Insert(tx, &c)
		}
		if err != nil {
			return err
		}
		if err := checkWeight(s.config(tx), 0, p.Tare, all); err != nil {
			return err
		}
		p.Gross = 0 // it was weighed without these cases
		if err := s.pallets.Update(tx, &p); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "added to", "pallet", id, c.brief())
	})
}

// RemoveContent takes a line off a pallet without a label.
func (s *Service) RemoveContent(actor string, contentID int64) (int64, error) {
	var palletID int64
	err := s.db.Update(func(tx *store.Tx) error {
		c, err := s.contents.Get(tx, contentID)
		if err != nil {
			return err
		}
		palletID = c.PalletID
		p, err := s.building(tx, palletID)
		if err != nil {
			return err
		}
		if len(s.contentsOf(tx, palletID)) == 1 {
			return fault.Invalid("", "This is the last line. Give up the pallet instead.")
		}
		if err := s.contents.Delete(tx, contentID); err != nil {
			return err
		}
		p.Gross = 0
		if err := s.pallets.Update(tx, &p); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "removed from", "pallet", palletID, c.brief())
	})
	return palletID, err
}

// Details are the values of a pallet that are not its contents.
type Details struct {
	PartnerID int64
	Order     string
	Place     string
	Gross     float64
}

// ChangePallet changes receiver, order, place and weight. What the label shows
// can change only before it is printed.
func (s *Service) ChangePallet(actor string, id int64, d Details) error {
	if d.Order != "" {
		if err := gs1.Check(gs1.Element{AI: "400", Value: d.Order}); err != nil {
			return fault.Invalid("order", "%s.", sentence(err))
		}
	}
	return s.db.Update(func(tx *store.Tx) error {
		p, err := s.pallets.Get(tx, id)
		if err != nil {
			return err
		}
		if !p.Here() {
			return fault.Invalid("", "The pallet is not in the house any more.")
		}
		onLabel := d.PartnerID != p.PartnerID || d.Order != p.Order || d.Gross != p.Gross
		if onLabel && p.ShipmentID != 0 {
			return fault.Invalid("", "The pallet is loaded. Take it off the shipment first.")
		}
		name := p.Partner
		if d.PartnerID != p.PartnerID {
			if name, err = s.partner(tx, d.PartnerID); err != nil {
				return err
			}
		}
		if err := checkWeight(s.config(tx), d.Gross, p.Tare, s.contentsOf(tx, id)); err != nil {
			return err
		}
		what := "changed"
		if onLabel && p.State != Building {
			// The unit is the same, so the number stays, but the paper is out of date.
			p.State, p.VerifiedAt = Building, time.Time{}
			what = "changed, a new label is needed for,"
		}
		p.PartnerID, p.Partner, p.Order, p.Place, p.Gross = d.PartnerID, name, d.Order, d.Place, d.Gross
		if err := s.pallets.Update(tx, &p); err != nil {
			return err
		}
		return s.log.Add(tx, actor, what, "pallet", id, fmt.Sprintf("receiver %s, order %s, place %s, weighed %g kg", cmp.Or(p.Partner, "none"), cmp.Or(p.Order, "none"), cmp.Or(p.Place, "none"), p.Gross))
	})
}

// Label builds the data of a pallet's label.
func (s *Service) labelData(tx *store.Tx, p Pallet) logistic.Data {
	conf := s.config(tx)
	d := logistic.Data{From: append([]string{conf.Company}, textLines(conf.Address)...), Order: p.Order, SSCC: p.SSCC, Gross: p.Gross, Lines: lines(s.contentsOf(tx, p.ID))}
	if r, err := s.partners.Get(tx, p.PartnerID); err == nil {
		d.To, d.Postal, d.GLN = append([]string{r.Name}, textLines(r.Address)...), r.Postal, r.GLN
	}
	return d
}

func drawing(format string, dpi int, d logistic.Data) (label.Drawing, error) {
	f, ok := logistic.Find(format)
	if !ok {
		return label.Drawing{}, fault.Invalid("", "The label format %q is not known.", format)
	}
	out, err := logistic.Draw(f, dpi, d)
	if err != nil {
		return out, fault.Invalid("", "The label cannot be made: %v.", err)
	}
	return out, nil
}

// screenDPI is the resolution of labels that a browser prints.
const screenDPI = 300

// PrintLabels prints the labels of pallets and fixes their contents. printerID 0
// means that the label goes out another way, which via names. A pallet that had
// a label needs a reason.
func (s *Service) PrintLabels(actor string, ids []int64, printerID int64, via string, copies int, reason string) error {
	if copies < 1 || copies > 4 {
		return fault.Invalid("copies", "Print 1 to 4 labels for each pallet.")
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) == 0 || len(ids) > MaxSeries {
		return fault.Invalid("", "Choose 1 to %d pallets.", MaxSeries)
	}
	var target Printer
	read := map[int64]Pallet{}
	var zpl strings.Builder
	prepare := func(tx *store.Tx) error {
		zpl.Reset()
		format, dpi := s.config(tx).Format, screenDPI
		target = Printer{Code: via}
		if printerID != 0 {
			var err error
			if target, err = s.printers.Get(tx, printerID); err != nil || !target.Active {
				return fault.Invalid("printer_id", "Choose a printer that is in use.")
			}
			format, dpi = target.Format, target.DPI
		}
		for _, id := range ids {
			p, err := s.pallets.Get(tx, id)
			if err != nil {
				return err
			}
			if !p.Here() {
				return fault.Invalid("", "Pallet %s is not in the house any more.", p.SSCC)
			}
			if p.Prints > 0 && reason == "" {
				return fault.Invalid("reason", "Pallet %s has a label already. Why is another one needed?", p.SSCC)
			}
			d, err := drawing(format, dpi, s.labelData(tx, p))
			if err != nil {
				return err
			}
			zpl.WriteString(d.ZPL(copies))
			read[id] = p
		}
		return nil
	}
	if err := s.db.View(prepare); err != nil {
		return err
	}
	problem := ""
	sent := true
	if printerID != 0 {
		var err error
		if sent, err = printer.Send(target.Address, zpl.String(), target.Ask, wait); err != nil {
			problem = sentence(err) + "."
		}
	}
	// When labels may have left the printer, the contents are fixed even after an
	// error: a label could be on the pallet.
	err := s.db.Update(func(tx *store.Tx) error {
		for _, id := range ids {
			p, err := s.pallets.Get(tx, id)
			if err != nil {
				return err
			}
			if err := s.prints.Insert(tx, &Print{PalletID: id, SSCC: p.SSCC, Printer: target.Code, Copies: copies, Reason: reason, Problem: problem, By: actor}); err != nil {
				return err
			}
			if !sent {
				continue
			}
			if p != read[id] {
				return fault.Invalid("", "Pallet %s was changed while its label was printed. Destroy this label and print again.", p.SSCC)
			}
			p.Prints++
			if p.State == Building {
				p.State, p.LabelledAt = Labelled, time.Now().UTC()
			}
			if err := s.pallets.Update(tx, &p); err != nil {
				return err
			}
			if err := s.log.Add(tx, actor, "printed the label of", "pallet", id, strings.TrimSuffix(fmt.Sprintf("%s on %s, %d copies: %s", p.SSCC, target.Code, copies, cmp.Or(problem, reason)), ": ")); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil && printerID != 0 {
		err = s.setProblem(printerID, problem)
	}
	if err == nil && problem != "" {
		return fault.Invalid("", "%s", problem)
	}
	return err
}

// Labels draws the labels of pallets for the screen and the browser.
func (s *Service) Labels(ids []int64) ([]label.Drawing, error) {
	if len(ids) == 0 || len(ids) > MaxSeries {
		return nil, fault.Invalid("", "Choose 1 to %d pallets.", MaxSeries)
	}
	var out []label.Drawing
	err := s.db.View(func(tx *store.Tx) error {
		format := s.config(tx).Format
		for _, id := range ids {
			p, err := s.pallets.Get(tx, id)
			if err != nil {
				return err
			}
			d, err := drawing(format, screenDPI, s.labelData(tx, p))
			if err != nil {
				return err
			}
			out = append(out, d)
		}
		return nil
	})
	return out, err
}

// ZPL returns the label of a pallet for a printer that another system drives.
func (s *Service) ZPL(sscc, format string, dpi int) (string, error) {
	var out string
	err := s.db.View(func(tx *store.Tx) error {
		p, err := s.bySSCC(tx, sscc)
		if err != nil {
			return err
		}
		d, err := drawing(cmp.Or(format, s.config(tx).Format), dpi, s.labelData(tx, p))
		if err != nil {
			return err
		}
		out = d.ZPL(1)
		return nil
	})
	return out, err
}

func (s *Service) bySSCC(tx *store.Tx, sscc string) (Pallet, error) {
	p, ok := s.pallets.First(tx, func(p Pallet) bool { return p.SSCC == sscc })
	if !ok {
		return p, fmt.Errorf("pallet %s: %w", sscc, store.ErrNotFound)
	}
	return p, nil
}

// readSSCC finds the pallet number in a scan. Plain 18 digits are accepted too.
func readSSCC(scan string) (string, []gs1.Element, error) {
	text := strings.TrimSpace(scan)
	if len(text) == 18 && gs1.Digits(text) {
		text = "(00)" + text
	}
	list, err := gs1.Parse(text)
	if err != nil {
		return "", nil, err
	}
	for _, e := range list {
		if e.AI == "00" {
			return e.Value, list, nil
		}
	}
	return "", list, nil
}

// Find looks for the pallet of a scan.
func (s *Service) Find(scan string) (Pallet, error) {
	sscc, _, err := readSSCC(scan)
	if err != nil {
		return Pallet{}, fault.Invalid("scan", "%s.", sentence(err))
	}
	if sscc == "" {
		return Pallet{}, fault.Invalid("scan", "This barcode has no pallet number. Scan the lowest one.")
	}
	var p Pallet
	err = s.db.View(func(tx *store.Tx) error {
		var ok bool
		if p, ok = s.pallets.First(tx, func(p Pallet) bool { return p.SSCC == sscc }); !ok {
			return fault.Invalid("scan", "Pallet %s is not known here.", sscc)
		}
		return nil
	})
	return p, err
}

// Verify compares the barcodes read from a pallet with its record. Every line
// is one barcode; the SSCC is needed, the others are compared when read.
func (s *Service) Verify(actor string, id int64, text string) (Scan, error) {
	codes := textLines(text)
	if len(codes) == 0 || len(codes) > 10 {
		return Scan{}, fault.Invalid("codes", "Scan the barcodes of the label, one in each line.")
	}
	var out Scan
	err := s.db.Update(func(tx *store.Tx) error {
		p, err := s.pallets.Get(tx, id)
		if err != nil {
			return err
		}
		if p.State != Labelled && p.State != Verified {
			return fault.Invalid("", "Only a pallet with a new label in the house can be checked.")
		}
		needed, extra := s.labelData(tx, p).Elements()
		want := map[string]string{"00": p.SSCC}
		for _, e := range append(needed, extra...) {
			want[e.AI] = e.Value
		}
		problem := ""
		found := false
		for _, code := range codes {
			sscc, list, err := readSSCC(code)
			if err != nil {
				problem = cmp.Or(problem, sentence(err)+".")
				continue
			}
			found = found || sscc != ""
			for _, e := range list {
				if w, ok := want[e.AI]; !ok {
					problem = cmp.Or(problem, fmt.Sprintf("(%s)%s does not belong on this label.", e.AI, e.Value))
				} else if w != e.Value {
					problem = cmp.Or(problem, fmt.Sprintf("(%s) is %s on the label and %s in the record.", e.AI, e.Value, w))
				}
			}
		}
		if problem == "" && !found {
			problem = "The barcode with the pallet number was not scanned."
		}
		read := strings.ReplaceAll(strings.Join(codes, " "), gs1.Separator, "|")
		if len(read) > 300 {
			read = read[:300]
		}
		out = Scan{PalletID: id, SSCC: p.SSCC, Read: strings.ToValidUTF8(read, "?"), OK: problem == "", Problem: problem, By: actor}
		if err := s.scans.Insert(tx, &out); err != nil {
			return err
		}
		what := "found a wrong label on"
		if out.OK {
			what = "checked the label of"
			p.State, p.VerifiedAt = Verified, time.Now().UTC()
		} else {
			p.State, p.VerifiedAt = Labelled, time.Time{}
		}
		if err := s.pallets.Update(tx, &p); err != nil {
			return err
		}
		return s.log.Add(tx, actor, what, "pallet", id, problem)
	})
	return out, err
}

// GiveUp ends a pallet that never leaves. Its number is not used again.
func (s *Service) GiveUp(actor string, id int64, reason string) error {
	return s.db.Update(func(tx *store.Tx) error {
		p, err := s.pallets.Get(tx, id)
		if err != nil {
			return err
		}
		if !p.Free() {
			return fault.Invalid("", "The pallet is loaded or not in the house any more.")
		}
		p.State, p.Reason, p.EndedAt = Void, reason, time.Now().UTC()
		if err := s.pallets.Update(tx, &p); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "gave up", "pallet", id, reason)
	})
}

// Restack moves cases from pallets to a new one. moved says how many cases of
// each content line go there; nil moves everything. What stays becomes a second
// new pallet, because a logistic unit with other contents needs another number.
func (s *Service) Restack(actor string, ids []int64, moved map[int64]int, reason string) ([]Pallet, error) {
	slices.Sort(ids)
	ids = slices.Compact(ids)
	var out []Pallet
	err := s.db.Update(func(tx *store.Tx) error {
		if len(ids) == 0 || len(ids) > 20 {
			return fault.Invalid("", "Restack 1 to 20 pallets at once.")
		}
		var sources []Pallet
		var go1, stay []Content
		put := func(list []Content, c Content, n int) []Content {
			if n == 0 {
				return list
			}
			c.Cases = n
			if k := slices.IndexFunc(list, c.same); k >= 0 {
				list[k].Cases += n
				return list
			}
			return append(list, c)
		}
		for _, id := range ids {
			p, err := s.pallets.Get(tx, id)
			if err != nil {
				return err
			}
			if !p.Free() {
				return fault.Invalid("", "Pallet %s is loaded or not in the house any more.", p.SSCC)
			}
			sources = append(sources, p)
			for _, c := range s.contentsOf(tx, id) {
				n := c.Cases
				if moved != nil {
					n = moved[c.ID]
				}
				if n < 0 || n > c.Cases {
					return fault.Invalid("", "Pallet %s has %d cases of %s. You cannot move %d.", p.SSCC, c.Cases, c.Code, n)
				}
				go1, stay = put(go1, c, n), put(stay, c, c.Cases-n)
			}
		}
		if len(go1) == 0 {
			return fault.Invalid("", "Enter how many cases go to the new pallet.")
		}
		if len(ids) == 1 && len(stay) == 0 {
			return fault.Invalid("", "All cases would go to the new pallet. Nothing is split.")
		}
		first := sources[0]
		for _, contents := range [][]Content{go1, stay} {
			if len(contents) == 0 {
				continue
			}
			if len(contents) > maxContents {
				return fault.Invalid("", "The new pallet would have more than %d lines.", maxContents)
			}
			p := Pallet{PoolID: first.PoolID, State: Building, Tare: first.Tare, Place: first.Place, By: actor}
			if !slices.ContainsFunc(sources, func(x Pallet) bool { return x.PartnerID != first.PartnerID || x.Order != first.Order }) {
				p.PartnerID, p.Partner, p.Order = first.PartnerID, first.Partner, first.Order
			}
			if err := checkWeight(s.config(tx), 0, p.Tare, contents); err != nil {
				return err
			}
			if err := s.insert(tx, &p, contents); err != nil {
				return err
			}
			out = append(out, p)
		}
		for _, p := range sources {
			p.State, p.Reason, p.EndedAt = Dissolved, reason, time.Now().UTC()
			if err := s.pallets.Update(tx, &p); err != nil {
				return err
			}
			for _, n := range out {
				if err := s.links.Insert(tx, &Link{FromID: p.ID, ToID: n.ID, From: p.SSCC, To: n.SSCC}); err != nil {
					return err
				}
			}
			if err := s.log.Add(tx, actor, "restacked", "pallet", p.ID, reason); err != nil {
				return err
			}
		}
		for _, p := range out {
			if err := s.log.Add(tx, actor, "built", "pallet", p.ID, p.SSCC+" from other pallets: "+reason); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// Merge puts everything of the scanned pallets on one new pallet.
func (s *Service) Merge(actor string, id int64, scans, reason string) ([]Pallet, error) {
	ids := []int64{id}
	for _, code := range textLines(scans) {
		p, err := s.Find(code)
		if err != nil {
			return nil, err
		}
		ids = append(ids, p.ID)
	}
	if slices.Sort(ids); len(slices.Compact(slices.Clone(ids))) < 2 {
		return nil, fault.Invalid("scans", "Scan at least one other pallet.")
	}
	return s.Restack(actor, ids, nil, reason)
}
