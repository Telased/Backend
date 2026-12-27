package actions

import (
	"context"
	"fmt"
	"math"
	"slices"
	"time"

	"go.laravel.com/model"

	"app/models"
)

type ExpiringBatch struct {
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

type Pairing struct {
	SKUID          int64   `json:"sku_id"`
	SKUCode        string  `json:"sku_code"`
	Name           string  `json:"name"`
	BasePrice      float64 `json:"base_price"`
	UnitCOGS       float64 `json:"unit_cogs"`
	GrossMarginPct float64 `json:"gross_margin_pct"`
}

func ExpiringBatches(ctx context.Context, hoursAhead int) ([]ExpiringBatch, error) {
	now, loc, err := JakartaNow(ctx)
	if err != nil {
		return nil, err
	}
	cutoff := now.Add(time.Duration(hoursAhead) * time.Hour)

	batches, err := model.Query[models.InventoryBatch]().
		With("menu_item").
		WhereEq("status", models.StatusActive).
		WhereGt("remaining_qty", 0).
		WhereBetween("expires_at", now, cutoff).
		OrderBy("expires_at").
		Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("query expiring batches: %w", err)
	}

	items := make([]ExpiringBatch, 0, len(batches))
	for _, batch := range batches {
		unitCOGS := batch.UnitCogs.Float64()

		item := ExpiringBatch{
			BatchID:      batch.ID,
			SKUID:        batch.SKUID,
			RemainingQty: batch.RemainingQty,
			UnitCOGS:     unitCOGS,
			COGSAtRiskRp: float64(batch.RemainingQty) * unitCOGS,
			ExpiresAt:    batch.ExpiresAt.In(loc).Format(time.RFC3339),
			HoursLeft:    round2(batch.ExpiresAt.Sub(now).Minutes() / 60),
		}
		if batch.MenuItem != nil {
			item.SKUCode = batch.MenuItem.SKUCode
			item.Name = batch.MenuItem.Name
			item.BasePrice = batch.MenuItem.BasePrice.Float64()
			item.PackagingCost = batch.MenuItem.PackagingCost.Float64()
		}

		items = append(items, item)
	}

	return items, nil
}

func HighMarginPairings(ctx context.Context, category string, minMarginPct float64) ([]Pairing, error) {
	menuItems, err := model.Query[models.MenuItem]().
		WhereEq("category", category).
		Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("query menu items in %q: %w", category, err)
	}

	items := make([]Pairing, 0, len(menuItems))
	for _, item := range menuItems {
		base := item.BasePrice.Float64()
		cogs := item.UnitCOGS.Float64()

		var marginPct float64
		if base > 0 {
			marginPct = math.Round(((base-cogs)/base)*10000) / 100
		}

		if marginPct < minMarginPct {
			continue
		}

		items = append(items, Pairing{
			SKUID:          item.ID,
			SKUCode:        item.SKUCode,
			Name:           item.Name,
			BasePrice:      base,
			UnitCOGS:       cogs,
			GrossMarginPct: marginPct,
		})
	}

	slices.SortFunc(items, func(a, b Pairing) int {
		if a.GrossMarginPct > b.GrossMarginPct {
			return -1
		}
		if a.GrossMarginPct < b.GrossMarginPct {
			return 1
		}
		return 0
	})

	return items, nil
}
