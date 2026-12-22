package domain

import (
	"cmp"
	"slices"
	"time"

	"zenvosoft.com/pallet-label-and-sscc-generator/internal/label"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/audit"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/fault"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/store"
)

// Filter limits lists and reports.
type Filter struct {
	From, To  time.Time // days, To included
	Q         string
	State     string
	ItemID    int64
	PartnerID int64
}

func (f Filter) in(t time.Time) bool {
	return (f.From.IsZero() || !t.Before(f.From)) && (f.To.IsZero() || t.Before(f.To.AddDate(0, 0, 1)))
}

// House is a filter for all pallets that are still here.
const House = "here"

// Pallets lists pallets, the newest first. The search also finds lots, which
// answers where a batch went.
func (s *Service) Pallets(f Filter) ([]PalletRow, error) {
	var out []PalletRow
	err := s.db.View(func(tx *store.Tx) error {
		for _, p := range s.rows(tx, func(p Pallet) bool {
			return f.in(p.CreatedAt) && (f.State == "" || p.State == f.State || f.State == House && p.Here()) && (f.PartnerID == 0 || p.PartnerID == f.PartnerID)
		}) {
			text := []string{p.SSCC, p.Partner, p.Order, p.Place, p.Ref}
			item := f.ItemID == 0
			for _, c := range p.Contents {
				text = append(text, c.Code, c.Name, c.Lot, c.GTIN)
				item = item || c.ItemID == f.ItemID
			}
			if item && has(f.Q, text...) {
				out = append(out, p)
			}
		}
		return nil
	})
	slices.Reverse(out)
	return out, err
}

// PalletView is a pallet with everything that happened to it.
type PalletView struct {
	PalletRow
	Shipment Shipment
	Label    label.Drawing
	Trouble  string // why the label cannot be drawn
	Prints   []Print
	Scans    []Scan
	Before   []Link // pallets it was built from
	After    []Link // pallets that its cases went to
	History  []audit.Entry
}

// PalletByID returns one pallet.
func (s *Service) PalletByID(id int64) (PalletView, error) {
	var v PalletView
	err := s.db.View(func(tx *store.Tx) error {
		p, err := s.pallets.Get(tx, id)
		if err != nil {
			return err
		}
		v.PalletRow = PalletRow{p, s.contentsOf(tx, id)}
		if p.ShipmentID != 0 {
			if v.Shipment, err = s.shipments.Get(tx, p.ShipmentID); err != nil {
				return err
			}
		}
		if v.Label, err = drawing(s.config(tx).Format, screenDPI, s.labelData(tx, p)); err != nil {
			v.Trouble = err.Error()
		}
		v.Prints = s.prints.List(tx, func(x Print) bool { return x.PalletID == id })
		v.Scans = s.scans.List(tx, func(x Scan) bool { return x.PalletID == id })
		v.Before = s.links.List(tx, func(x Link) bool { return x.ToID == id })
		v.After = s.links.List(tx, func(x Link) bool { return x.FromID == id })
		v.History = s.log.For(tx, "pallet", id)
		return nil
	})
	return v, err
}

// PalletBySSCC returns one pallet for the API.
func (s *Service) PalletBySSCC(sscc string) (PalletView, error) {
	var id int64
	err := s.db.View(func(tx *store.Tx) error {
		p, err := s.bySSCC(tx, sscc)
		id = p.ID
		return err
	})
	if err != nil {
		return PalletView{}, err
	}
	return s.PalletByID(id)
}

// PalletsByID returns the chosen pallets in the order of their numbers.
func (s *Service) PalletsByID(ids []int64) ([]PalletRow, error) {
	var out []PalletRow
	err := s.db.View(func(tx *store.Tx) error {
		out = s.rows(tx, func(p Pallet) bool { return slices.Contains(ids, p.ID) })
		return nil
	})
	return out, err
}

// Codes names records in the way other systems know them.
type Codes struct{ Item, Receiver, Range, Printer string }

// Resolve finds the records of codes. Empty codes give 0, except for the range,
// which then is the first one in use.
func (s *Service) Resolve(c Codes) (item, receiver, pool, printerID int64, err error) {
	err = s.db.View(func(tx *store.Tx) error {
		if c.Item != "" {
			v, ok := s.items.First(tx, func(x Item) bool { return x.Active && (same(x.Code, c.Item) || x.GTIN == c.Item) })
			if !ok {
				return fault.Invalid("item", "Item %q is not known or not in use.", c.Item)
			}
			item = v.ID
		}
		if c.Receiver != "" {
			v, ok := s.partners.First(tx, func(x Partner) bool { return x.Active && (same(x.Code, c.Receiver) || x.GLN == c.Receiver) })
			if !ok {
				return fault.Invalid("receiver", "Receiver %q is not known or not in use.", c.Receiver)
			}
			receiver = v.ID
		}
		if v, ok := s.pools.First(tx, func(x Pool) bool { return x.Active && (c.Range == "" || same(x.Name, c.Range)) }); ok {
			pool = v.ID
		} else if c.Range != "" {
			return fault.Invalid("range", "Number range %q is not known or not in use.", c.Range)
		}
		if c.Printer != "" {
			v, ok := s.printers.First(tx, func(x Printer) bool { return x.Active && same(x.Code, c.Printer) })
			if !ok {
				return fault.Invalid("printer", "Printer %q is not known or not in use.", c.Printer)
			}
			printerID = v.ID
		}
		return nil
	})
	return item, receiver, pool, printerID, err
}

