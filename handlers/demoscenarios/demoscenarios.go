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

		croissant, err := model.Query[models.MenuItem]().
			WhereEq("sku_code", "PST-ALM").
			First(ctx)
		if err != nil {
			return err
		}

		if _, err := model.Query[models.InventoryBatch]().
			WhereEq("sku_id", croissant.ID).
			WhereEq("status", models.StatusActive).
			Update(ctx, db.Values{"status": models.StatusExpired}); err != nil {
			return err
		}

		bakedAt := time.Date(now.Year(), now.Month(), now.Day(), 7, 0, 0, 0, loc)
		batch := models.InventoryBatch{
			SKUID:        croissant.ID,
			InitialQty:   24,
			RemainingQty: 14,
			UnitCogs:     croissant.UnitCOGS,
			BakedAt:      bakedAt,
			ExpiresAt:    now.Add(6 * time.Hour),
			Status:       models.StatusActive,
		}
		if err := model.Create(ctx, &batch); err != nil {
			return err
		}

		startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
		if _, err := model.Query[models.PosTransaction]().
			WhereEq("sku_id", croissant.ID).
			WhereGe("sold_at", startOfDay).
			Delete(ctx); err != nil {
			return err
		}

		// Enough to sell the batch out until about 18:45, when too few hours are left...
		qty := int64(18)
		condition := "CLEAR"
		if input.Preset == "rainy_tuesday" {
			qty = 1
			condition = "HEAVY_RAIN"
		}

		tx := models.PosTransaction{
			SKUID:            croissant.ID,
			QTY:              qty,
			UnitPriceSold:    croissant.BasePrice,
			WeatherCondition: &condition,
			SoldAt:           now.Add(-time.Hour),
		}
		return model.Create(ctx, &tx)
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
