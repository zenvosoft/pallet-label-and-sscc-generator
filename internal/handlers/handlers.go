// Package handlers connects HTTP routes to the pallet service.
package handlers

import (
	"cmp"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"zenvosoft.com/pallet-label-and-sscc-generator/internal/domain"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/auth"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/fault"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/web"
)

type handler struct{ svc *domain.Service }

// Register adds every route of the application.
func Register(app *web.App, svc *domain.Service) {
	h := &handler{svc: svc}

	app.Page("GET /dashboard", auth.Viewer, h.dashboard)
	app.Page("POST /find", auth.Viewer, h.find)

	app.Page("GET /pallets", auth.Viewer, h.pallets)
	app.Page("GET /pallets.csv", auth.Viewer, h.palletsCSV)
	app.Page("GET /pallets/new", auth.Operator, h.palletForm)
	app.Page("POST /pallets/new", auth.Operator, h.palletSave)
	app.Page("GET /pallets/{id}", auth.Viewer, h.pallet)
	app.Page("POST /pallets/{id}/details", auth.Operator, h.palletDetails)
	app.Page("POST /pallets/{id}/contents", auth.Operator, h.contentAdd)
	app.Page("POST /contents/{id}/remove", auth.Operator, h.contentRemove)
	app.Page("POST /pallets/{id}/verify", auth.Operator, h.verify)
	app.Page("POST /pallets/{id}/void", auth.Supervisor, h.void)
	app.Page("GET /pallets/{id}/restack", auth.Operator, h.restackForm)
	app.Page("POST /pallets/{id}/split", auth.Operator, h.split)
	app.Page("POST /pallets/{id}/merge", auth.Operator, h.merge)
	app.Page("GET /pallets/{id}/label.zpl", auth.Viewer, h.labelZPL)
	app.Page("GET /labels", auth.Operator, h.labels)
	app.Page("POST /labels", auth.Operator, h.labelsPrint)
	app.Page("GET /sheet", auth.Viewer, h.sheet)

	app.Page("GET /shipments", auth.Viewer, h.shipments)
	app.Page("GET /shipments/new", auth.Operator, h.shipmentForm)
	app.Page("POST /shipments/new", auth.Operator, h.shipmentSave)
	app.Page("GET /shipments/{id}", auth.Viewer, h.shipment)
	app.Page("GET /shipments/{id}/edit", auth.Operator, h.shipmentForm)
	app.Page("POST /shipments/{id}/edit", auth.Operator, h.shipmentSave)
	app.Page("GET /shipments/{id}/despatch.csv", auth.Viewer, h.despatchCSV)
	app.Page("POST /shipments/{id}/load", auth.Operator, h.load)
	app.Page("POST /pallets/{id}/unload", auth.Operator, h.unload)
	app.Page("POST /shipments/{id}/depart", auth.Operator, h.depart)
	app.Page("POST /shipments/{id}/cancel", auth.Operator, h.shipmentCancel)

	h.registerSetup(app)
	h.registerAPI(app)
}

// formFault turns the errors of a small form into one message, for forms that
// have no page of their own to show again.
func formFault(f *web.Form) error {
	if f.OK() {
		return nil
	}
	msgs := make([]string, 0, len(f.Errors))
	for _, m := range f.Errors {
		msgs = append(msgs, m)
	}
	slices.Sort(msgs)
	return fault.Invalid("", "%s", strings.Join(msgs, " "))
}

// act runs a button for the record in the path and goes to a page.
func act(c *web.Ctx, do func(id int64) error, to, message string) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := do(id); err != nil {
		return err
	}
	return c.Redirect(fmt.Sprintf(to, id), "ok", message)
}

func optionalID(c *web.Ctx) (int64, error) {
	if c.R.PathValue("id") == "" {
		return 0, nil
	}
	return c.PathID()
}

// show sends a page with status 422 when its form has errors.
func show(c *web.Ctx, f *web.Form, page, title string, data any) error {
	if f.OK() {
		return c.Render(page, title, data)
	}
	return c.RenderInvalid(page, title, data)
}

func whole(v int) string { return strconv.Itoa(v) }

func fixed(v float64, digits int) string { return strconv.FormatFloat(v, 'f', digits, 64) }

