package handlers

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"zenvosoft.com/pallet-label-and-sscc-generator/internal/domain"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/logistic"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/auth"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/fault"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/web"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/printer"
)

func (h *handler) registerSetup(app *web.App) {
	app.Page("GET /items", auth.Viewer, h.items)
	app.Page("GET /items/new", auth.Supervisor, h.itemForm)
	app.Page("POST /items/new", auth.Supervisor, h.itemSave)
	app.Page("GET /items/{id}/edit", auth.Supervisor, h.itemForm)
	app.Page("POST /items/{id}/edit", auth.Supervisor, h.itemSave)

	app.Page("GET /receivers", auth.Viewer, h.partners)
	app.Page("GET /receivers/new", auth.Supervisor, h.partnerForm)
	app.Page("POST /receivers/new", auth.Supervisor, h.partnerSave)
	app.Page("GET /receivers/{id}/edit", auth.Supervisor, h.partnerForm)
	app.Page("POST /receivers/{id}/edit", auth.Supervisor, h.partnerSave)

	app.Page("GET /ranges", auth.Viewer, h.pools)
	app.Page("GET /ranges/new", auth.Supervisor, h.poolForm)
	app.Page("POST /ranges/new", auth.Supervisor, h.poolSave)
	app.Page("GET /ranges/{id}/edit", auth.Supervisor, h.poolForm)
	app.Page("POST /ranges/{id}/edit", auth.Supervisor, h.poolSave)

	app.Page("GET /printers", auth.Viewer, h.printers)
	app.Page("GET /printers/new", auth.Supervisor, h.printerForm)
	app.Page("POST /printers/new", auth.Supervisor, h.printerSave)
	app.Page("GET /printers/{id}/edit", auth.Supervisor, h.printerForm)
	app.Page("POST /printers/{id}/edit", auth.Supervisor, h.printerSave)
	app.Page("POST /printers/{id}/check", auth.Operator, h.printerCheck)
	app.Page("GET /practice", auth.Viewer, h.practice)
	app.Page("POST /practice", auth.Operator, h.practiceSet)

	app.Page("GET /reports", auth.Viewer, h.reports)
	app.Page("GET /reports.csv", auth.Viewer, h.reportsCSV)
	app.Page("GET /settings", auth.Supervisor, h.settings)
	app.Page("POST /settings", auth.Supervisor, h.settingsSave)
}

type formData struct {
	F     *web.Form
	Title string
	ID    int64
	A, B  []web.Option
}

// title names a form for a new or an existing record.
func title(id int64, what string) string {
	if id == 0 {
		return "Add " + what
	}
	return "Change " + what
}

// searched is a list with a search field.
type searched[T any] struct {
	F     *web.Form
	Rows  []T
	Pager web.Pager
}

func search[T any](c *web.Ctx, page, title string, find func(q string) ([]T, error)) error {
	rows, err := find(c.Query("q"))
	if err != nil {
		return err
	}
	d := searched[T]{F: web.NewForm(map[string]string{"q": c.Query("q")})}
	d.Rows, d.Pager = web.Paginate(c, rows, 30)
	return c.Render(page, title, d)
}

// saved finishes a form: it goes to the list, or shows the form with its error.
func saved(c *web.Ctx, f *web.Form, err error, list, message string, again func() error) error {
	if f.OK() && err == nil {
		return c.Redirect(list, "ok", message)
	}
	if err != nil && !f.Absorb(err) {
		return err
	}
	return again()
}

// ---- items

var dateOptions = []web.Option{{Value: domain.NoDate, Label: "No date"}, {Value: domain.BestBefore, Label: "Best before (15)"}, {Value: domain.Expiry, Label: "Expiry (17)"}}

func (h *handler) items(c *web.Ctx) error {
	return search(c, "items", "Items", func(q string) ([]domain.Item, error) { return h.svc.Items(q, false) })
}

func itemPage(c *web.Ctx, f *web.Form, id int64) error {
	return show(c, f, "item_form", title(id, "item"), formData{F: f, Title: title(id, "item"), ID: id, A: dateOptions})
}

