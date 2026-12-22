package domain

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"zenvosoft.com/pallet-label-and-sscc-generator/internal/gs1"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/audit"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/fault"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/store"
)

// SaveShipment adds a shipment or changes one that is still loading.
func (s *Service) SaveShipment(actor string, v Shipment) (int64, error) {
	if v.Order != "" {
		if err := gs1.Check(gs1.Element{AI: "400", Value: v.Order}); err != nil {
			return 0, fault.Invalid("order", "%s.", sentence(err))
		}
	}
	err := s.db.Update(func(tx *store.Tx) error {
		if v.PartnerID == 0 {
			return fault.Invalid("partner_id", "Choose a receiver.")
		}
		what := verb(v.ID)
		if v.ID == 0 {
			v.State, v.By = Loading, actor
		} else {
			old, err := s.shipments.Get(tx, v.ID)
			if err != nil {
				return err
			}
			if old.State != Loading {
				return fault.Invalid("", "Shipment %s cannot be changed any more.", old.Number())
			}
			if (v.PartnerID != old.PartnerID || v.Order != old.Order) && s.loaded(tx, v.ID) > 0 {
				return fault.Invalid("", "Pallets are loaded. Receiver and order are fixed.")
			}
			v.Meta, v.State, v.By = old.Meta, old.State, old.By
		}
		var err error
		if v.Partner, err = s.partner(tx, v.PartnerID); err != nil {
			return err
		}
		if err := save(tx, s.shipments, &v, v.ID); err != nil {
			return err
		}
		return s.log.Add(tx, actor, what, "shipment", v.ID, fmt.Sprintf("%s, order %s, vehicle %s, %d pallets planned", v.Partner, cmp.Or(v.Order, "none"), cmp.Or(v.Vehicle, "none"), v.Planned))
	})
	return v.ID, err
}

func (s *Service) loaded(tx *store.Tx, id int64) int {
	return s.pallets.Count(tx, func(p Pallet) bool { return p.ShipmentID == id })
}

func (s *Service) loading(tx *store.Tx, id int64) (Shipment, error) {
	v, err := s.shipments.Get(tx, id)
	if err == nil && v.State != Loading {
		err = fault.Invalid("", "Shipment %s is not being loaded.", v.Number())
	}
	return v, err
}

// Load puts a scanned pallet on a shipment.
func (s *Service) Load(actor string, id int64, scan string) (Pallet, error) {
	found, err := s.Find(scan)
	if err != nil {
		return found, err
	}
	err = s.db.Update(func(tx *store.Tx) error {
		v, err := s.loading(tx, id)
		if err != nil {
			return err
		}
		p, err := s.pallets.Get(tx, found.ID)
		if err != nil {
			return err
		}
		switch {
		case p.ShipmentID == id:
			return fault.Invalid("scan", "Pallet %s is loaded already.", p.SSCC)
		case p.ShipmentID != 0:
			return fault.Invalid("scan", "Pallet %s is on another shipment.", p.SSCC)
		case !p.Here():
			return fault.Invalid("scan", "Pallet %s is %s.", p.SSCC, p.State)
		case p.State == Building:
			return fault.Invalid("scan", "Pallet %s needs a new label first.", p.SSCC)
		case p.State == Labelled && s.config(tx).Verify:
			return fault.Invalid("scan", "The label of pallet %s was not checked yet.", p.SSCC)
		case p.PartnerID != 0 && p.PartnerID != v.PartnerID:
			return fault.Invalid("scan", "Stop: pallet %s is for %s.", p.SSCC, p.Partner)
		case p.Order != "" && v.Order != "" && p.Order != v.Order:
			return fault.Invalid("scan", "Stop: pallet %s is for order %s.", p.SSCC, p.Order)
		case v.Planned > 0 && s.loaded(tx, id) >= v.Planned:
			return fault.Invalid("scan", "All %d planned pallets are loaded.", v.Planned)
		}
		p.ShipmentID = id
		if err := s.pallets.Update(tx, &p); err != nil {
			return err
		}
		found = p
		return s.log.Add(tx, actor, "loaded", "pallet", p.ID, v.Number()+", "+v.Partner)
	})
	return found, err
}

// Unload takes a pallet off a shipment that has not left.
func (s *Service) Unload(actor string, palletID int64, reason string) (int64, error) {
	var id int64
	err := s.db.Update(func(tx *store.Tx) error {
		p, err := s.pallets.Get(tx, palletID)
		if err != nil {
			return err
		}
		if p.ShipmentID == 0 {
			return fault.Invalid("", "The pallet is on no shipment.")
		}
		id = p.ShipmentID
		v, err := s.loading(tx, id)
		if err != nil {
			return err
		}
		p.ShipmentID = 0
		if err := s.pallets.Update(tx, &p); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "took off", "pallet", p.ID, v.Number()+": "+reason)
	})
	return id, err
}

