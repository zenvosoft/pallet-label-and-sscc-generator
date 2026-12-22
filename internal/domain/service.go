package domain

import (
	"cmp"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"zenvosoft.com/pallet-label-and-sscc-generator/internal/gs1"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/audit"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/fault"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/store"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/printer"
)

// Service is the entry point to all operations.
type Service struct {
	db        *store.DB
	log       *audit.Log
	settings  *store.Table[Settings, *Settings]
	pools     *store.Table[Pool, *Pool]
	items     *store.Table[Item, *Item]
	partners  *store.Table[Partner, *Partner]
	printers  *store.Table[Printer, *Printer]
	pallets   *store.Table[Pallet, *Pallet]
	contents  *store.Table[Content, *Content]
	links     *store.Table[Link, *Link]
	prints    *store.Table[Print, *Print]
	scans     *store.Table[Scan, *Scan]
	shipments *store.Table[Shipment, *Shipment]

	mu       sync.Mutex // guards practice
	practice *printer.Practice
}

// New registers the tables.
func New(db *store.DB, log *audit.Log) *Service {
	return &Service{
		db: db, log: log,
		settings:  store.NewTable[Settings](db, "settings"),
		pools:     store.NewTable[Pool](db, "pools"),
		items:     store.NewTable[Item](db, "items"),
		partners:  store.NewTable[Partner](db, "partners"),
		printers:  store.NewTable[Printer](db, "printers"),
		pallets:   store.NewTable[Pallet](db, "pallets"),
		contents:  store.NewTable[Content](db, "contents"),
		links:     store.NewTable[Link](db, "links"),
		prints:    store.NewTable[Print](db, "prints"),
		scans:     store.NewTable[Scan](db, "scans"),
		shipments: store.NewTable[Shipment](db, "shipments"),
	}
}

// Start opens the practice printer.
func (s *Service) Start() error {
	conf, err := s.Settings()
	if err != nil {
		return err
	}
	return s.startPractice(conf.PracticePort)
}

func (s *Service) startPractice(port int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var next *printer.Practice
	if port != 0 {
		var err error
		if next, err = printer.StartPractice(port); err != nil {
			return err
		}
	}
	if s.practice != nil {
		s.practice.Close()
	}
	s.practice = next
	return nil
}

// Practice returns the practice printer, or nil when it is off.
func (s *Service) Practice() *printer.Practice {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.practice
}

func (s *Service) config(tx *store.Tx) Settings {
	if v, ok := s.settings.First(tx, nil); ok {
		return v
	}
	return Settings{Format: "a5", Verify: true, MaxWeight: 1500, Tolerance: 5}
}

// Settings returns the rules of the site.
func (s *Service) Settings() (Settings, error) {
	var v Settings
	err := s.db.View(func(tx *store.Tx) error { v = s.config(tx); return nil })
	return v, err
}

// SaveSettings changes the rules of the site.
func (s *Service) SaveSettings(actor string, v Settings) error {
	old, err := s.Settings()
	if err != nil {
		return err
	}
	if v.PracticePort != old.PracticePort {
		if err := s.startPractice(v.PracticePort); err != nil {
			return fault.Invalid("practice_port", "Port %d is in use by another program.", v.PracticePort)
		}
	}
	return s.db.Update(func(tx *store.Tx) error {
		v.Meta = s.config(tx).Meta
		if err := save(tx, s.settings, &v, v.ID); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed", "settings", v.ID, fmt.Sprintf("%s, %s, format %s, scan before loading %t, at most %g kg, weight tolerance %g %%, practice port %d",
			v.Company, strings.Join(textLines(v.Address), ", "), v.Format, v.Verify, v.MaxWeight, v.Tolerance, v.PracticePort))
	})
}

func textLines(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' })
}

type record[T any] interface {
	*T
	GetMeta() *store.Meta
}

// save inserts a record without ID and updates any other.
func save[T any, P record[T]](tx *store.Tx, t *store.Table[T, P], v P, id int64) error {
	if id == 0 {
		return t.Insert(tx, v)
	}
	return t.Update(tx, v)
}

func get[T any, P record[T]](s *Service, t *store.Table[T, P], id int64) (T, error) {
	var v T
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		v, err = t.Get(tx, id)
		return err
	})
	return v, err
}

func list[T any, P record[T]](s *Service, t *store.Table[T, P], pick func(T) bool, name func(T) string) ([]T, error) {
	var out []T
	err := s.db.View(func(tx *store.Tx) error { out = t.List(tx, pick); return nil })
	slices.SortStableFunc(out, func(a, b T) int { return cmp.Compare(name(a), name(b)) })
	return out, err
}

func verb(id int64) string {
	if id == 0 {
		return "added"
	}
	return "changed"
}

func same(a, b string) bool { return strings.EqualFold(a, b) }

func has(q string, parts ...string) bool {
	return strings.Contains(strings.ToLower(strings.Join(parts, " ")), strings.ToLower(q))
}

