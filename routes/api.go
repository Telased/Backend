package routes

import (
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"app/handlers/agentruns"
	"app/handlers/approvalcards"
	"app/handlers/auditlogs"
	"app/handlers/democlocks"
	"app/handlers/demoscenarios"
	"app/handlers/demoweathers"
	"app/handlers/expiringbatches"
	"app/handlers/highmarginpairings"
	"app/handlers/planapprovals"
	"app/handlers/planmodifications"
	"app/handlers/planrejections"
	"app/handlers/plans"
	"app/handlers/posmenus"
	"app/handlers/posorders"
	"app/handlers/possales"
	"app/handlers/pricingsimulations"
	"app/handlers/promorollbacks"
	"app/handlers/salesvelocities"
	"app/handlers/stagedplans"
	"app/handlers/weathercontexts"
)

func API(route *routing.Router, cfg *config.Config) {
	route.Get("/version", version)

	route.Prefix("/tools").Group(func(route *routing.Router) {
		route.Get("/expiring-batches", expiringbatches.Index)
		route.Get("/sales-velocity", salesvelocities.Index)
		route.Get("/high-margin-pairings", highmarginpairings.Index)
		route.Get("/weather-context", weathercontexts.Index)
		route.Post("/simulate-pricing", pricingsimulations.Store)
	})

	route.Post("/agent/runs", agentruns.Store)

	route.Get("/approval-cards", approvalcards.Index)

	route.Prefix("/plans").Group(func(route *routing.Router) {
		route.Get("/", plans.Index)
		route.Post("/stage", stagedplans.Store)
		route.Get("/{plan}", plans.Show)
		route.Post("/{plan}/approve", planapprovals.Store)
		route.Post("/{plan}/modify", planmodifications.Store)
		route.Post("/{plan}/reject", planrejections.Store)
	})

	route.Prefix("/pos").Group(func(route *routing.Router) {
		route.Get("/menu", posmenus.Index)
		route.Post("/simulate-sale", possales.Store)
		route.Post("/checkout", posorders.Store)
		route.Get("/orders", posorders.Index)
		route.Get("/orders/{order}", posorders.Show)
	})

	route.Prefix("/demo").Group(func(route *routing.Router) {
		route.Post("/trigger-rollback", promorollbacks.Store)
		route.Post("/reset-scenario", demoscenarios.Store)
		route.Put("/weather-mode", demoweathers.Update)
		route.Put("/clock", democlocks.Update)
	})

	route.Get("/audit-logs", auditlogs.Index)
}

func version(*web.Request) *web.Response {
	return web.JSON(map[string]string{"laravel": laravel.Version})
}
