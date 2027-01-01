package demoscenarios

import (
	"context"
	"fmt"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/models"
	"app/weather"
)

type Input struct {
	Preset string `json:"preset"`
}

func (f *Input) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Preset, rule.Required, rule.In("rainy_tuesday", "sunny_saturday")),
	)
}

func Store(r *web.Request) *web.Response {
	input, err := r.Validate[Input]()
	if err != nil {
		return web.Fail(err)
	}

	now, loc, err := actions.JakartaNow(r)
	if err != nil {
		return web.Fail(err)
	}

	// Too early or too late, the presets lack the sales history or the hours they need...
	opens := time.Date(now.Year(), now.Month(), now.Day(), 10, 0, 0, 0, loc)
	moved := now.Before(opens) || now.After(opens.Add(8*time.Hour))
	if moved {
		now = opens.Add(5 * time.Hour)
	}

	err = db.TransactionWithAttempts(r, 3, func(ctx context.Context) error {
		if err := actions.CloseOpenPlans(ctx, "demo_reset", "Plan ditutup karena skenario demo direset."); err != nil {
			return err
		}
		if _, err := actions.RollbackPromotions(ctx, true); err != nil {
			return err
		}

		// Prices may also have changed without a promo...
		if _, err := db.Exec(ctx, "update menu_items set active_price = base_price, updated_at = ?", now); err != nil {
			return err
		}

		demoBatches := []struct {
			skuCode      string
			initialQty   int64
			remainingQty int64
			bakedHour    int
			bakedMin     int
			expiresIn    time.Duration
			sunnyQty     int64
			rainyQty     int64
		}{
			{"PST-ALM", 24, 14, 7, 0, 6 * time.Hour, 18, 1},
			{"PST-PAC", 20, 8, 7, 30, 5 * time.Hour, 10, 1},
			{"PST-CIN", 18, 5, 8, 0, 7 * time.Hour, 8, 0},
		}

		items, err := model.Query[models.MenuItem]().
			WhereIn("sku_code", []string{"PST-ALM", "PST-PAC", "PST-CIN"}).
			Get(ctx)
		if err != nil {
			return err
		}
		itemByCode := make(map[string]models.MenuItem, len(items))
		for _, item := range items {
			itemByCode[item.SKUCode] = item
		}
		if _, ok := itemByCode["PST-ALM"]; !ok {
			_, err := model.Query[models.MenuItem]().WhereEq("sku_code", "PST-ALM").First(ctx)
			return err
		}

		startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
		condition := "CLEAR"
		if input.Preset == "rainy_tuesday" {
			condition = "HEAVY_RAIN"
		}

		for _, spec := range demoBatches {
			item, ok := itemByCode[spec.skuCode]
			if !ok {
				continue
			}

			if _, err := model.Query[models.InventoryBatch]().
				WhereEq("sku_id", item.ID).
				WhereEq("status", models.StatusActive).
				Update(ctx, db.Values{"status": models.StatusExpired}); err != nil {
				return err
			}

			bakedAt := time.Date(now.Year(), now.Month(), now.Day(), spec.bakedHour, spec.bakedMin, 0, 0, loc)
			batch := models.InventoryBatch{
				SKUID:        item.ID,
				InitialQty:   spec.initialQty,
				RemainingQty: spec.remainingQty,
				UnitCogs:     item.UnitCOGS,
				BakedAt:      bakedAt,
				ExpiresAt:    now.Add(spec.expiresIn),
				Status:       models.StatusActive,
			}
			if err := model.Create(ctx, &batch); err != nil {
				return err
			}

			if _, err := model.Query[models.PosTransaction]().
				WhereEq("sku_id", item.ID).
				WhereGe("sold_at", startOfDay).
				Delete(ctx); err != nil {
				return err
			}

			qty := spec.sunnyQty
			if input.Preset == "rainy_tuesday" {
				qty = spec.rainyQty
			}
			if qty <= 0 {
				continue
			}

			tx := models.PosTransaction{
				SKUID:            item.ID,
				QTY:              qty,
				UnitPriceSold:    item.BasePrice,
				WeatherCondition: &condition,
				SoldAt:           now.Add(-time.Hour),
			}
			if err := model.Create(ctx, &tx); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		return web.Fail(err)
	}

	if moved {
		if err := actions.SetStoreClock(r, now); err != nil {
			return web.Fail(err)
		}
	}

	mode := weather.ModeSunny
	if input.Preset == "rainy_tuesday" {
		mode = weather.ModeHeavyRain
	}
	if err := weather.SetMode(r, mode); err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{
		"message":    fmt.Sprintf("Skenario demo berhasil direset ke %s.", input.Preset),
		"preset":     input.Preset,
		"store_time": now.Format(time.RFC3339),
	})
}
