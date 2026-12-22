package domain

import (
	"strings"
	"sync"
	"testing"
	"time"

	"zenvosoft.com/pallet-label-and-sscc-generator/internal/gs1"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/audit"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/store"
)

type setup struct {
	*Service
	pool, item, shop, mart int64
}

func start(t *testing.T) setup {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := setup{Service: New(db, audit.New(db))}
	if err := db.Load(); err != nil {
		t.Fatal(err)
	}
	must := func(id int64, err error) int64 {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	s.pool = must(s.SavePool("eva", Pool{Name: "Small", Extension: "3", Prefix: "401234567890", Next: 9900}))
	s.item = must(s.SaveItem("eva", Item{Code: "FLOUR", Name: "Flour", GTIN: "4012345000016", Cases: 72, Weight: 10, Tare: 25, Date: BestBefore, Lot: true}))
	s.shop = must(s.SavePartner("eva", Partner{Code: "SHOP", Name: "Shop", Postal: "80331"}))
	s.mart = must(s.SavePartner("eva", Partner{Code: "MART", Name: "Mart"}))
	return s
}

func (s setup) build(t *testing.T, n int, lot string) []Pallet {
	t.Helper()
	rows, err := s.CreatePallets("omar", NewPallet{PoolID: s.pool, PartnerID: s.shop, Count: n, Content: NewContent{ItemID: s.item, Lot: lot, Date: time.Now().AddDate(1, 0, 0)}})
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func refused(t *testing.T, err error, part string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), part) {
		t.Errorf("got %v, want an error with %q", err, part)
	}
}

func TestNumbersAreUnique(t *testing.T) {
	s := start(t)
	var group sync.WaitGroup
	for range 10 {
		group.Add(1)
		go func() {
			defer group.Done()
			if _, err := s.CreatePallets("omar", NewPallet{PoolID: s.pool, Count: 9, Content: NewContent{ItemID: s.item, Lot: "A", Date: time.Now()}}); err != nil {
				t.Error(err)
			}
		}()
	}
	group.Wait()
	rows, err := s.Pallets(Filter{})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, p := range rows {
		if seen[p.SSCC] || gs1.Check(gs1.Element{AI: "00", Value: p.SSCC}) != nil {
			t.Errorf("%s is wrong or was given out twice", p.SSCC)
		}
		seen[p.SSCC] = true
	}
	if len(seen) != 90 {
		t.Fatalf("%d numbers", len(seen))
	}
	// 10 numbers are left. A series that needs more takes none.
	_, err = s.CreatePallets("omar", NewPallet{PoolID: s.pool, Count: 11, Content: NewContent{ItemID: s.item, Lot: "A", Date: time.Now()}})
	refused(t, err, "used up")
	if p, _ := s.PoolByID(s.pool); p.Left() != 10 || p.Used != 90 {
		t.Errorf("left %d, used %d", p.Left(), p.Used)
	}
	s.build(t, 10, "B")
}

func TestLabelFixesContents(t *testing.T) {
	s := start(t)
	p := s.build(t, 1, "A")[0]
	more := NewContent{ItemID: s.item, Lot: "B", Date: time.Now(), Cases: 3}
	if err := s.AddContent("omar", p.ID, more); err != nil {
		t.Fatal(err)
	}
	if err := s.PrintLabels("omar", []int64{p.ID, p.ID}, 0, "browser", 1, ""); err != nil {
		t.Fatal(err)
	}
	refused(t, s.AddContent("omar", p.ID, more), "contents are fixed")
	if err := s.ChangePallet("omar", p.ID, Details{PartnerID: s.mart}); err != nil {
		t.Fatal(err)
	}
	v, _ := s.PalletByID(p.ID)
	if v.State != Building || v.SSCC != p.SSCC {
		t.Errorf("state %s, number %s", v.State, v.SSCC)
	}
	refused(t, s.AddContent("omar", p.ID, more), "contents are fixed")
	refused(t, s.PrintLabels("omar", []int64{p.ID}, 0, "browser", 1, ""), "Why")
	// Only the place changes: the label stays right.
	if err := s.PrintLabels("omar", []int64{p.ID}, 0, "browser", 1, "New receiver"); err != nil {
		t.Fatal(err)
	}
	if err := s.ChangePallet("omar", p.ID, Details{PartnerID: s.mart, Place: "R7"}); err != nil {
		t.Fatal(err)
	}
	if v, _ = s.PalletByID(p.ID); v.State != Labelled || v.Place != "R7" {
		t.Errorf("state %s, place %s", v.State, v.Place)
	}
}

func TestRestackKeepsCases(t *testing.T) {
	s := start(t)
	rows := s.build(t, 2, "A")
	a, _ := s.PalletByID(rows[0].ID)
	out, err := s.Restack("omar", []int64{rows[0].ID}, map[int64]int{a.Contents[0].ID: 30}, "Split")
	if err != nil || len(out) != 2 {
		t.Fatalf("%v %v", out, err)
	}
	out, err = s.Merge("omar", out[1].ID, rows[1].SSCC, "Fill up")
	if err != nil {
		t.Error(err)
	} else {
		v, _ := s.PalletByID(out[0].ID)
		if v.Cases() != 114 || v.Calculated() != 1165 || len(v.Contents) != 1 || len(v.Before) != 2 || v.PartnerID != s.shop {
			t.Errorf("%d cases, %g kg, %d lines, %d sources", v.Cases(), v.Calculated(), len(v.Contents), len(v.Before))
		}
	}
	here, _ := s.Pallets(Filter{State: House})
	n := 0
	for _, p := range here {
		n += p.Cases()
	}
	if n != 144 {
		t.Errorf("%d cases after restacking, want 144", n)
	}
	_, err = s.Restack("omar", []int64{rows[0].ID}, nil, "Again")
	refused(t, err, "not in the house")
}

func TestLoading(t *testing.T) {
	s := start(t)
	p := s.build(t, 1, "A")[0]
	ship, err := s.SaveShipment("omar", Shipment{PartnerID: s.mart})
	if err != nil {
		t.Fatal(err)
	}
	try := func(part string) {
		t.Helper()
		_, err := s.Load("omar", ship, p.SSCC)
		refused(t, err, part)
	}
	try("needs a new label")
	if err := s.PrintLabels("omar", []int64{p.ID}, 0, "browser", 1, ""); err != nil {
		t.Fatal(err)
	}
	try("not checked")
	if x, err := s.Verify("omar", p.ID, "]C100"+p.SSCC+"\r(10)B"); err != nil || x.OK || !strings.Contains(x.Problem, "(10) is B on the label and A in the record") {
		t.Errorf("%+v %v", x, err)
	}
	if x, err := s.Verify("omar", p.ID, "]C100"+p.SSCC+"\n(10)A"); err != nil || !x.OK {
		t.Errorf("%+v %v", x, err)
	}
	try("is for SHOP")
	if err := s.CancelShipment("omar", ship); err != nil {
		t.Fatal(err)
	}
	try("not being loaded")
}
