// Package logistic lays out the GS1 logistic label of a pallet: free text on
// top, the same data as titled text in the middle, barcodes below, and the
// SSCC as the lowest barcode.
package logistic

import (
	"fmt"
	"math"
	"strings"
	"time"

	"zenvosoft.com/pallet-label-and-sscc-generator/internal/gs1"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/label"
)

// Smallest measures of a GS1-128 barcode on a logistic label, from the GS1
// Logistic Label Guideline.
const (
	MinModule = 0.495 // mm, width of the narrowest bar
	MinHeight = 31.75 // mm, height of the bars without text
)

// Format is a size of label paper.
type Format struct {
	Code, Name string
	W, H       float64 // mm
}

// Formats are the sizes this package can fill.
var Formats = []Format{
	{"a6", "A6, 105 x 148 mm", 105, 148},
	{"4x6", "4 x 6 inches", 101.6, 152.4},
	{"a5", "A5, 148 x 210 mm", 148, 210},
}

// Find returns a format by its code.
func Find(code string) (Format, bool) {
	for _, f := range Formats {
		if f.Code == code {
			return f, true
		}
	}
	return Format{}, false
}

// Line is one kind of goods on the pallet.
type Line struct {
	GTIN   string // of the case, 14 digits
	Name   string
	Lot    string
	Date   time.Time // zero = none
	DateAI string    // 15 best before or 17 expiry
	Cases  int
}

// Data is everything a label can show.
type Data struct {
	From   []string // sender
	To     []string // receiver
	Postal string   // of the receiver
	GLN    string   // of the receiver
	Order  string   // customer order number
	SSCC   string
	Gross  float64 // kg, 0 = not weighed
	Lines  []Line
}

// Mixed reports whether the contents cannot be told in one set of data.
func (d Data) Mixed() bool { return len(d.Lines) != 1 }

// GrossElement writes a weight in kilograms with the decimals that fit.
func GrossElement(kg float64) gs1.Element {
	if tenths := math.Round(kg * 10); tenths < 1e6 {
		return gs1.Element{AI: "3301", Value: fmt.Sprintf("%06.0f", tenths)}
	}
	return gs1.Element{AI: "3300", Value: fmt.Sprintf("%06.0f", math.Round(kg))}
}

// Elements returns what goes into the barcodes above the SSCC. needed belongs
// on every label; extra is left out when there is no room.
func (d Data) Elements() (needed, extra []gs1.Element) {
	if !d.Mixed() {
		l := d.Lines[0]
		needed = append(needed, gs1.Element{AI: "02", Value: l.GTIN})
		if !l.Date.IsZero() {
			needed = append(needed, gs1.Element{AI: l.DateAI, Value: l.Date.Format("060102")})
		}
		needed = append(needed, gs1.Element{AI: "37", Value: evenCount(l.Cases)})
		if l.Lot != "" {
			needed = append(needed, gs1.Element{AI: "10", Value: l.Lot})
		}
	}
	if d.Gross > 0 {
		extra = append(extra, GrossElement(d.Gross))
	}
	if d.Postal != "" {
		extra = append(extra, gs1.Element{AI: "420", Value: d.Postal})
	}
	if d.GLN != "" {
		extra = append(extra, gs1.Element{AI: "410", Value: d.GLN})
	}
	if d.Order != "" {
		extra = append(extra, gs1.Element{AI: "400", Value: d.Order})
	}
	return needed, extra
}

// evenCount writes a count with an even number of digits, which gives a
// shorter barcode.
func evenCount(n int) string {
	s := fmt.Sprint(n)
	if len(s)%2 == 1 {
		s = "0" + s
	}
	return s
}

func modules(list []gs1.Element) (int, error) {
	data, err := gs1.Data(list)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, w := range gs1.Bars(data, true) {
		n += w
	}
	return n, nil
}

// pack distributes elements over barcodes that are at most room modules wide.
// Elements keep their order, except that a later one may fill a gap.
func pack(list []gs1.Element, room int) ([][]gs1.Element, error) {
	var rows [][]gs1.Element
next:
	for _, e := range list {
		if err := gs1.Check(e); err != nil {
			return nil, err
		}
		for i, row := range rows {
			tried := append(append([]gs1.Element(nil), row...), e)
			if n, err := modules(tried); err == nil && n <= room {
				rows[i] = tried
				continue next
			}
		}
		n, err := modules([]gs1.Element{e})
		if err != nil {
			return nil, err
		}
		if n > room {
			return nil, fmt.Errorf("(%s)%s is too long for a barcode on this label", e.AI, e.Value)
		}
		rows = append(rows, []gs1.Element{e})
	}
	return rows, nil
}

// Measures of the layout in millimetres.
const (
	side    = 5.2  // left and right of everything, enough for the quiet zone of the bars
	top     = 3.0  // above the first line
	barText = 3.4  // height of the text below the bars
	rowStep = 38.2 // bars, text and space of a barcode
	title   = 2.1
	value   = 3.7
	pair    = 6.8  // height of title and value
	minText = 30.0 // smallest space for text
)