func (h *handler) itemForm(c *web.Ctx) error {
	id, err := optionalID(c)
	if err != nil {
		return err
	}
	if id == 0 {
		return itemPage(c, web.NewForm(map[string]string{"date": domain.BestBefore, "lot": "on", "weight": "0", "tare": "25"}), 0)
	}
	v, err := h.svc.ItemByID(id)
	if err != nil {
		return err
	}
	return itemPage(c, web.NewForm(map[string]string{"code": v.Code, "name": v.Name, "gtin": v.GTIN, "cases": whole(v.Cases), "weight": web.FormatFloat(v.Weight), "tare": web.FormatFloat(v.Tare), "date": v.Date, "lot": web.Checked(v.Lot), "active": web.Checked(v.Active)}), id)
}

func (h *handler) itemSave(c *web.Ctx) error {
	id, err := optionalID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	v := domain.Item{Code: f.Text("code", "Code", 20, true), Name: f.Text("name", "Name", 80, true), GTIN: f.Text("gtin", "GTIN of the case", 20, true), Cases: int(f.Int("cases", "Cases on a full pallet", 1, 99_999, true)),
		Weight: f.Float("weight", "Gross weight of a case", 0, 2000, true), Tare: f.Float("tare", "Weight of the empty pallet", 0, 500, true), Date: f.Choice("date", "Date on the label", dateOptions, true), Lot: f.Bool("lot"), Active: f.Bool("active")}
	v.ID = id
	if f.OK() {
		_, err = h.svc.SaveItem(c.Actor(), v)
	}
	return saved(c, f, err, "/items", "Item saved. Pallets that exist keep their values.", func() error { return itemPage(c, f, id) })
}

// ---- receivers

func (h *handler) partners(c *web.Ctx) error {
	return search(c, "receivers", "Receivers", func(q string) ([]domain.Partner, error) { return h.svc.Partners(q, false) })
}

func partnerPage(c *web.Ctx, f *web.Form, id int64) error {
	return show(c, f, "receiver_form", title(id, "receiver"), formData{F: f, Title: title(id, "receiver"), ID: id})
}

func (h *handler) partnerForm(c *web.Ctx) error {
	id, err := optionalID(c)
	if err != nil {
		return err
	}
	if id == 0 {
		return partnerPage(c, web.NewForm(nil), 0)
	}
	v, err := h.svc.PartnerByID(id)
	if err != nil {
		return err
	}
	return partnerPage(c, web.NewForm(map[string]string{"code": v.Code, "name": v.Name, "address": v.Address, "postal": v.Postal, "gln": v.GLN, "active": web.Checked(v.Active)}), id)
}

func (h *handler) partnerSave(c *web.Ctx) error {
	id, err := optionalID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	v := domain.Partner{Code: f.Text("code", "Code", 20, true), Name: f.Text("name", "Name", 60, true), Address: f.Text("address", "Address", 300, false), Postal: f.Text("postal", "Postal code", 20, false), GLN: f.Text("gln", "GLN", 13, false), Active: f.Bool("active")}
	v.ID = id
	if f.OK() {
		_, err = h.svc.SavePartner(c.Actor(), v)
	}
	return saved(c, f, err, "/receivers", "Receiver saved.", func() error { return partnerPage(c, f, id) })
}

// ---- number ranges

func (h *handler) pools(c *web.Ctx) error {
	rows, err := h.svc.Pools(false)
	if err != nil {
		return err
	}
	return c.Render("ranges", "Number ranges", rows)
}

func poolPage(c *web.Ctx, f *web.Form, id int64) error {
	return show(c, f, "range_form", title(id, "number range"), formData{F: f, Title: title(id, "number range"), ID: id})
}

func (h *handler) poolForm(c *web.Ctx) error {
	id, err := optionalID(c)
	if err != nil {
		return err
	}
	if id == 0 {
		return poolPage(c, web.NewForm(map[string]string{"extension": "3", "next": "1"}), 0)
	}
	v, err := h.svc.PoolByID(id)
	if err != nil {
		return err
	}
	return poolPage(c, web.NewForm(map[string]string{"name": v.Name, "extension": v.Extension, "prefix": v.Prefix, "next": fmt.Sprint(v.Next), "active": web.Checked(v.Active)}), id)
}

