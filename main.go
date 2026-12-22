// Command pallet-label-and-sscc-generator numbers pallets, prints their
// logistic labels and follows them until they leave.
package main

import (
	"context"
	"log"

	"zenvosoft.com/pallet-label-and-sscc-generator/internal/domain"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/handlers"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/auth"
	"zenvosoft.com/pallet-label-and-sscc-generator/internal/platform/web"
	"zenvosoft.com/pallet-label-and-sscc-generator/ui"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	app, err := web.New(web.Config{
		Name:      "Pallet Labels and SSCC",
		Tagline:   "Every pallet has one number, and only one",
		Accent:    "#1f4e79",
		Port:      8109,
		RoleNames: map[string]string{auth.Operator: "Warehouse operator", auth.Supervisor: "Logistics manager"},
		Nav: []web.NavItem{
			{Label: "Dashboard", Path: "/dashboard", Role: auth.Viewer},
			{Label: "Pallets", Path: "/pallets", Role: auth.Viewer},
			{Label: "Shipments", Path: "/shipments", Role: auth.Viewer},
			{Label: "Items", Path: "/items", Role: auth.Viewer},
			{Label: "Receivers", Path: "/receivers", Role: auth.Viewer},
			{Label: "Number ranges", Path: "/ranges", Role: auth.Viewer},
			{Label: "Printers", Path: "/printers", Role: auth.Viewer},
			{Label: "Reports", Path: "/reports", Role: auth.Viewer},
			{Label: "Settings", Path: "/settings", Role: auth.Supervisor},
		},
		Templates: ui.Templates,
		Static:    ui.Static,
	})
	if err != nil {
		return err
	}
	svc := domain.New(app.DB, app.Audit)
	handlers.Register(app, svc)
	app.OnStart(func(context.Context) error { return svc.Start() })
	return app.Run()
}