func queryID(c *web.Ctx, name string) int64 {
	n, _ := strconv.ParseInt(c.Query(name), 10, 64) // a bad value means no filter
	return n
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Local().Format("2006-01-02 15:04:05")
}

func day(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format("2006-01-02")
}

func choices[T any](rows []T, id func(T) int64, label func(T) string) []web.Option {
	out := make([]web.Option, len(rows))
	for i, v := range rows {
		out[i] = web.Option{Value: web.IDString(id(v)), Label: label(v)}
	}
	return out
}

func (h *handler) itemOptions(activeOnly bool) ([]web.Option, error) {
	rows, err := h.svc.Items("", activeOnly)
	return choices(rows, func(i domain.Item) int64 { return i.ID }, func(i domain.Item) string { return fmt.Sprintf("%s, %d cases", i.Label(), i.Cases) }), err
}

func (h *handler) partnerOptions(activeOnly bool) ([]web.Option, error) {
	rows, err := h.svc.Partners("", activeOnly)
	return choices(rows, func(p domain.Partner) int64 { return p.ID }, domain.Partner.Label), err
}

func (h *handler) poolOptions() ([]web.Option, error) {
	rows, err := h.svc.Pools(true)
	return choices(rows, func(p domain.Pool) int64 { return p.ID }, domain.Pool.Label), err
}

func (h *handler) printerOptions() ([]web.Option, error) {
	rows, err := h.svc.Printers(true)
	return choices(rows, func(p domain.Printer) int64 { return p.ID }, func(p domain.Printer) string { return p.Code + ", " + strings.ToUpper(p.Format) }), err
}

func (h *handler) dashboard(c *web.Ctx) error {
	b, err := h.svc.Dashboard()
	if err != nil {
		return err
	}
	return c.Render("dashboard", "Dashboard", b)
}

func (h *handler) find(c *web.Ctx) error {
	p, err := h.svc.Find(c.Form().Get("scan"))
	if err != nil {
		return err
	}
	return c.Redirect(fmt.Sprintf("/pallets/%d", p.ID), "info", "Found "+p.SSCC+".")
}

// ---- pallets

var palletStates = []web.Option{
	{Value: domain.House, Label: "In the house"}, {Value: domain.Building, Label: "No label yet"}, {Value: domain.Labelled, Label: "Labelled"}, {Value: domain.Verified, Label: "Label checked"},
	{Value: domain.Shipped, Label: "Shipped"}, {Value: domain.Dissolved, Label: "Restacked"}, {Value: domain.Void, Label: "Given up"},
}

var shipmentStates = []web.Option{{Value: domain.Loading, Label: "Loading"}, {Value: domain.Departed, Label: "Departed"}, {Value: domain.Stopped, Label: "Cancelled"}}

// filter reads the filter of a list. A wrong date is shown in the form and
// gives an empty list.
func filter(c *web.Ctx) (domain.Filter, *web.Form) {
	values := map[string]string{}
	for _, k := range []string{"q", "status", "item", "receiver", "from", "to"} {
		values[k] = c.Query(k)
	}
	f := web.NewForm(values)
	return domain.Filter{Q: f.Get("q"), State: f.Get("status"), ItemID: queryID(c, "item"), PartnerID: queryID(c, "receiver"),
		From: f.Date("from", "From", false), To: f.Date("to", "To", false)}, f
}

type listData struct {
	F         *web.Form
	States    []web.Option
	Items     []web.Option
	Partners  []web.Option
	Pallets   []domain.PalletRow
	Shipments []domain.ShipmentRow
	Pager     web.Pager
	Export    string
}

func (h *handler) pallets(c *web.Ctx) error {
	q, f := filter(c)
	d := listData{F: f, States: palletStates, Export: "/pallets.csv?" + c.R.URL.RawQuery}
	var err error
	if d.Items, err = h.itemOptions(false); err != nil {
		return err
	}
	if d.Partners, err = h.partnerOptions(false); err != nil {
		return err
	}
	if f.OK() {
		rows, err := h.svc.Pallets(q)
		if err != nil {
			return err
		}
		d.Pallets, d.Pager = web.Paginate(c, rows, 30)
	}
	return show(c, f, "pallets", "Pallets", d)
}

