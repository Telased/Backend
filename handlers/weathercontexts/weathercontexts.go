package weathercontexts

import (
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/services"
)

type Query struct {
	Lat *float64 `json:"lat"`
	Lng *float64 `json:"lng"`
}

func (q *Query) Rules(r *web.Request) (validation.Rules, error) {
	// r.Query drops invalid optional parameters, which would silently answer for the store instead...
	params := r.URL.Query()
	located := params.Get("lat") != "" || params.Get("lng") != ""

	return validation.For(q,
		rule.Field(&q.Lat, rule.When(located, rule.Required), rule.Between(-90, 90)),
		rule.Field(&q.Lng, rule.When(located, rule.Required), rule.Between(-180, 180)),
	), nil
}

func Index(r *web.Request) *web.Response {
	query, err := r.Query[Query]()
	if err != nil {
		return web.Fail(err)
	}

	client := services.From(r).Weather
	if query.Lat == nil || query.Lng == nil {
		return web.JSON(client.Current(r))
	}

	return web.JSON(client.At(r, *query.Lat, *query.Lng))
}
