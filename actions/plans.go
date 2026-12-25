package actions

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/numeric"

	"app/models"
)

var ErrUnauthorizedExecution = errors.New("eksekusi diblokir: plan belum disetujui")

func JakartaNow(ctx context.Context) (time.Time, *time.Location, error) {
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		return time.Time{}, nil, fmt.Errorf("load Asia/Jakarta location: %w", err)
	}
	return date.Now(ctx).In(loc), loc, nil
}

func ValidateGuardrails(ctx context.Context, batch *models.InventoryBatch, payload map[string]any) ([]string, error) {
	if batch == nil || batch.MenuItem == nil {
		return nil, errors.New("batch menu_item must be loaded")
	}

	primary := batch.MenuItem
	// Prices are stored with two decimals, so the limits apply to the rounded price...
	proposedPrice := round2(toFloat64(payload["proposed_price"]))
	strategy := strings.ToUpper(toString(payload["strategy_type"]))

	baseTotal := primary.BasePrice.Float64()
	minFloor := primary.PackagingCost.Float64()

	var errs []string
	switch strategy {
	case strategyMarkdown:
	case strategyBundle:
		pairedID, ok := toInt64(payload["paired_sku_id"])
		if !ok {
			errs = append(errs, "paired_sku_id wajib diisi untuk strategi BUNDLE.")
			break
		}
		if pairedID == primary.ID {
			errs = append(errs, "paired_sku_id tidak boleh sama dengan produk batch ini.")
			break
		}
		paired, err := model.Find[models.MenuItem](ctx, pairedID)
		if db.IsNotFound(err) {
			errs = append(errs, "paired_sku_id tidak ditemukan.")
			break
		}
		if err != nil {
			return nil, fmt.Errorf("find paired menu_item %d: %w", pairedID, err)
		}
		baseTotal += paired.BasePrice.Float64()
		minFloor += paired.PackagingCost.Float64()
	default:
		errs = append(errs, "strategy_type harus BUNDLE atau MARKDOWN.")
	}

	// NaN fails every comparison, so only a price known to be positive passes...
	if !(proposedPrice > 0) {
		return append(errs, "proposed_price wajib diisi dan harus lebih dari 0."), nil
	}
	// The price limits depend on a valid strategy and pair...
	if len(errs) > 0 {
		return errs, nil
	}

	discountPct := 100.0
	if baseTotal > 0 {
		discountPct = ((baseTotal - proposedPrice) / baseTotal) * 100
	}

	if discountPct > maxDiscountPct {
		errs = append(errs, "Diskon melebihi batas maksimal 50%.")
	}
	if proposedPrice <= minFloor {
		errs = append(errs, fmt.Sprintf("Harga akhir harus di atas packaging_cost (Rp %.2f).", minFloor))
	}
	if proposedPrice >= baseTotal {
		errs = append(errs, fmt.Sprintf("Harga harus di bawah harga dasar (Rp %.2f).", baseTotal))
	}

	return errs, nil
}