// SavePool adds or changes a range of numbers. Its next number can only be
// raised, so that no SSCC is given out twice.
func (s *Service) SavePool(actor string, v Pool) (int64, error) {
	if !gs1.Digits(v.Extension) || len(v.Extension) != 1 {
		return 0, fault.Invalid("extension", "The extension digit is one digit from 0 to 9.")
	}
	if !gs1.Digits(v.Prefix) || len(v.Prefix) < 4 || len(v.Prefix) > 12 {
		return 0, fault.Invalid("prefix", "A GS1 company prefix has 4 to 12 digits.")
	}
	if v.Next < 0 || v.Next >= v.Capacity() {
		return 0, fault.Invalid("next", "The serial reference has %d digits here: it must be from 0 to %d.", 16-len(v.Prefix), v.Capacity()-1)
	}
	err := s.db.Update(func(tx *store.Tx) error {
		// 0401234 and 04012345 would overlap: the shorter prefix contains the longer.
		if o, dup := s.pools.First(tx, func(x Pool) bool {
			return x.ID != v.ID && x.Extension == v.Extension && (strings.HasPrefix(x.Prefix, v.Prefix) || strings.HasPrefix(v.Prefix, x.Prefix))
		}); dup {
			return fault.Invalid("prefix", "The numbers overlap with those of %s.", o.Label())
		}
		what := verb(v.ID)
		if v.ID == 0 {
			v.Active = true
		} else {
			old, err := s.pools.Get(tx, v.ID)
			if err != nil {
				return err
			}
			if v.Next < old.Next {
				return fault.Invalid("next", "The next number is %d. It can only be raised, because lower ones may be on pallets.", old.Next)
			}
			if old.Used > 0 && (v.Prefix != old.Prefix || v.Extension != old.Extension) {
				return fault.Invalid("prefix", "Numbers of this range are in use. Add a new range instead.")
			}
			v.Meta, v.Used = old.Meta, old.Used
		}
		if err := save(tx, s.pools, &v, v.ID); err != nil {
			return err
		}
		return s.log.Add(tx, actor, what, "number range", v.ID, fmt.Sprintf("%s, next %d, in use %t", v.Label(), v.Next, v.Active))
	})
	return v.ID, err
}

// Pools lists the number ranges.
func (s *Service) Pools(activeOnly bool) ([]Pool, error) {
	return list(s, s.pools, func(p Pool) bool { return p.Active || !activeOnly }, func(p Pool) string { return p.Name })
}

// PoolByID returns one number range.
func (s *Service) PoolByID(id int64) (Pool, error) { return get(s, s.pools, id) }

// take gives out the next number of a pool. It must be saved in the same
// transaction as the pallet.
func (s *Service) take(tx *store.Tx, poolID int64) (string, error) {
	p, err := s.pools.Get(tx, poolID)
	if err != nil || !p.Active {
		return "", fault.Invalid("pool_id", "Choose a number range that is in use.")
	}
	sscc, err := gs1.SSCC(p.Extension, p.Prefix, p.Next)
	if err != nil {
		return "", fault.Invalid("pool_id", "The numbers of %s are used up. Add a range with another extension digit or prefix.", p.Label())
	}
	if _, dup := s.pallets.First(tx, func(x Pallet) bool { return x.SSCC == sscc }); dup {
		return "", fault.Invalid("pool_id", "SSCC %s exists already. Raise the next number of %s.", sscc, p.Label())
	}
	p.Next++
	p.Used++
	return sscc, s.pools.Update(tx, &p)
}

// SaveItem adds or changes an item. Pallets keep the values they were built
// with.
func (s *Service) SaveItem(actor string, v Item) (int64, error) {
	gtin, err := gs1.GTIN14(v.GTIN)
	if err != nil {
		return 0, fault.Invalid("gtin", "%s.", sentence(err))
	}
	v.GTIN = gtin
	err = s.db.Update(func(tx *store.Tx) error {
		if o, dup := s.items.First(tx, func(x Item) bool { return x.ID != v.ID && (same(x.Code, v.Code) || x.GTIN == v.GTIN) }); dup {
			field := "gtin"
			if same(o.Code, v.Code) {
				field = "code"
			}
			return fault.Invalid(field, "Item %s has this value already.", o.Code)
		}
		what := verb(v.ID)
		if v.ID == 0 {
			v.Active = true
		} else {
			old, err := s.items.Get(tx, v.ID)
			if err != nil {
				return err
			}
			v.Meta = old.Meta
		}
		if err := save(tx, s.items, &v, v.ID); err != nil {
			return err
		}
		return s.log.Add(tx, actor, what, "item", v.ID, fmt.Sprintf("%s, GTIN %s, %d cases, %g kg a case, tare %g kg, date %s, lot %t, in use %t", v.Label(), v.GTIN, v.Cases, v.Weight, v.Tare, v.Date, v.Lot, v.Active))
	})
	return v.ID, err
}

