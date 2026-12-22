// Package domain numbers pallets, keeps their contents and follows them until
// they leave.
package domain

import (
	"cmp"
	"fmt"
	"math"
	"time"

	"zenvosoft.com/pallet-label-and-sscc-generator/internal/logistic"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/store"
)

// Settings are the rules of the site.
type Settings struct {
	store.Meta
	Company      string  `json:"company"`
	Address      string  `json:"address"` // lines
	Format       string  `json:"format"`  // label for the browser
	Verify       bool    `json:"verify"`  // only pallets with a checked label can be loaded
	MaxWeight    float64 `json:"max_weight"`
	Tolerance    float64 `json:"tolerance"` // percent between weighed and calculated gross weight
	PracticePort int     `json:"practice_port"`
}

// Pool is a range of numbers: extension digit, GS1 company prefix and a serial
// reference that only goes up.
type Pool struct {
	store.Meta
	Name      string `json:"name"`
	Extension string `json:"extension"`
	Prefix    string `json:"prefix"`
	Next      int64  `json:"next"`
	Used      int64  `json:"used"` // numbers given out here
	Active    bool   `json:"active"`
}

// Capacity is how many numbers the pool has in all.
func (p Pool) Capacity() int64 {
	n := int64(1)
	for range 16 - len(p.Prefix) {
		n *= 10
	}
	return n
}

// Left is how many numbers are still free.
func (p Pool) Left() int64 { return p.Capacity() - p.Next }

// Label is the usual name of a pool.
func (p Pool) Label() string {
	return fmt.Sprintf("%s (%s %s)", p.Name, p.Extension, p.Prefix)
}

// Date kinds of an item, named by their application identifiers.
const (
	NoDate     = "none"
	BestBefore = "15"
	Expiry     = "17"
)

// Item is a case that is put on pallets.
type Item struct {
	store.Meta
	Code   string  `json:"code"`
	Name   string  `json:"name"`
	GTIN   string  `json:"gtin"` // 14 digits
	Cases  int     `json:"cases"`
	Weight float64 `json:"weight"` // gross weight of a case, kg
	Tare   float64 `json:"tare"`   // empty pallet with film, kg
	Date   string  `json:"date"`
	Lot    bool    `json:"lot"` // a lot is required
	Active bool    `json:"active"`
}

// Label is the usual name of an item.
func (i Item) Label() string { return i.Code + " " + i.Name }

// Partner receives pallets.
type Partner struct {
	store.Meta
	Code    string `json:"code"`
	Name    string `json:"name"`
	Address string `json:"address"` // lines
	Postal  string `json:"postal"`
	GLN     string `json:"gln"`
	Active  bool   `json:"active"`
}

// Label is the usual name of a partner.
func (p Partner) Label() string { return p.Code + " " + p.Name }

// Printer is a label printer in the network.
type Printer struct {
	store.Meta
	Code    string `json:"code"`
	Address string `json:"address"` // host:port
	DPI     int    `json:"dpi"`
	Format  string `json:"format"`
	Ask     bool   `json:"ask"` // read the status before printing
	Problem string `json:"problem"`
	Active  bool   `json:"active"`
}

// Pallet states.
const (
	Building  = "building"  // contents can change, no label yet
	Labelled  = "labelled"  // a label was printed, contents are fixed
	Verified  = "verified"  // the label on the pallet was scanned
	Shipped   = "shipped"   // left with a shipment
	Dissolved = "dissolved" // contents went to other pallets
	Void      = "void"      // never left, number is lost
)

// Pallet is a logistic unit with its own number.
type Pallet struct {
	store.Meta
	SSCC       string    `json:"sscc"`
	PoolID     int64     `json:"pool_id"`
	State      string    `json:"state"`
	PartnerID  int64     `json:"partner_id"`
	Partner    string    `json:"partner"`
	Order      string    `json:"order"`
	Gross      float64   `json:"gross"` // weighed, kg, 0 = not weighed
	Tare       float64   `json:"tare"`
	Place      string    `json:"place"`
	ShipmentID int64     `json:"shipment_id"` // loaded on
	Prints     int       `json:"prints"`
	LabelledAt time.Time `json:"labelled_at"`
	VerifiedAt time.Time `json:"verified_at"`
	EndedAt    time.Time `json:"ended_at"` // shipped, dissolved or void
	Reason     string    `json:"reason"`
	By         string    `json:"by"`
	Ref        string    `json:"ref"` // number given by the palletizer
}