// Board is the start page.
type Board struct {
	Ready     bool
	Today     int // pallets built today
	Building  int
	Labelled  int
	Verified  int
	Shipments []ShipmentRow
	Pools     []Pool // with few numbers left
	Printers  []Printer
	Failed    []Scan // wrong labels that were not corrected
}

// few is when a number range is reported.
const few = 1000

// Dashboard collects what needs attention now.
func (s *Service) Dashboard() (Board, error) {
	var b Board
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	err := s.db.View(func(tx *store.Tx) error {
		state := map[int64]string{}
		for _, p := range s.pallets.List(tx, nil) {
			state[p.ID] = p.State
			if !p.CreatedAt.Before(today) {
				b.Today++
			}
			switch p.State {
			case Building:
				b.Building++
			case Labelled:
				b.Labelled++
			case Verified:
				b.Verified++
			}
		}
		last := map[int64]Scan{}
		for _, x := range s.scans.List(tx, nil) {
			last[x.PalletID] = x
		}
		for id, x := range last {
			if !x.OK && state[id] == Labelled {
				b.Failed = append(b.Failed, x)
			}
		}
		slices.SortFunc(b.Failed, func(a, b Scan) int { return cmp.Compare(b.ID, a.ID) })
		b.Failed = b.Failed[:min(10, len(b.Failed))]
		b.Pools = s.pools.List(tx, func(p Pool) bool { return p.Active && p.Left() < few })
		b.Printers = s.printers.List(tx, func(p Printer) bool { return p.Active && p.Problem != "" })
		b.Ready = s.pools.Count(tx, func(p Pool) bool { return p.Active }) > 0 && s.items.Count(tx, func(i Item) bool { return i.Active }) > 0
		return nil
	})
	if err != nil {
		return b, err
	}
	b.Shipments, err = s.Shipments(Filter{State: Loading})
	return b, err
}

// Total adds up the pallets of a group.
type Total struct {
	Name     string
	Pallets  int
	Cases    int
	Weight   float64
	Shipped  int
	Reprints int
}

// Report is the result of a period. Pallets count on the day they were built.
type Report struct {
	All       Total
	Items     []Total
	Partners  []Total
	Days      []Total
	Void      int
	Dissolved int
	Scans     int
	Wrong     int
	Reasons   map[string]int // of reprints
	Hours     float64        // average time from label to departure
}

type totals []Total

func (t *totals) of(name string) *Total {
	for i := range *t {
		if (*t)[i].Name == name {
			return &(*t)[i]
		}
	}
	*t = append(*t, Total{Name: name})
	return &(*t)[len(*t)-1]
}

func (t totals) sorted() []Total {
	slices.SortFunc(t, func(a, b Total) int { return cmp.Compare(a.Name, b.Name) })
	return t
}

// ReportOf evaluates a period. Void and dissolved pallets are counted apart,
// because their cases would count twice.
func (s *Service) ReportOf(f Filter) (Report, error) {
	r := Report{Reasons: map[string]int{}}
	var items, partners, days totals
	rows, err := s.Pallets(f)
	if err != nil {
		return r, err
	}
	stay := 0
	in := map[int64]bool{}
	for _, p := range rows {
		in[p.ID] = true
		switch p.State {
		case Void:
			r.Void++
			continue
		case Dissolved:
			r.Dissolved++
			continue
		}
		add := func(t *Total, cases int) {
			t.Pallets++
			t.Cases += cases
			t.Weight += p.Weight()
			if p.State == Shipped {
				t.Shipped++
			}
			t.Reprints += max(p.Pallet.Prints-1, 0)
		}
		add(&r.All, p.Cases())
		add(partners.of(cmp.Or(p.Partner, "No receiver")), p.Cases())
		add(days.of(p.CreatedAt.Local().Format("2006-01-02")), p.Cases())
		name := "Mixed pallets"
		if len(p.Contents) == 1 {
			name = p.Contents[0].Code + " " + p.Contents[0].Name
		}
		add(items.of(name), p.Cases())
		if p.State == Shipped {
			stay++
			r.Hours += p.EndedAt.Sub(p.LabelledAt).Hours()
		}
	}
	if stay > 0 {
		r.Hours /= float64(stay)
	}
	r.Items, r.Partners, r.Days = items.sorted(), partners.sorted(), days.sorted()
	err = s.db.View(func(tx *store.Tx) error {
		for _, x := range s.scans.List(tx, func(x Scan) bool { return in[x.PalletID] }) {
			r.Scans++
			if !x.OK {
				r.Wrong++
			}
		}
		for _, x := range s.prints.List(tx, func(x Print) bool { return in[x.PalletID] && x.Reason != "" }) {
			r.Reasons[x.Reason]++
		}
		return nil
	})
	return r, err
}