func (h *handler) poolSave(c *web.Ctx) error {
	id, err := optionalID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	v := domain.Pool{Name: f.Text("name", "Name", 40, true), Extension: f.Text("extension", "Extension digit", 1, true), Prefix: f.Text("prefix", "GS1 company prefix", 12, true), Next: f.Int("next", "Next number", 0, 999_999_999_999, true), Active: f.Bool("active")}
	v.ID = id
	if f.OK() {
		_, err = h.svc.SavePool(c.Actor(), v)
	}
	return saved(c, f, err, "/ranges", "Number range saved.", func() error { return poolPage(c, f, id) })
}

// ---- printers

var (
	dpiOptions    = []web.Option{{Value: "203", Label: "203 dpi (8 dots/mm)"}, {Value: "300", Label: "300 dpi (12 dots/mm)"}, {Value: "600", Label: "600 dpi (24 dots/mm)"}}
	formatOptions = func() []web.Option {
		out := make([]web.Option, len(logistic.Formats))
		for i, f := range logistic.Formats {
			out[i] = web.Option{Value: f.Code, Label: f.Name}
		}
		return out
	}()
)

func (h *handler) printers(c *web.Ctx) error {
	rows, err := h.svc.Printers(false)
	if err != nil {
		return err
	}
	return c.Render("printers", "Printers", rows)
}

func printerPage(c *web.Ctx, f *web.Form, id int64) error {
	return show(c, f, "printer_form", title(id, "printer"), formData{F: f, Title: title(id, "printer"), ID: id, A: dpiOptions, B: formatOptions})
}

func (h *handler) printerForm(c *web.Ctx) error {
	id, err := optionalID(c)
	if err != nil {
		return err
	}
	if id == 0 {
		return printerPage(c, web.NewForm(map[string]string{"dpi": "203", "format": "a5", "ask": "on"}), 0)
	}
	v, err := h.svc.PrinterByID(id)
	if err != nil {
		return err
	}
	return printerPage(c, web.NewForm(map[string]string{"code": v.Code, "address": v.Address, "dpi": whole(v.DPI), "format": v.Format, "ask": web.Checked(v.Ask), "active": web.Checked(v.Active)}), id)
}

func (h *handler) printerSave(c *web.Ctx) error {
	id, err := optionalID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	v := domain.Printer{Code: f.Text("code", "Code", 20, true), Address: f.Text("address", "Address", 100, true), Format: f.Choice("format", "Label", formatOptions, true), Ask: f.Bool("ask"), Active: f.Bool("active")}
	v.ID = id
	if dpi := f.Choice("dpi", "Resolution", dpiOptions, true); dpi != "" {
		if v.DPI, err = dpiOf(dpi); err != nil {
			return err
		}
	}
	if f.OK() {
		_, err = h.svc.SavePrinter(c.Actor(), v)
	}
	return saved(c, f, err, "/printers", "Printer saved.", func() error { return printerPage(c, f, id) })
}

func (h *handler) printerCheck(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := h.svc.TestPrinter(id); err != nil {
		return err
	}
	return c.Redirect("/printers", "ok", "The printer is ready.")
}

func (h *handler) practice(c *web.Ctx) error {
	d := struct {
		On      bool
		Address string
		Count   int
		Formats []printer.Received
		F       *web.Form
	}{F: web.NewForm(nil)}
	if p := h.svc.Practice(); p != nil {
		var st printer.Status
		st, d.Formats, d.Count = p.Snapshot()
		d.On, d.Address = true, p.Address()
		d.F = web.NewForm(map[string]string{"paper": web.Checked(st.PaperOut), "ribbon": web.Checked(st.RibbonOut), "head": web.Checked(st.HeadOpen), "pause": web.Checked(st.Paused)})
	}
	return c.Render("practice", "Practice printer", d)
}

func (h *handler) practiceSet(c *web.Ctx) error {
	p := h.svc.Practice()
	if p == nil {
		return fault.Invalid("", "The practice printer is off. A logistics manager can give it a port in the settings.")
	}
	f := c.Form()
	p.Set(printer.Status{PaperOut: f.Bool("paper"), RibbonOut: f.Bool("ribbon"), HeadOpen: f.Bool("head"), Paused: f.Bool("pause")})
	return c.Redirect("/practice", "ok", "The practice printer reports this from now on.")
}

