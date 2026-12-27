package highmarginpairings

import (
	"strings"

	"go.laravel.com/web"

	"app/actions"
	"app/models"
)

type Query struct {
	Category     string  `json:"category"`
	MinMarginPct float64 `json:"min_margin_pct"`
}

type Response struct {
	Category     string            `json:"category"`
	MinMarginPct float64           `json:"min_margin_pct"`
	Data         []actions.Pairing `json:"data"`
}

func Index(r *web.Request) *web.Response {
	query := Query{
		Category:     string(models.CategoryBeverages),
		MinMarginPct: 60,
	}
	if err := r.QueryInto(&query); err != nil {
		return web.Fail(err)
	}

	category := strings.ToLower(strings.TrimSpace(query.Category))

	pairings, err := actions.HighMarginPairings(r, category, query.MinMarginPct)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(Response{
		Category:     category,
		MinMarginPct: query.MinMarginPct,
		Data:         pairings,
	})
}