var contentHeader = []string{"sscc", "state", "receiver", "order", "place", "item", "item_name", "gtin", "lot", "date_kind", "date", "cases", "weighed_kg", "calculated_kg", "built", "labelled", "ended", "labels_printed", "reason"}

// contentRows writes one line for each line of contents.
func contentRows(rows []domain.PalletRow) [][]string {
	var out [][]string
	for _, p := range rows {
		for _, x := range p.Contents {
			kind := map[string]string{domain.BestBefore: "best before", domain.Expiry: "expiry"}[x.DateAI]
			out = append(out, []string{p.SSCC, p.State, p.Partner, p.Order, p.Place, x.Code, x.Name, x.GTIN, x.Lot, kind, day(x.Date), whole(x.Cases), fixed(p.Gross, 1), fixed(p.Calculated(), 1),
				stamp(p.CreatedAt), stamp(p.LabelledAt), stamp(p.EndedAt), whole(p.Prints), p.Reason})
		}
	}
	return out
}

func (h *handler) palletsCSV(c *web.Ctx) error {
	q, f := filter(c)
	if err := formFault(f); err != nil {
		return err
	}
	rows, err := h.svc.Pallets(q)
	if err != nil {
		return err
	}
	return c.CSV("pallets.csv", contentHeader, contentRows(rows))
}

type palletFormData struct {
	F                      *web.Form
	Pools, Items, Partners []web.Option
	Most                   int
}

func (h *handler) palletPage(c *web.Ctx, f *web.Form) error {
	d := palletFormData{F: f, Most: domain.MaxSeries}
	var err error
	if d.Pools, err = h.poolOptions(); err != nil {
		return err
	}
	if d.Items, err = h.itemOptions(true); err != nil {
		return err
	}
	if d.Partners, err = h.partnerOptions(true); err != nil {
		return err
	}
	if f.Get("pool_id") == "" && len(d.Pools) > 0 {
		f.Values.Set("pool_id", d.Pools[0].Value)
	}
	return show(c, f, "pallet_form", "New pallets", d)
}

func (h *handler) palletForm(c *web.Ctx) error {
	return h.palletPage(c, web.NewForm(map[string]string{"count": "1", "item_id": c.Query("item"), "lot": c.Query("lot"), "date": c.Query("date"), "partner_id": c.Query("receiver"), "order": c.Query("order")}))
}

func contentOf(f *web.Form) domain.NewContent {
	return domain.NewContent{ItemID: f.ID("item_id", "Item", true), Lot: f.Text("lot", "Lot", 20, false), Date: f.Date("date", "Date", false), Cases: int(f.Int("cases", "Cases", 1, 99_999_999, false))}
}