func sentence(err error) string {
	t := err.Error()
	return strings.ToUpper(t[:1]) + t[1:]
}

// Items lists items by code.
func (s *Service) Items(q string, activeOnly bool) ([]Item, error) {
	return list(s, s.items, func(i Item) bool { return (i.Active || !activeOnly) && has(q, i.Label(), i.GTIN) }, func(i Item) string { return i.Code })
}

// ItemByID returns one item.
func (s *Service) ItemByID(id int64) (Item, error) { return get(s, s.items, id) }

// SavePartner adds or changes a receiver.
func (s *Service) SavePartner(actor string, v Partner) (int64, error) {
	v.Postal = strings.ReplaceAll(v.Postal, " ", "")
	if v.GLN != "" {
		if err := gs1.Check(gs1.Element{AI: "410", Value: v.GLN}); err != nil {
			return 0, fault.Invalid("gln", "%s.", sentence(err))
		}
	}
	if v.Postal != "" {
		if err := gs1.Check(gs1.Element{AI: "420", Value: v.Postal}); err != nil {
			return 0, fault.Invalid("postal", "%s.", sentence(err))
		}
	}
	err := s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.partners.First(tx, func(x Partner) bool { return x.ID != v.ID && same(x.Code, v.Code) }); dup {
			return fault.Invalid("code", "Receiver %s already exists.", v.Code)
		}
		what := verb(v.ID)
		if v.ID == 0 {
			v.Active = true
		} else {
			old, err := s.partners.Get(tx, v.ID)
			if err != nil {
				return err
			}
			v.Meta = old.Meta
		}
		if err := save(tx, s.partners, &v, v.ID); err != nil {
			return err
		}
		return s.log.Add(tx, actor, what, "receiver", v.ID, fmt.Sprintf("%s, %s, postal code %s, GLN %s, in use %t", v.Label(), strings.Join(textLines(v.Address), ", "), v.Postal, v.GLN, v.Active))
	})
	return v.ID, err
}

// Partners lists receivers by code.
func (s *Service) Partners(q string, activeOnly bool) ([]Partner, error) {
	return list(s, s.partners, func(p Partner) bool { return (p.Active || !activeOnly) && has(q, p.Label(), p.Address, p.GLN) }, func(p Partner) string { return p.Code })
}

// PartnerByID returns one receiver.
func (s *Service) PartnerByID(id int64) (Partner, error) { return get(s, s.partners, id) }

// SavePrinter adds or changes a printer.
func (s *Service) SavePrinter(actor string, v Printer) (int64, error) {
	host, port, err := net.SplitHostPort(v.Address)
	if err != nil || host == "" {
		return 0, fault.Invalid("address", "Enter host and port, such as 192.168.1.60:9100.")
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return 0, fault.Invalid("address", "The port must be a number from 1 to 65535.")
	}
	err = s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.printers.First(tx, func(x Printer) bool { return x.ID != v.ID && same(x.Code, v.Code) }); dup {
			return fault.Invalid("code", "Printer %s already exists.", v.Code)
		}
		what := verb(v.ID)
		if v.ID == 0 {
			v.Active = true
		} else {
			old, err := s.printers.Get(tx, v.ID)
			if err != nil {
				return err
			}
			v.Meta, v.Problem = old.Meta, old.Problem
		}
		if err := save(tx, s.printers, &v, v.ID); err != nil {
			return err
		}
		return s.log.Add(tx, actor, what, "printer", v.ID, fmt.Sprintf("%s at %s, %d dpi, %s, ask status %t, in use %t", v.Code, v.Address, v.DPI, v.Format, v.Ask, v.Active))
	})
	return v.ID, err
}

// Printers lists printers by code.
func (s *Service) Printers(activeOnly bool) ([]Printer, error) {
	return list(s, s.printers, func(p Printer) bool { return p.Active || !activeOnly }, func(p Printer) string { return p.Code })
}

// PrinterByID returns one printer.
func (s *Service) PrinterByID(id int64) (Printer, error) { return get(s, s.printers, id) }

// TestPrinter reads the status of a printer.
func (s *Service) TestPrinter(id int64) error {
	p, err := s.PrinterByID(id)
	if err != nil {
		return err
	}
	st, err := printer.Read(p.Address, wait)
	problem := st.Problem()
	if err != nil {
		problem = sentence(err) + "."
	}
	if err := s.setProblem(p.ID, problem); err != nil {
		return err
	}
	if problem != "" {
		return fault.Invalid("", "%s", problem)
	}
	return nil
}

// wait limits a conversation with a printer.
const wait = 4 * time.Second

func (s *Service) setProblem(id int64, text string) error {
	return s.db.Update(func(tx *store.Tx) error {
		p, err := s.printers.Get(tx, id)
		if err != nil || p.Problem == text {
			return err
		}
		p.Problem = text
		if err := s.printers.Update(tx, &p); err != nil {
			return err
		}
		return s.log.Add(tx, "system", "read the state of", "printer", id, cmp.Or(text, "ready"))
	})
}