// Depart closes a shipment. Its pallets are gone then.
func (s *Service) Depart(actor string, id int64, note string) error {
	return s.db.Update(func(tx *store.Tx) error {
		v, err := s.loading(tx, id)
		if err != nil {
			return err
		}
		all := s.pallets.List(tx, func(p Pallet) bool { return p.ShipmentID == id })
		if len(all) == 0 {
			return fault.Invalid("", "Nothing is loaded.")
		}
		if s.config(tx).Verify {
			for _, p := range all {
				if p.State != Verified {
					return fault.Invalid("", "The label of pallet %s was found wrong after loading. Take it off or check it again.", p.SSCC)
				}
			}
		}
		if v.Planned > 0 && len(all) != v.Planned && note == "" {
			return fault.Invalid("", "%d of %d planned pallets are loaded. Explain the difference.", len(all), v.Planned)
		}
		now := time.Now().UTC()
		for _, p := range all {
			p.State, p.EndedAt = Shipped, now
			if err := s.pallets.Update(tx, &p); err != nil {
				return err
			}
		}
		v.State, v.DepartedAt, v.DepartedBy, v.Note = Departed, now, actor, note
		if err := s.shipments.Update(tx, &v); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "departed", "shipment", id, fmt.Sprintf("%d pallets %s", len(all), note))
	})
}

// CancelShipment ends an empty shipment.
func (s *Service) CancelShipment(actor string, id int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		v, err := s.loading(tx, id)
		if err != nil {
			return err
		}
		if n := s.loaded(tx, id); n > 0 {
			return fault.Invalid("", "Take the %d loaded pallets off first.", n)
		}
		v.State = Stopped
		if err := s.shipments.Update(tx, &v); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "cancelled", "shipment", id, "")
	})
}

// PalletRow is a pallet with its contents.
type PalletRow struct {
	Pallet
	Contents []Content
}

// Cases adds up the cases.
func (p PalletRow) Cases() int {
	n := 0
	for _, c := range p.Contents {
		n += c.Cases
	}
	return n
}

// Calculated is the weight that the pallet should have, 0 = unknown.
func (p PalletRow) Calculated() float64 { return calculated(p.Tare, p.Contents) }

// Weight is the weighed gross weight or, without one, the calculated weight.
func (p PalletRow) Weight() float64 {
	if p.Gross > 0 {
		return p.Gross
	}
	return p.Calculated()
}

// ShipmentView is a shipment with its load.
type ShipmentView struct {
	Shipment
	To      Partner
	Pallets []PalletRow
	History []audit.Entry
}

// Weight adds up the known weights. exact is false when one is missing.
func (v ShipmentView) Weight() float64 {
	kg := 0.0
	for _, p := range v.Pallets {
		kg += p.Weight()
	}
	return kg
}

// Unknown counts pallets without any weight.
func (v ShipmentView) Unknown() int {
	n := 0
	for _, p := range v.Pallets {
		if p.Weight() == 0 {
			n++
		}
	}
	return n
}

// Cases adds up the cases.
func (v ShipmentView) Cases() int {
	n := 0
	for _, p := range v.Pallets {
		n += p.Cases()
	}
	return n
}

// ShipmentByID returns one shipment.
func (s *Service) ShipmentByID(id int64) (ShipmentView, error) {
	var out ShipmentView
	err := s.db.View(func(tx *store.Tx) error {
		v, err := s.shipments.Get(tx, id)
		if err != nil {
			return err
		}
		out.Shipment = v
		if out.To, err = s.partners.Get(tx, v.PartnerID); err != nil {
			return err
		}
		out.Pallets = s.rows(tx, func(p Pallet) bool { return p.ShipmentID == id })
		out.History = s.log.For(tx, "shipment", id)
		return nil
	})
	return out, err
}

func (s *Service) rows(tx *store.Tx, pick func(Pallet) bool) []PalletRow {
	all := s.pallets.List(tx, pick)
	place := make(map[int64]int, len(all))
	out := make([]PalletRow, len(all))
	for i, p := range all {
		out[i].Pallet, place[p.ID] = p, i
	}
	for _, c := range s.contents.List(tx, func(c Content) bool { _, ok := place[c.PalletID]; return ok }) {
		out[place[c.PalletID]].Contents = append(out[place[c.PalletID]].Contents, c)
	}
	return out
}

// ShipmentRow is a shipment with the number of loaded pallets.
type ShipmentRow struct {
	Shipment
	Loaded int
}

// Shipments lists shipments, the newest first.
func (s *Service) Shipments(f Filter) ([]ShipmentRow, error) {
	var out []ShipmentRow
	err := s.db.View(func(tx *store.Tx) error {
		n := map[int64]int{}
		for _, p := range s.pallets.List(tx, func(p Pallet) bool { return p.ShipmentID != 0 }) {
			n[p.ShipmentID]++
		}
		for _, v := range s.shipments.List(tx, func(v Shipment) bool {
			return f.in(v.CreatedAt) && (f.State == "" || v.State == f.State) && (f.PartnerID == 0 || v.PartnerID == f.PartnerID) && has(f.Q, v.Number(), v.Partner, v.Order, v.Vehicle)
		}) {
			out = append(out, ShipmentRow{v, n[v.ID]})
		}
		return nil
	})
	slices.Reverse(out)
	return out, err
}