// ---- reports

func (h *handler) report(c *web.Ctx) (domain.Report, *web.Form, error) {
	q, f := filter(c)
	if q.To.IsZero() {
		now := time.Now()
		q.To = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	}
	if q.From.IsZero() {
		q.From = q.To.AddDate(0, 0, -29)
	}
	f.Values.Set("from", web.FormatDate(q.From))
	f.Values.Set("to", web.FormatDate(q.To))
	if q.From.After(q.To) {
		f.Fail("to", "The period ends before it begins.")
	}
	if !f.OK() {
		return domain.Report{}, f, nil
	}
	r, err := h.svc.ReportOf(q)
	return r, f, err
}

func (h *handler) reports(c *web.Ctx) error {
	r, f, err := h.report(c)
	if err != nil {
		return err
	}
	d := struct {
		F               *web.Form
		R               domain.Report
		Items, Partners []web.Option
		Days, Reasons   []web.Point
		Export          string
	}{F: f, R: r}
	if d.Items, err = h.itemOptions(false); err != nil {
		return err
	}
	if d.Partners, err = h.partnerOptions(false); err != nil {
		return err
	}
	for _, x := range r.Days {
		d.Days = append(d.Days, web.Point{Label: x.Name, Value: float64(x.Pallets)})
	}
	for k, n := range r.Reasons {
		d.Reasons = append(d.Reasons, web.Point{Label: k, Value: float64(n)})
	}
	slices.SortFunc(d.Reasons, func(a, b web.Point) int { return strings.Compare(a.Label, b.Label) })
	q := url.Values{}
	for _, k := range []string{"from", "to", "item", "receiver"} {
		q.Set(k, f.Get(k))
	}
	d.Export = "/reports.csv?" + q.Encode()
	return show(c, f, "reports", "Reports", d)
}

func (h *handler) reportsCSV(c *web.Ctx) error {
	r, f, err := h.report(c)
	if err != nil {
		return err
	}
	if err := formFault(f); err != nil {
		return err
	}
	var out [][]string
	add := func(group string, list []domain.Total) {
		for _, x := range list {
			out = append(out, []string{group, x.Name, whole(x.Pallets), whole(x.Shipped), whole(x.Cases), fixed(x.Weight, 1), whole(x.Reprints)})
		}
	}
	add("item", r.Items)
	add("receiver", r.Partners)
	add("day", r.Days)
	return c.CSV("report.csv", []string{"group", "name", "pallets", "shipped", "cases", "gross_kg", "reprints"}, out)
}

// ---- settings

func (h *handler) settingsPage(c *web.Ctx, f *web.Form) error {
	return show(c, f, "settings", "Settings", formData{F: f, A: formatOptions})
}

func (h *handler) settings(c *web.Ctx) error {
	s, err := h.svc.Settings()
	if err != nil {
		return err
	}
	port := ""
	if s.PracticePort != 0 {
		port = whole(s.PracticePort)
	}
	return h.settingsPage(c, web.NewForm(map[string]string{"company": s.Company, "address": s.Address, "format": s.Format, "verify": web.Checked(s.Verify), "max_weight": web.FormatFloat(s.MaxWeight), "tolerance": web.FormatFloat(s.Tolerance), "practice_port": port}))
}

func (h *handler) settingsSave(c *web.Ctx) error {
	f := c.Form()
	v := domain.Settings{Company: f.Text("company", "Sender", 60, true), Address: f.Text("address", "Address", 300, false), Format: f.Choice("format", "Label", formatOptions, true), Verify: f.Bool("verify"),
		MaxWeight: f.Float("max_weight", "Heaviest pallet", 1, 10000, true), Tolerance: f.Float("tolerance", "Weight tolerance", 0.1, 100, true), PracticePort: int(f.Int("practice_port", "Practice printer port", 1024, 65535, false))}
	var err error
	if f.OK() {
		err = h.svc.SaveSettings(c.Actor(), v)
	}
	return saved(c, f, err, "/settings", "Settings saved.", func() error { return h.settingsPage(c, f) })
}
