package plans

import (
	"strings"

	"go.laravel.com/model"
	"go.laravel.com/web"

	"app/models"
)

type Query struct {
	Status string `json:"status"`
}

func Index(r *web.Request) *web.Response {
	var query Query
	if err := r.QueryInto(&query); err != nil {
		return web.Fail(err)
	}

	q := model.Query[models.AgentActionPlan]().
		With("inventory_batch.menu_item", "active_promotion").
		OrderByDesc("created_at")

	if status := strings.ToLower(strings.TrimSpace(query.Status)); status != "" {
		q = q.WhereEq("status", status)
	}

	plans, err := q.Get(r)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"data": plans})
}

func Show(r *web.Request) *web.Response {
	routePlan, err := model.FromRoute[models.AgentActionPlan](r, "plan")
	if err != nil {
		return web.Fail(err)
	}

	plan, err := model.Query[models.AgentActionPlan]().
		With("inventory_batch.menu_item", "active_promotion", "audit_logs").
		WhereEq("id", routePlan.ID).
		First(r)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"data": plan})
}