func (h *handler) palletSave(c *web.Ctx) error {
	f := c.Form()
	in := domain.NewPallet{PoolID: f.ID("pool_id", "Number range", true), PartnerID: f.ID("partner_id", "Receiver", false), Order: f.Text("order", "Order of the customer", 30, false), Place: f.Text("place", "Place", 30, false),
		Gross: f.Float("gross", "Weighed gross weight", 0, 1e5, false), Count: int(f.Int("count", "Pallets", 1, domain.MaxSeries, true)), Content: contentOf(f)}
	if f.OK() {
		rows, err := h.svc.CreatePallets(c.Actor(), in)
		if err == nil {
			ids := make([]string, len(rows))
			for i, p := range rows {
				ids[i] = web.IDString(p.ID)
			}
			if len(rows) == 1 {
				return c.Redirect("/pallets/"+ids[0], "ok", "Pallet "+rows[0].SSCC+" added.")
			}
			return c.Redirect("/labels?ids="+strings.Join(ids, ","), "ok", fmt.Sprintf("%d pallets added.", len(rows)))
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return h.palletPage(c, f)
}

type palletData struct {
	P                         domain.PalletView
	Details                   *web.Form
	Items, Partners, Printers []web.Option
	Verify                    bool // the label has to be checked before loading
	Next                      string
}

func (h *handler) pallet(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.PalletByID(id)
	if err != nil {
		return err
	}
	conf, err := h.svc.Settings()
	if err != nil {
		return err
	}
	gross := ""
	if v.Gross > 0 {
		gross = web.FormatFloat(v.Gross)
	}
	d := palletData{P: v, Verify: conf.Verify, Details: web.NewForm(map[string]string{"partner_id": web.IDString(v.PartnerID), "order": v.Order, "place": v.Place, "gross": gross})}
	if d.Items, err = h.itemOptions(true); err != nil {
		return err
	}
	if d.Partners, err = h.partnerOptions(true); err != nil {
		return err
	}
	if d.Printers, err = h.printerOptions(); err != nil {
		return err
	}
	if x := v.Contents[0]; len(v.Contents) == 1 {
		d.Next = "/pallets/new?" + url.Values{"item": {web.IDString(x.ItemID)}, "lot": {x.Lot}, "date": {day(x.Date)}, "receiver": {web.IDString(v.PartnerID)}, "order": {v.Order}}.Encode()
	}
	return c.Render("pallet", "Pallet "+v.SSCC, d)
}

func (h *handler) palletDetails(c *web.Ctx) error {
	f := c.Form()
	d := domain.Details{PartnerID: f.ID("partner_id", "Receiver", false), Order: f.Text("order", "Order", 30, false), Place: f.Text("place", "Place", 30, false), Gross: f.Float("gross", "Weighed gross weight", 0, 1e5, false)}
	if err := formFault(f); err != nil {
		return err
	}
	return act(c, func(id int64) error { return h.svc.ChangePallet(c.Actor(), id, d) }, "/pallets/%d", "Pallet changed.")
}

func (h *handler) contentAdd(c *web.Ctx) error {
	f := c.Form()
	in := contentOf(f)
	if err := formFault(f); err != nil {
		return err
	}
	return act(c, func(id int64) error { return h.svc.AddContent(c.Actor(), id, in) }, "/pallets/%d", "Cases added.")
}

func (h *handler) contentRemove(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	pallet, err := h.svc.RemoveContent(c.Actor(), id)
	if err != nil {
		return err
	}
	return c.Redirect(fmt.Sprintf("/pallets/%d", pallet), "ok", "Line removed.")
}

func (h *handler) verify(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	s, err := h.svc.Verify(c.Actor(), id, c.Form().Values.Get("codes"))
	if err != nil {
		return err
	}
	if !s.OK {
		return c.Redirect(fmt.Sprintf("/pallets/%d", id), "info", "Wrong label: "+s.Problem)
	}
	return c.Redirect(fmt.Sprintf("/pallets/%d", id), "ok", "The label is right.")
}

// reasonOf reads the reason that some buttons need.
func reasonOf(c *web.Ctx) (string, error) {
	f := c.Form()
	reason := f.Text("reason", "Reason", 200, true)
	return reason, formFault(f)
}

func (h *handler) void(c *web.Ctx) error {
	reason, err := reasonOf(c)
	if err != nil {
		return err
	}
	return act(c, func(id int64) error { return h.svc.GiveUp(c.Actor(), id, reason) }, "/pallets/%d", "Pallet given up. Destroy its label. The number is not used again.")
}

func (h *handler) restackForm(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.PalletByID(id)
	if err != nil {
		return err
	}
	return c.Render("restack", "Restack "+v.SSCC, v)
}

func restacked(c *web.Ctx, rows []domain.Pallet, err error) error {
	if err != nil {
		return err
	}
	ids := make([]string, len(rows))
	for i, p := range rows {
		ids[i] = web.IDString(p.ID)
	}
	return c.Redirect("/labels?ids="+strings.Join(ids, ","), "ok", "Restacked. Remove the old labels and print the new ones.")
}

func (h *handler) split(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	reason := f.Text("reason", "Reason", 200, true)
	moved := map[int64]int{}
	for k := range f.Values {
		if n, err := strconv.ParseInt(strings.TrimPrefix(k, "line_"), 10, 64); err == nil && strings.HasPrefix(k, "line_") {
			moved[n] = int(f.Int(k, "Cases to move", 0, 99_999_999, false))
		}
	}
	if err := formFault(f); err != nil {
		return err
	}
	rows, err := h.svc.Restack(c.Actor(), []int64{id}, moved, reason)
	return restacked(c, rows, err)
}

func (h *handler) merge(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	reason, err := reasonOf(c)
	if err != nil {
		return err
	}
	rows, err := h.svc.Merge(c.Actor(), id, c.Form().Values.Get("scans"), reason)
	return restacked(c, rows, err)
}

// ---- labels

// idList reads ids=1,2 and ids=1&ids=2.
func idList(values []string) ([]int64, error) {
	var out []int64
	for _, v := range strings.Split(strings.Join(values, ","), ",") {
		if v == "" {
			continue
		}
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id < 1 {
			return nil, fault.Invalid("", "Choose pallets from the list.")
		}
		out = append(out, id)
	}
	if len(out) == 0 || len(out) > domain.MaxSeries {
		return nil, fault.Invalid("", "Choose 1 to %d pallets from the list.", domain.MaxSeries)
	}
	return out, nil
}

func join(ids []int64) string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = web.IDString(id)
	}
	return strings.Join(out, ",")
}