// Draw makes the label for a printer with this resolution.
func Draw(f Format, dpi int, d Data) (label.Drawing, error) {
	dot := 25.4 / float64(dpi)
	module := math.Ceil(MinModule/dot-1e-9) * dot
	room := int((f.W - 2*side) / module)
	needed, extra := d.Elements()
	rows, err := pack(needed, room)
	if err != nil {
		return label.Drawing{}, err
	}
	most := int((f.H - top - minText) / rowStep) // barcodes with the SSCC
	if len(rows)+1 > most {
		return label.Drawing{}, fmt.Errorf("the barcodes need %d rows and %s has room for %d: use a larger label or a shorter lot", len(rows)+1, f.Name, most)
	}
	for _, e := range extra { // each one only if it still fits
		if more, err := pack(append(flat(rows), e), room); err == nil && len(more)+1 <= most {
			rows = more
		}
	}
	rows = append(rows, []gs1.Element{{AI: "00", Value: d.SSCC}})

	var out []label.Element
	add := func(e label.Element) {
		e.No = len(out) + 1
		out = append(out, e)
	}
	start := f.H - 1 - rowStep*float64(len(rows))
	for i, row := range rows {
		add(label.Element{Kind: label.GS1128, X: side, Y: start + rowStep*float64(i), H: 32, Module: module, Readable: true, Size: barText, Content: gs1.Readable(row)})
	}
	text(add, f, d, start-1)
	drawing, err := label.Draw(f.W, f.H, dpi, out, label.Limits{Module: MinModule, Bar: MinHeight})
	if err != nil {
		return label.Drawing{}, err
	}
	return drawing, nil
}

func flat(rows [][]gs1.Element) []gs1.Element {
	var out []gs1.Element
	for _, r := range rows {
		out = append(out, r...)
	}
	return out
}

// text fills the space above y with sender, receiver and the data as titled
// text.
func text(add func(label.Element), f Format, d Data, end float64) {
	half := f.W/2 - side
	right := f.W/2 + 1
	large := end > 80
	head, size := 2, 2.5
	switch {
	case large:
		head, size = 5, 4.0
	case end > 50:
		head = 4
	}
	write := func(x, y, w, size float64, s string) {
		if s != "" {
			add(label.Element{Kind: label.Text, X: x, Y: y, W: w, Size: size, Lines: 1, Content: cut(s, size, w)})
		}
	}
	y := top
	for i := range head {
		if i < len(d.From) {
			write(side, y, half, size, d.From[i])
		}
		if i < len(d.To) {
			write(right, y, half, size, d.To[i])
		}
		y += size * 1.2
	}
	y += 0.6
	rule := func() {
		add(label.Element{Kind: label.Box, X: side - 2, Y: y, W: f.W - 2*side + 4, H: 0.4})
		y += 1.2
	}
	rule()
	grow := 1.0
	if large {
		grow = 1.35
	}
	row := func(t1, v1, t2, v2 string) {
		if y+pair*grow > end || v1 == "" && v2 == "" {
			return
		}
		for _, c := range []struct {
			x    float64
			t, v string
		}{{side, t1, v1}, {right, t2, v2}} {
			if c.v != "" {
				write(c.x, y, half, title*grow, c.t)
				write(c.x, y+title*grow*1.15, half, value*grow, c.v)
			}
		}
		y += pair * grow
	}
	gross := ""
	if d.Gross > 0 {
		gross = fmt.Sprintf("%.1f", d.Gross)
	}
	row("SSCC", d.SSCC, "GROSS WEIGHT (kg)", gross)
	if !d.Mixed() {
		l := d.Lines[0]
		row("CONTENT", l.GTIN, "COUNT", fmt.Sprint(l.Cases))
		date, name := "", "BEST BEFORE"
		if l.DateAI == "17" {
			name = "EXPIRY"
		}
		if !l.Date.IsZero() {
			date = l.Date.Format("2006-01-02")
		}
		row(name, date, "BATCH/LOT", l.Lot)
		row("ORDER NUMBER", d.Order, "SHIP TO POST", d.Postal)
		if y+value*grow*1.2 <= end {
			write(side, y, f.W-2*side, value*grow, l.Name)
		}
		return
	}
	row("ORDER NUMBER", d.Order, "SHIP TO POST", d.Postal)
	step := 3.0 * grow * 1.25
	for i, l := range d.Lines {
		if y+2*step > end && i < len(d.Lines)-1 {
			write(side, y, f.W-2*side, 3*grow, fmt.Sprintf("and %d more, see the despatch list", len(d.Lines)-i))
			return
		}
		s := fmt.Sprintf("%d x %s", l.Cases, l.Name)
		if l.Lot != "" {
			s += ", " + l.Lot
		}
		if !l.Date.IsZero() {
			s += ", " + l.Date.Format("2006-01-02")
		}
		write(side, y, f.W-2*side, 3*grow, s)
		y += step
	}
}

// cut shortens a free text that is wider than its place. The barcodes hold the
// data in full.
func cut(s string, size, width float64) string {
	s = strings.Join(strings.Fields(s), " ")
	if label.TextWidth(s)*size <= width {
		return s
	}
	r := []rune(s)
	for len(r) > 1 && label.TextWidth(string(r)+"...")*size > width {
		r = r[:len(r)-1]
	}
	return strings.TrimSpace(string(r)) + "..."
}
