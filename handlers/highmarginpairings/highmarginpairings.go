package highmarginpairings

import (
	"math"
	"slices"
	"strings"

	"go.laravel.com/model"
	"go.laravel.com/web"

	"app/models"
)

type Query struct {
	Category     string  `json:"category"`
	MinMarginPct float64 `json:"min_margin_pct"`
}

type PairingItem struct {
	SKUID          int64   `json:"sku_id"`
	SKUCode        string  `json:"sku_code"`
	Name           string  `json:"name"`
	BasePrice      float64 `json:"base_price"`
	UnitCOGS       float64 `json:"unit_cogs"`
	GrossMarginPct float64 `json:"gross_margin_pct"`
}

type Response struct {
	Category     string        `json:"category"`
	MinMarginPct float64       `json:"min_margin_pct"`
	Data         []PairingItem `json:"data"`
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

	menuItems, err := model.Query[models.MenuItem]().
		WhereEq("category", category).
		Get(r)
	if err != nil {
		return web.Fail(err)
	}

	items := make([]PairingItem, 0, len(menuItems))
	for _, item := range menuItems {
		base := item.BasePrice.Float64()
		cogs := item.UnitCOGS.Float64()

		var marginPct float64
		if base > 0 {
			marginPct = math.Round(((base-cogs)/base)*10000) / 100
		}

		if marginPct < query.MinMarginPct {
			continue
		}

		items = append(items, PairingItem{
			SKUID:          item.ID,
			SKUCode:        item.SKUCode,
			Name:           item.Name,
			BasePrice:      base,
			UnitCOGS:       cogs,
			GrossMarginPct: marginPct,
		})
	}

	slices.SortFunc(items, func(a, b PairingItem) int {
		if a.GrossMarginPct > b.GrossMarginPct {
			return -1
		}
		if a.GrossMarginPct < b.GrossMarginPct {
			return 1
		}
		return 0
	})

	return web.JSON(Response{
		Category:     category,
		MinMarginPct: query.MinMarginPct,
		Data:         items,
	})
}
