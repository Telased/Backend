package salesvelocities

import (
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
)

type Query struct {
	SKUID         int64 `json:"sku_id"`
	LookbackHours int   `json:"lookback_hours"`
}

func (q *Query) Rules() validation.Rules {
	return validation.For(q,
		rule.Field(&q.SKUID, rule.Required, rule.Exists("menu_items", "id")),
		rule.Field(&q.LookbackHours, rule.Min(1), rule.Max(12)),
	)
}

func Index(r *web.Request) *web.Response {
	query := Query{LookbackHours: 3}
	if err := r.QueryInto(&query); err != nil {
		return web.Fail(err)
	}

	velocity, err := actions.SalesVelocity(r, query.SKUID, query.LookbackHours)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(velocity)
}
