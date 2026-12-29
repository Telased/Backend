package possales

import (
	"context"
	"fmt"
	"net/http"

	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/models"
)

type Input struct {
	SKUID            int64   `json:"sku_id"`
	Qty              int64   `json:"qty"`
	PromoID          *int64  `json:"promo_id"`
	WeatherCondition *string `json:"weather_condition"`
}

func (f *Input) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.SKUID, rule.Required, rule.Exists("menu_items", "id")),
		rule.Field(&f.Qty, rule.Required, rule.Min(1), rule.Max(50)),
		rule.Field(&f.PromoID, rule.Exists("active_promotions", "id")),
		rule.Field(&f.WeatherCondition, rule.Max(50)),
	)
}

func Store(r *web.Request) *web.Response {
	input, err := r.Validate[Input]()
	if err != nil {
		return web.Fail(err)
	}

	var response *web.Response
	err = db.TransactionWithAttempts(r, 3, func(ctx context.Context) error {
		response = nil

		item, err := model.Query[models.MenuItem]().
			WhereEq("id", input.SKUID).
			LockForUpdate().
			First(ctx)
		if err != nil {
			return err
		}

		unitPrice := item.ActivePrice
		if input.PromoID != nil {
			promo, err := model.Query[models.ActivePromotion]().
				WhereEq("id", *input.PromoID).
				WhereEq("is_active", true).
				First(ctx)
			if err == nil {
				unitPrice = promo.PromoPrice
			}
		}

		if item.IsPerishable {
			batches, err := model.Query[models.InventoryBatch]().
				WhereEq("sku_id", item.ID).
				WhereEq("status", models.StatusActive).
				WhereGt("remaining_qty", 0).
				OrderBy("expires_at").
				OrderBy("id").
				LockForUpdate().
				Get(ctx)
			if err != nil {
				return err
			}

			var totalAvailable int64
			for _, b := range batches {
				totalAvailable += b.RemainingQty
			}
			if totalAvailable < input.Qty {
				response = web.JSON(map[string]any{
					"message": fmt.Sprintf("Stok tidak mencukupi. Tersisa %d unit.", totalAvailable),
				}).WithStatus(http.StatusUnprocessableEntity)
				return nil
			}

			remainingToDeduct := input.Qty
			for i := range batches {
				if remainingToDeduct <= 0 {
					break
				}
				batch := &batches[i]
				deduct := min(batch.RemainingQty, remainingToDeduct)
				newRemaining := batch.RemainingQty - deduct
				status := models.StatusActive
				if newRemaining == 0 {
					status = models.StatusCleared
				}
				if err := model.Update(ctx, batch, db.Values{
					"remaining_qty": newRemaining,
					"status":        status,
				}); err != nil {
					return err
				}
				remainingToDeduct -= deduct
			}
		}

		weather := "CLEAR"
		if input.WeatherCondition != nil && *input.WeatherCondition != "" {
			weather = *input.WeatherCondition
		}

		now, _, err := actions.JakartaNow(ctx)
		if err != nil {
			return err
		}

		tx := models.PosTransaction{
			SKUID:            item.ID,
			QTY:              input.Qty,
			UnitPriceSold:    unitPrice,
			PromoID:          input.PromoID,
			WeatherCondition: &weather,
			SoldAt:           now,
		}
		if err := model.Create(ctx, &tx); err != nil {
			return err
		}

		response = web.JSON(map[string]any{
			"message":     fmt.Sprintf("Simulasi penjualan %dx %s berhasil.", input.Qty, item.Name),
			"transaction": tx,
		}).WithStatus(http.StatusCreated)
		return nil
	})
	if err != nil {
		return web.Fail(err)
	}

	return response
}