func (h *handler) labels(c *web.Ctx) error {
	ids, err := idList(c.R.URL.Query()["ids"])
	if err != nil {
		return err
	}
	d := struct {
		IDs      string
		Rows     []domain.PalletRow
		Printers []web.Option
		Again    bool
	}{IDs: join(ids)}
	if d.Rows, err = h.svc.PalletsByID(ids); err != nil {
		return err
	}
	for _, p := range d.Rows {
		d.Again = d.Again || p.Prints > 0
	}
	if d.Printers, err = h.printerOptions(); err != nil {
		return err
	}
	return c.Render("labels", "Print labels", d)
}

func (h *handler) labelsPrint(c *web.Ctx) error {
	f := c.Form()
	ids, err := idList(f.Values["ids"])
	if err != nil {
		return err
	}
	printerID := f.ID("printer_id", "Printer", false)
	copies, reason := int(f.Int("copies", "Labels for each pallet", 1, 4, true)), f.Text("reason", "Reason", 200, false)
	if err := formFault(f); err != nil {
		return err
	}
	if err := h.svc.PrintLabels(c.Actor(), ids, printerID, "browser", copies, reason); err != nil {
		return err
	}
	switch {
	case printerID == 0:
		return c.Redirect(fmt.Sprintf("/sheet?copies=%d&ids=%s", copies, join(ids)), "ok", "The labels are ready. Print them now.")
	case len(ids) == 1:
		return c.Redirect("/pallets/"+join(ids), "ok", "The label was sent to the printer.")
	}
	return c.Redirect("/labels?ids="+join(ids), "ok", fmt.Sprintf("Labels of %d pallets were sent to the printer.", len(ids)))
}

// sheet shows labels in real size for the print dialog of the browser.
func (h *handler) sheet(c *web.Ctx) error {
	ids, err := idList(c.R.URL.Query()["ids"])
	if err != nil {
		return err
	}
	rows, err := h.svc.Labels(ids)
	if err != nil {
		return err
	}
	copies := 1
	if n := queryID(c, "copies"); n >= 1 && n <= 4 {
		copies = int(n)
	}
	d := struct {
		Labels any
		W, H   float64
		N      int
		Back   string
	}{W: rows[0].MMW, H: rows[0].MMH, N: len(rows) * copies, Back: "/labels?ids=" + join(ids)}
	all := rows[:0:0]
	for _, r := range rows {
		for range copies {
			all = append(all, r)
		}
	}
	d.Labels = all
	return c.Render("sheet", "Labels", d)
}

func dpiOf(text string) (int, error) {
	switch text {
	case "", "203":
		return 203, nil
	case "300":
		return 300, nil
	case "600":
		return 600, nil
	}
	return 0, fault.Invalid("dpi", "The resolution must be 203, 300 or 600 dpi.")
}

func (h *handler) labelZPL(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	dpi, err := dpiOf(c.Query("dpi"))
	if err != nil {
		return err
	}
	v, err := h.svc.PalletByID(id)
	if err != nil {
		return err
	}
	body, err := h.svc.ZPL(v.SSCC, c.Query("format"), dpi)
	if err != nil {
		return err
	}
	c.W.Header().Set("Content-Type", "text/plain; charset=utf-8")
	c.W.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", v.SSCC+".zpl"))
	c.W.WriteHeader(http.StatusOK)
	_, err = c.W.Write([]byte(body))
	return err
}

