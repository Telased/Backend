package posmenus

import (
	"go.laravel.com/model"
	"go.laravel.com/web"

	"app/models"
)

type MenuEntry struct {
	ID             int64               `json:"id"`
	SKUCode        string              `json:"sku_code"`
	Name           string              `json:"name"`
	Category       models.MenuCategory `json:"category"`
	BasePrice      float64             `json:"base_price"`
	ActivePrice    float64             `json:"active_price"`
	IsDiscounted   bool                `json:"is_discounted"`
	UnitCOGS       float64             `json:"unit_cogs"`
	GrossMarginPct float64             `json:"gross_margin_pct"`
	RemainingStock *int64              `json:"remaining_stock"`
}

func Index(r *web.Request) *web.Response {
	items, err := model.Query[models.MenuItem]().
		OrderBy("category").
		OrderBy("name").
		Get(r)
	if err != nil {
		return web.Fail(err)
	}

	activeBatches, err := model.Query[models.InventoryBatch]().
		WhereEq("status", models.StatusActive).
		WhereGt("remaining_qty", 0).
		OrderBy("expires_at").
		Get(r)
	if err != nil {
		return web.Fail(err)
	}

	stockBySKU := make(map[int64]int64)
	for _, b := range activeBatches {
		stockBySKU[b.SKUID] += b.RemainingQty
	}

	menu := make([]MenuEntry, 0, len(items))
	for _, item := range items {
		base := item.BasePrice.Float64()
		active := item.ActivePrice.Float64()

		var remainingStock *int64
		if item.IsPerishable {
			stock := stockBySKU[item.ID]
			remainingStock = &stock
		}

		menu = append(menu, MenuEntry{
			ID:             item.ID,
			SKUCode:        item.SKUCode,
			Name:           item.Name,
			Category:       item.Category,
			BasePrice:      base,
			ActivePrice:    active,
			IsDiscounted:   active < base,
			UnitCOGS:       item.UnitCOGS.Float64(),
			GrossMarginPct: item.GrossMarginPct(),
			RemainingStock: remainingStock,
		})
	}

	activePromos, err := model.Query[models.ActivePromotion]().
		With("primary_sku", "paired_sku").
		WhereEq("is_active", true).
		OrderBy("revert_at").
		Get(r)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{
		"menu":              menu,
		"active_promotions": activePromos,
	})
}