// Here reports whether the pallet is still in the house.
func (p Pallet) Here() bool {
	return p.State == Building || p.State == Labelled || p.State == Verified
}

// Open reports whether the contents may still change under this number.
func (p Pallet) Open() bool { return p.State == Building && p.Prints == 0 }

// Free reports whether the pallet can be changed, restacked or loaded.
func (p Pallet) Free() bool { return p.Here() && p.ShipmentID == 0 }

// Content is one item, lot and date on a pallet.
type Content struct {
	store.Meta
	PalletID int64     `json:"pallet_id"`
	ItemID   int64     `json:"item_id"`
	Code     string    `json:"code"`
	Name     string    `json:"name"`
	GTIN     string    `json:"gtin"`
	Lot      string    `json:"lot"`
	DateAI   string    `json:"date_ai"`
	Date     time.Time `json:"date"`
	Cases    int       `json:"cases"`
	Weight   float64   `json:"weight"` // of a case
}

// brief names the cases for the history.
func (c Content) brief() string {
	return fmt.Sprintf("%d x %s, lot %s", c.Cases, c.Code, cmp.Or(c.Lot, "none"))
}

// same reports whether cases can be counted together.
func (c Content) same(o Content) bool {
	return c.ItemID == o.ItemID && c.GTIN == o.GTIN && c.Lot == o.Lot && c.DateAI == o.DateAI && c.Date.Equal(o.Date)
}

// Link says that cases of one pallet went to another.
type Link struct {
	store.Meta
	FromID int64  `json:"from_id"`
	ToID   int64  `json:"to_id"`
	From   string `json:"from"`
	To     string `json:"to"`
}

// Print is one attempt to print the label of a pallet.
type Print struct {
	store.Meta
	PalletID int64  `json:"pallet_id"`
	SSCC     string `json:"sscc"`
	Printer  string `json:"printer"`
	Copies   int    `json:"copies"`
	Reason   string `json:"reason"` // of a reprint
	Problem  string `json:"problem"`
	By       string `json:"by"`
}

// Scan is a check of a label on a pallet.
type Scan struct {
	store.Meta
	PalletID int64  `json:"pallet_id"`
	SSCC     string `json:"sscc"`
	Read     string `json:"read"`
	OK       bool   `json:"ok"`
	Problem  string `json:"problem"`
	By       string `json:"by"`
}

// Shipment states.
const (
	Loading  = "loading"
	Departed = "departed"
	Stopped  = "cancelled"
)

// Shipment is a load for one partner.
type Shipment struct {
	store.Meta
	PartnerID  int64     `json:"partner_id"`
	Partner    string    `json:"partner"`
	Order      string    `json:"order"`
	Vehicle    string    `json:"vehicle"`
	Planned    int       `json:"planned"` // pallets, 0 = open
	State      string    `json:"state"`
	By         string    `json:"by"`
	DepartedAt time.Time `json:"departed_at"`
	DepartedBy string    `json:"departed_by"`
	Note       string    `json:"note"`
}

// Number is how people call a shipment.
func (s Shipment) Number() string { return fmt.Sprintf("S%05d", s.ID) }

// calculated is the weight that contents and empty pallet should have.
func calculated(tare float64, contents []Content) float64 {
	kg := tare
	for _, c := range contents {
		if c.Weight == 0 {
			return 0 // one unknown weight makes the sum useless
		}
		kg += float64(c.Cases) * c.Weight
	}
	return math.Round(kg*1000) / 1000
}

func lines(contents []Content) []logistic.Line {
	out := make([]logistic.Line, len(contents))
	for i, c := range contents {
		out[i] = logistic.Line{GTIN: c.GTIN, Name: c.Name, Lot: c.Lot, Date: c.Date, DateAI: c.DateAI, Cases: c.Cases}
	}
	return out
}