// ---- shipments

func (h *handler) shipments(c *web.Ctx) error {
	q, f := filter(c)
	d := listData{F: f, States: shipmentStates}
	var err error
	if d.Partners, err = h.partnerOptions(false); err != nil {
		return err
	}
	if f.OK() {
		rows, err := h.svc.Shipments(q)
		if err != nil {
			return err
		}
		d.Shipments, d.Pager = web.Paginate(c, rows, 30)
	}
	return show(c, f, "shipments", "Shipments", d)
}

func (h *handler) shipmentPage(c *web.Ctx, f *web.Form, id int64) error {
	d := formData{F: f, Title: "New shipment", ID: id}
	if id != 0 {
		d.Title = "Change shipment"
	}
	var err error
	if d.A, err = h.partnerOptions(true); err != nil {
		return err
	}
	return show(c, f, "shipment_form", d.Title, d)
}

func (h *handler) shipmentForm(c *web.Ctx) error {
	id, err := optionalID(c)
	if err != nil {
		return err
	}
	if id == 0 {
		return h.shipmentPage(c, web.NewForm(map[string]string{"planned": "0"}), 0)
	}
	v, err := h.svc.ShipmentByID(id)
	if err != nil {
		return err
	}
	return h.shipmentPage(c, web.NewForm(map[string]string{"partner_id": web.IDString(v.PartnerID), "order": v.Order, "vehicle": v.Vehicle, "planned": whole(v.Planned)}), id)
}

func (h *handler) shipmentSave(c *web.Ctx) error {
	id, err := optionalID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	v := domain.Shipment{PartnerID: f.ID("partner_id", "Receiver", true), Order: f.Text("order", "Order of the customer", 30, false), Vehicle: f.Text("vehicle", "Vehicle", 40, false), Planned: int(f.Int("planned", "Planned pallets", 0, 1000, true))}
	v.ID = id
	if f.OK() {
		id, err := h.svc.SaveShipment(c.Actor(), v)
		if err == nil {
			return c.Redirect(fmt.Sprintf("/shipments/%d", id), "ok", "Shipment saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return h.shipmentPage(c, f, id)
}

func (h *handler) shipment(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.ShipmentByID(id)
	if err != nil {
		return err
	}
	return c.Render("shipment", "Shipment "+v.Number(), v)
}

func (h *handler) load(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	p, err := h.svc.Load(c.Actor(), id, c.Form().Get("scan"))
	if err != nil {
		return err
	}
	return c.Redirect(fmt.Sprintf("/shipments/%d", id), "ok", "Loaded "+p.SSCC+".")
}

func (h *handler) unload(c *web.Ctx) error {
	reason, err := reasonOf(c)
	if err != nil {
		return err
	}
	id, err := c.PathID()
	if err != nil {
		return err
	}
	ship, err := h.svc.Unload(c.Actor(), id, reason)
	if err != nil {
		return err
	}
	return c.Redirect(fmt.Sprintf("/shipments/%d", ship), "ok", "Pallet taken off.")
}

func (h *handler) depart(c *web.Ctx) error {
	f := c.Form()
	note := f.Text("note", "Remark", 200, false)
	if err := formFault(f); err != nil {
		return err
	}
	return act(c, func(id int64) error { return h.svc.Depart(c.Actor(), id, note) }, "/shipments/%d", "The shipment has left.")
}

func (h *handler) shipmentCancel(c *web.Ctx) error {
	return act(c, func(id int64) error { return h.svc.CancelShipment(c.Actor(), id) }, "/shipments/%d", "Shipment cancelled.")
}

func (h *handler) despatchCSV(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.ShipmentByID(id)
	if err != nil {
		return err
	}
	header := append([]string{"shipment", "shipment_order", "vehicle", "departed", "receiver_gln"}, contentHeader...)
	rows := contentRows(v.Pallets)
	for i := range rows {
		rows[i] = append([]string{v.Number(), cmp.Or(v.Order, rows[i][3]), v.Vehicle, stamp(v.DepartedAt), v.To.GLN}, rows[i]...)
	}
	return c.CSV("despatch-"+v.Number()+".csv", header, rows)
}
