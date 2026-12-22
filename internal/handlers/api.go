package handlers

import (
	"strings"
	"time"

	"zenvosoft.com/pallet-label-and-sscc-generator/internal/domain"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/auth"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/fault"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/web"
)

func (h *handler) registerAPI(app *web.App) {
	app.API("POST /api/v1/pallets", auth.Operator, h.apiCreate)
	app.API("GET /api/v1/pallets/{sscc}", auth.Viewer, h.apiPallet)
	app.API("POST /api/v1/pallets/{sscc}/label", auth.Operator, h.apiLabel)
	app.API("POST /api/v1/pallets/{sscc}/verify", auth.Operator, h.apiVerify)
	app.API("GET /api/v1/shipments/{id}", auth.Viewer, h.apiShipment)
	app.API("POST /api/v1/shipments/{id}/load", auth.Operator, h.apiLoad)
}

type apiContent struct {
	Item       string `json:"item"`
	Name       string `json:"name"`
	GTIN       string `json:"gtin"`
	Lot        string `json:"lot,omitempty"`
	BestBefore string `json:"best_before,omitempty"`
	Expiry     string `json:"expiry,omitempty"`
	Cases      int    `json:"cases"`
}

type apiPalletBody struct {
	SSCC     string       `json:"sscc"`
	ID       int64        `json:"id"`
	State    string       `json:"state"`
	Receiver string       `json:"receiver,omitempty"`
	Order    string       `json:"order,omitempty"`
	Place    string       `json:"place,omitempty"`
	Gross    float64      `json:"gross_kg"` // weighed, or calculated when Weighed is false
	Weighed  bool         `json:"weighed"`
	Contents []apiContent `json:"contents"`
	Built    time.Time    `json:"built"`
	Labels   int          `json:"labels_printed"`
	Shipment string       `json:"shipment,omitempty"`
	From     []string     `json:"built_from,omitempty"`
	To       []string     `json:"restacked_to,omitempty"`
}

func palletBody(p domain.PalletRow) apiPalletBody {
	out := apiPalletBody{SSCC: p.SSCC, ID: p.ID, State: p.State, Receiver: p.Partner, Order: p.Order, Place: p.Place, Gross: p.Weight(), Weighed: p.Gross > 0, Contents: []apiContent{}, Built: p.CreatedAt, Labels: p.Prints}
	for _, x := range p.Contents {
		c := apiContent{Item: x.Code, Name: x.Name, GTIN: x.GTIN, Lot: x.Lot, Cases: x.Cases}
		if x.DateAI == domain.Expiry {
			c.Expiry = day(x.Date)
		} else {
			c.BestBefore = day(x.Date)
		}
		out.Contents = append(out.Contents, c)
	}
	return out
}

func viewBody(v domain.PalletView) apiPalletBody {
	out := palletBody(v.PalletRow)
	if v.Shipment.ID != 0 {
		out.Shipment = v.Shipment.Number()
	}
	for _, l := range v.Before {
		out.From = append(out.From, l.From)
	}
	for _, l := range v.After {
		out.To = append(out.To, l.To)
	}
	return out
}

