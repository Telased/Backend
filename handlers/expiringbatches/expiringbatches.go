package expiringbatches

import (
	"math"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/model"
	"go.laravel.com/web"

	"app/models"
)

type Query struct {
	HoursAhead int `json:"hours_ahead"`
}

type BatchItem struct {
	BatchID       int64   `json:"batch_id"`
	SKUID         int64   `json:"sku_id"`
	SKUCode       string  `json:"sku_code"`
	Name          string  `json:"name"`
	RemainingQty  int64   `json:"remaining_qty"`
	UnitCOGS      float64 `json:"unit_cogs"`
	BasePrice     float64 `json:"base_price"`
	PackagingCost float64 `json:"packaging_cost"`
	COGSAtRiskRp  float64 `json:"cogs_at_risk_rp"`
	ExpiresAt     string  `json:"expires_at"`
	HoursLeft     float64 `json:"hours_left"`
}

type Response struct {
	CheckedAt  string      `json:"checked_at"`
	HoursAhead int         `json:"hours_ahead"`
	Count      int         `json:"count"`
	Data       []BatchItem `json:"data"`
}

func Index(r *web.Request) *web.Response {
	query := Query{HoursAhead: 8}
	if err := r.QueryInto(&query); err != nil {
		return web.Fail(err)
	}

	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		return web.Fail(err)
	}

	now := date.Now(r).In(loc)
	cutoff := now.Add(time.Duration(query.HoursAhead) * time.Hour)

	batches, err := model.Query[models.InventoryBatch]().
		With("menu_item").
		WhereEq("status", models.StatusActive).
		WhereGt("remaining_qty", 0).
		WhereBetween("expires_at", now, cutoff).
		OrderBy("expires_at").
		Get(r)
	if err != nil {
		return web.Fail(err)
	}

	items := make([]BatchItem, 0, len(batches))
	for _, batch := range batches {
		unitCOGS := batch.UnitCogs.Float64()
		minutesLeft := batch.ExpiresAt.Sub(now).Minutes()

		item := BatchItem{
			BatchID:      batch.ID,
			SKUID:        batch.SKUID,
			RemainingQty: batch.RemainingQty,
			UnitCOGS:     unitCOGS,
			COGSAtRiskRp: float64(batch.RemainingQty) * unitCOGS,
			ExpiresAt:    batch.ExpiresAt.In(loc).Format(time.RFC3339),
			HoursLeft:    math.Round((minutesLeft/60)*100) / 100,
		}
		if batch.MenuItem != nil {
			item.SKUCode = batch.MenuItem.SKUCode
			item.Name = batch.MenuItem.Name
			item.BasePrice = batch.MenuItem.BasePrice.Float64()
			item.PackagingCost = batch.MenuItem.PackagingCost.Float64()
		}

		items = append(items, item)
	}

	return web.JSON(Response{
		CheckedAt:  now.Format(time.RFC3339),
		HoursAhead: query.HoursAhead,
		Count:      len(items),
		Data:       items,
	})
}