func ExecuteApprovedPlan(ctx context.Context, plan *models.AgentActionPlan) error {
	if plan.Status != models.PlanStatusApproved && plan.Status != models.PlanStatusModified {
		output := db.NewJSON(map[string]any{
			"status":      plan.Status,
			"http_status": 403,
		})
		_ = model.Create(ctx, &models.ExecutionAuditLog{
			PlanID:     &plan.ID,
			ActorType:  models.ActorSystemScheduler,
			ActionName: "unauthorized_execution_blocked",
			ToolOutput: &output,
		})
		return ErrUnauthorizedExecution
	}

	if plan.InventoryBatch == nil || plan.InventoryBatch.MenuItem == nil {
		return errors.New("plan inventory_batch.menu_item must be loaded")
	}

	now, loc, err := JakartaNow(ctx)
	if err != nil {
		return err
	}

	var payload map[string]any
	if plan.SelectedPayload != nil {
		payload = plan.SelectedPayload.V
	}

	primary := plan.InventoryBatch.MenuItem
	strategy := strings.ToUpper(toString(payload["strategy_type"]))
	if strategy == "" {
		strategy = "MARKDOWN"
	}

	promoType := models.PromoTypeMarkdown
	if strategy == "BUNDLE" {
		promoType = models.PromoTypeBundle
	}

	promoPriceFloat := primary.ActivePrice.Float64()
	if v, ok := payload["proposed_price"]; ok && v != nil {
		promoPriceFloat = toFloat64(v)
	}

	var pairedSKUID *int64
	originalPriceFloat := primary.BasePrice.Float64()
	if promoType == models.PromoTypeBundle {
		if id, ok := toInt64(payload["paired_sku_id"]); ok && id > 0 {
			pairedSKUID = &id
			paired, err := model.Find[models.MenuItem](ctx, id)
			if err != nil {
				return fmt.Errorf("find paired menu_item %d: %w", id, err)
			}
			originalPriceFloat += paired.BasePrice.Float64()
		}
	}

	title := strings.TrimSpace(toString(payload["title"]))
	if title == "" {
		title = fmt.Sprintf("%s %s", strategy, primary.Name)
	}

	revertAt := time.Date(now.Year(), now.Month(), now.Day(), 21, 0, 0, 0, loc)
	if plan.RevertAt != nil {
		revertAt = *plan.RevertAt
	}

	beforeState := map[string]any{
		"menu_item_id": primary.ID,
		"active_price": primary.ActivePrice.Float64(),
	}

	originalPrice, err := decimalFromFloat(originalPriceFloat)
	if err != nil {
		return err
	}
	promoPrice, err := decimalFromFloat(promoPriceFloat)
	if err != nil {
		return err
	}

	promo := models.ActivePromotion{
		PlanID:        plan.ID,
		PromoType:     promoType,
		Title:         title,
		PrimarySKUID:  primary.ID,
		PairedSKUID:   pairedSKUID,
		OriginalPrice: originalPrice,
		PromoPrice:    promoPrice,
		IsActive:      true,
		StartsAt:      now,
		RevertAt:      revertAt,
	}
	if err := model.Create(ctx, &promo); err != nil {
		return fmt.Errorf("create active_promotion: %w", err)
	}

	afterActivePrice := primary.ActivePrice.Float64()
	if promoType == models.PromoTypeMarkdown {
		if err := model.Update(ctx, primary, db.Values{"active_price": promoPrice}); err != nil {
			return fmt.Errorf("update menu_item active_price: %w", err)
		}
		afterActivePrice = promoPriceFloat
	}

	toolInput := db.NewJSON(payload)
	toolOutput := db.NewJSON(map[string]any{
		"promo_id": promo.ID,
		"strategy": strategy,
	})
	beforeJSON := db.NewJSON(beforeState)
	afterJSON := db.NewJSON(map[string]any{
		"promo_id":     promo.ID,
		"active_price": afterActivePrice,
		"promo_price":  promoPriceFloat,
	})

	if err := model.Create(ctx, &models.ExecutionAuditLog{
		PlanID:      &plan.ID,
		ActorType:   models.ActorSystemScheduler,
		ActionName:  "apply_pos_price_or_bundle",
		ToolInput:   &toolInput,
		ToolOutput:  &toolOutput,
		BeforeState: &beforeJSON,
		AfterState:  &afterJSON,
	}); err != nil {
		return fmt.Errorf("log apply_pos_price_or_bundle: %w", err)
	}

	sendWebhook := true
	if v, ok := payload["send_promo_webhook"].(bool); ok {
		sendWebhook = v
	}
	if sendWebhook {
		messageBody := strings.TrimSpace(toString(payload["promo_message"]))
		if messageBody == "" {
			messageBody = fmt.Sprintf("Promo sore! Dapatkan %s hanya Rp %.0f", promo.Title, promoPriceFloat)
		}
		webhookOutput := db.NewJSON(map[string]any{
			"channel":         "WHATSAPP_LOYALTY",
			"target_segment":  "repeat_buyers_within_2km",
			"estimated_reach": 120,
			"message_body":    messageBody,
			"http_status":     200,
			"dispatched_at":   now.Format(time.RFC3339),
		})
		if err := model.Create(ctx, &models.ExecutionAuditLog{
			PlanID:     &plan.ID,
			ActorType:  models.ActorSystemScheduler,
			ActionName: "dispatch_promo_webhook",
			ToolOutput: &webhookOutput,
		}); err != nil {
			return fmt.Errorf("log dispatch_promo_webhook: %w", err)
		}
	}

	if err := model.Update(ctx, plan, db.Values{"status": models.PlanStatusExecuted}); err != nil {
		return fmt.Errorf("update plan status to executed: %w", err)
	}

	return nil
}

func decimalFromFloat(v float64) (numeric.Decimal, error) {
	return numeric.Parse(fmt.Sprintf("%.2f", math.Round(v*100)/100))
}

func toString(v any) string {
	s, _ := v.(string)
	return s
}

func toFloat64(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	default:
		return 0
	}
}

func toInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case float64:
		return int64(n), true
	default:
		return 0, false
	}
}