// apiCreate numbers a pallet for a palletizer or another system. A repeated
// ref returns the pallet that exists.
func (h *handler) apiCreate(c *web.Ctx) error {
	var in struct {
		Ref      string  `json:"ref"`
		Range    string  `json:"range"`
		Item     string  `json:"item"`
		Lot      string  `json:"lot"`
		Date     string  `json:"date"`
		Cases    int     `json:"cases"`
		Gross    float64 `json:"gross_kg"`
		Receiver string  `json:"receiver"`
		Order    string  `json:"order"`
		Place    string  `json:"place"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	switch {
	case in.Item == "":
		return fault.Invalid("item", "Send the code or the GTIN of the item.")
	case len(in.Ref) > 60 || len(in.Place) > 30:
		return fault.Invalid("", "ref has at most 60 characters, place at most 30.")
	case in.Gross < 0 || in.Gross > 1e5:
		return fault.Invalid("gross_kg", "The gross weight is not possible.")
	}
	var date time.Time
	if in.Date != "" {
		var err error
		if date, err = time.Parse("2006-01-02", in.Date); err != nil {
			return fault.Invalid("date", "Send the date as YYYY-MM-DD.")
		}
	}
	item, receiver, pool, _, err := h.svc.Resolve(domain.Codes{Item: in.Item, Receiver: in.Receiver, Range: in.Range})
	if err != nil {
		return err
	}
	rows, err := h.svc.CreatePallets(c.Actor(), domain.NewPallet{PoolID: pool, PartnerID: receiver, Order: in.Order, Place: in.Place, Gross: in.Gross, Count: 1, Ref: in.Ref,
		Content: domain.NewContent{ItemID: item, Lot: in.Lot, Date: date, Cases: in.Cases}})
	if err != nil {
		return err
	}
	v, err := h.svc.PalletByID(rows[0].ID)
	if err != nil {
		return err
	}
	return c.JSON(200, viewBody(v))
}

func (h *handler) apiPallet(c *web.Ctx) error {
	v, err := h.svc.PalletBySSCC(c.R.PathValue("sscc"))
	if err != nil {
		return err
	}
	return c.JSON(200, viewBody(v))
}

// apiLabel prints on a printer of this application or, without one, returns
// ZPL for the caller to print. Both fix the contents of the pallet.
func (h *handler) apiLabel(c *web.Ctx) error {
	var in struct {
		Printer string `json:"printer"`
		Copies  int    `json:"copies"`
		Reason  string `json:"reason"`
		Format  string `json:"format"`
		DPI     string `json:"dpi"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	if len(in.Reason) > 200 {
		return fault.Invalid("reason", "reason has at most 200 characters.")
	}
	dpi, err := dpiOf(in.DPI)
	if err != nil {
		return err
	}
	v, err := h.svc.PalletBySSCC(c.R.PathValue("sscc"))
	if err != nil {
		return err
	}
	_, _, _, id, err := h.svc.Resolve(domain.Codes{Printer: in.Printer})
	if err != nil {
		return err
	}
	out := struct {
		SSCC  string `json:"sscc"`
		State string `json:"state"`
		ZPL   string `json:"zpl,omitempty"`
	}{SSCC: v.SSCC}
	if id == 0 { // before the state changes: an unknown format must not count as printed
		if out.ZPL, err = h.svc.ZPL(v.SSCC, in.Format, dpi); err != nil {
			return err
		}
	}
	if err := h.svc.PrintLabels(c.Actor(), []int64{v.ID}, id, "API", max(in.Copies, 1), strings.TrimSpace(in.Reason)); err != nil {
		return err
	}
	if v, err = h.svc.PalletByID(v.ID); err != nil {
		return err
	}
	out.State = v.State
	return c.JSON(200, out)
}

func (h *handler) apiVerify(c *web.Ctx) error {
	var in struct {
		Codes []string `json:"codes"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	v, err := h.svc.PalletBySSCC(c.R.PathValue("sscc"))
	if err != nil {
		return err
	}
	s, err := h.svc.Verify(c.Actor(), v.ID, strings.Join(in.Codes, "\n"))
	if err != nil {
		return err
	}
	return c.JSON(200, struct {
		OK      bool   `json:"ok"`
		Problem string `json:"problem,omitempty"`
	}{s.OK, s.Problem})
}

type apiShipmentBody struct {
	Shipment string          `json:"shipment"`
	State    string          `json:"state"`
	Receiver string          `json:"receiver"`
	GLN      string          `json:"receiver_gln,omitempty"`
	Order    string          `json:"order,omitempty"`
	Vehicle  string          `json:"vehicle,omitempty"`
	Planned  int             `json:"planned_pallets"`
	Departed *time.Time      `json:"departed,omitempty"`
	Cases    int             `json:"cases"`
	Gross    float64         `json:"gross_kg"`
	Pallets  []apiPalletBody `json:"pallets"`
}

func (h *handler) apiShipment(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.ShipmentByID(id)
	if err != nil {
		return err
	}
	out := apiShipmentBody{Shipment: v.Number(), State: v.State, Receiver: v.Partner, GLN: v.To.GLN, Order: v.Order, Vehicle: v.Vehicle, Planned: v.Planned, Cases: v.Cases(), Gross: v.Weight(), Pallets: []apiPalletBody{}}
	if !v.DepartedAt.IsZero() {
		out.Departed = &v.DepartedAt
	}
	for _, p := range v.Pallets {
		out.Pallets = append(out.Pallets, palletBody(p))
	}
	return c.JSON(200, out)
}

func (h *handler) apiLoad(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	var in struct {
		Scan string `json:"scan"`
	}
	if err := c.ReadJSON(&in); err != nil {
		return err
	}
	p, err := h.svc.Load(c.Actor(), id, in.Scan)
	if err != nil {
		return err
	}
	return c.JSON(200, struct {
		SSCC string `json:"sscc"`
		OK   bool   `json:"ok"`
	}{p.SSCC, true})
}
