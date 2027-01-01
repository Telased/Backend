package posorders

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/numeric"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/models"
)

type CheckoutItem struct {
	SKUID   int64  `json:"sku_id"`
	Qty     int64  `json:"qty"`
	PromoID *int64 `json:"promo_id"`
}

type Input struct {
	Items []CheckoutItem `json:"items"`
}

func (f *Input) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Items, rule.Required, rule.Min(1)),
	)
}

type insufficientStockError struct {
	skuName   string
	available int64
}

func (e *insufficientStockError) Error() string {
	return fmt.Sprintf("Stok %s tidak mencukupi. Tersisa %d unit.", e.skuName, e.available)
}

func Index(r *web.Request) *web.Response {
	orders, err := model.Query[models.PosOrder]().
		With("items.menu_item").
		OrderByDesc("sold_at").
		Limit(50).
		Get(r)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"data": orders})
}

func Show(r *web.Request) *web.Response {
	routeOrder, err := model.FromRoute[models.PosOrder](r, "order")
	if err != nil {
		return web.Fail(err)
	}

	order, err := model.Query[models.PosOrder]().
		With("items.menu_item", "items.active_promotion").
		WhereEq("id", routeOrder.ID).
		First(r)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"data": order})
}

func Store(r *web.Request) *web.Response {
	input, err := r.Validate[Input]()
	if err != nil {
		return web.Fail(err)
	}

	for i, line := range input.Items {
		if line.SKUID <= 0 {
			return web.JSON(map[string]any{
				"message": fmt.Sprintf("items[%d].sku_id wajib diisi.", i),
			}).WithStatus(http.StatusUnprocessableEntity)
		}
		if line.Qty < 1 || line.Qty > 50 {
			return web.JSON(map[string]any{
				"message": fmt.Sprintf("items[%d].qty harus di antara 1 dan 50.", i),
			}).WithStatus(http.StatusUnprocessableEntity)
		}
	}

	var order models.PosOrder
	var txItems []models.PosTransaction

	err = db.Transaction(r, func(ctx context.Context) error {
		now, _, err := actions.JakartaNow(ctx)
		if err != nil {
			return err
		}

		order = models.PosOrder{
			ReceiptNo:   generateReceiptNo(now),
			TotalAmount: numeric.FromInt(0),
			SoldAt:      now,
		}
		if err := model.Create(ctx, &order); err != nil {
			return err
		}

		var totalFloat float64
		txItems = make([]models.PosTransaction, 0, len(input.Items))

		for _, line := range input.Items {
			item, err := model.Query[models.MenuItem]().
				WhereEq("id", line.SKUID).
				LockForUpdate().
				First(ctx)
			if err != nil {
				return err
			}

			unitPrice := item.ActivePrice
			if line.PromoID != nil {
				promo, err := model.Query[models.ActivePromotion]().
					WhereEq("id", *line.PromoID).
					WhereEq("is_active", true).
					First(ctx)
				if err == nil {
					unitPrice = promo.PromoPrice
				}
			}

			if item.IsPerishable {
				if err := deductFIFO(ctx, &item, line.Qty); err != nil {
					return err
				}
			}

			tx := models.PosTransaction{
				OrderID:       &order.ID,
				SKUID:         item.ID,
				QTY:           line.Qty,
				UnitPriceSold: unitPrice,
				PromoID:       line.PromoID,
				SoldAt:        now,
			}
			if err := model.Create(ctx, &tx); err != nil {
				return err
			}

			totalFloat += float64(line.Qty) * unitPrice.Float64()
			txItems = append(txItems, tx)
		}

		totalAmount, err := numeric.Parse(fmt.Sprintf("%.2f", math.Round(totalFloat*100)/100))
		if err != nil {
			return err
		}
		if err := model.Update(ctx, &order, db.Values{"total_amount": totalAmount}); err != nil {
			return err
		}

		order.Items = txItems
		return nil
	})
	if err != nil {
		var stockErr *insufficientStockError
		if errors.As(err, &stockErr) {
			return web.JSON(map[string]any{
				"message": stockErr.Error(),
			}).WithStatus(http.StatusUnprocessableEntity)
		}
		return web.Fail(err)
	}

	return web.JSON(map[string]any{
		"message": fmt.Sprintf("Nota %s (%d item) berhasil dibuat.", order.ReceiptNo, len(txItems)),
		"order":   order,
	}).WithStatus(http.StatusCreated)
}

func deductFIFO(ctx context.Context, item *models.MenuItem, qty int64) error {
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
	if totalAvailable < qty {
		return &insufficientStockError{skuName: item.Name, available: totalAvailable}
	}

	remainingToDeduct := qty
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

	return nil
}

func generateReceiptNo(now time.Time) string {
	var b [2]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("RCP-%s-%s", now.Format("20060102-150405"), hex.EncodeToString(b[:]))
}
