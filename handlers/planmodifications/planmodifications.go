package planmodifications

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
	StrategyType     string  `json:"strategy_type"`
	Title            string  `json:"title"`
	ProposedPrice    float64 `json:"proposed_price"`
	PairedSKUID      *int64  `json:"paired_sku_id"`
	PromoMessage     *string `json:"promo_message"`
	SendPromoWebhook *bool   `json:"send_promo_webhook"`
}

func (f *Input) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.StrategyType, rule.Required, rule.In("BUNDLE", "MARKDOWN")),
		rule.Field(&f.Title, rule.Required, rule.Max(150)),
		rule.Field(&f.ProposedPrice, rule.Required, rule.Min(0), rule.Max(actions.MaxPriceRp)),
		rule.Field(&f.PairedSKUID, rule.Exists("menu_items", "id")),
		rule.Field(&f.PromoMessage, rule.Max(500)),
	)
}

func Store(r *web.Request) *web.Response {
	routePlan, err := model.FromRoute[models.AgentActionPlan](r, "plan")
	if err != nil {
		return web.Fail(err)
	}

	input, err := r.Validate[Input]()
	if err != nil {
		return web.Fail(err)
	}

	if input.StrategyType == "BUNDLE" && input.PairedSKUID == nil {
		return web.JSON(map[string]any{
			"message": "paired_sku_id wajib diisi untuk strategi BUNDLE.",
		}).WithStatus(http.StatusUnprocessableEntity)
	}

	payload := map[string]any{
		"strategy_type":  input.StrategyType,
		"title":          input.Title,
		"proposed_price": input.ProposedPrice,
	}
	if input.PairedSKUID != nil {
		payload["paired_sku_id"] = *input.PairedSKUID
	}
	if input.PromoMessage != nil {
		payload["promo_message"] = *input.PromoMessage
	}
	if input.SendPromoWebhook != nil {
		payload["send_promo_webhook"] = *input.SendPromoWebhook
	}

	var response *web.Response
	err = db.Transaction(r, func(ctx context.Context) error {
		plan, err := model.Query[models.AgentActionPlan]().
			With("inventory_batch.menu_item").
			WhereEq("id", routePlan.ID).
			LockForUpdate().
			First(ctx)
		if err != nil {
			return err
		}

		if plan.Status != models.PlanStatusPendingApproval {
			response = web.JSON(map[string]any{
				"message": fmt.Sprintf("Plan tidak bisa dimodifikasi karena status saat ini adalah %s.", plan.Status),
			}).WithStatus(http.StatusConflict)
			return nil
		}

		guardrailErrs, err := actions.ValidateGuardrails(ctx, plan.InventoryBatch, payload)
		if err != nil {
			return err
		}
		if len(guardrailErrs) > 0 {
			response = web.JSON(map[string]any{
				"message": "Perubahan gagal melewati guardrail backend.",
				"errors":  guardrailErrs,
			}).WithStatus(http.StatusUnprocessableEntity)
			return nil
		}

		now, _, err := actions.JakartaNow(ctx)
		if err != nil {
			return err
		}

		selectedJSON := db.NewJSON(payload)
		if err := model.Update(ctx, &plan, db.Values{
			"status":           models.PlanStatusModified,
			"selected_payload": payload,
			"decided_at":       now,
		}); err != nil {
			return err
		}
		plan.SelectedPayload = &selectedJSON

		beforeState := db.NewJSON(map[string]any{"status": models.PlanStatusPendingApproval})
		afterState := db.NewJSON(map[string]any{
			"status":           models.PlanStatusModified,
			"selected_payload": payload,
		})

		if err := model.Create(ctx, &models.ExecutionAuditLog{
			PlanID:      &plan.ID,
			ActorType:   models.ActorHuman,
			ActionName:  "modify_and_approve_plan",
			ToolInput:   &selectedJSON,
			BeforeState: &beforeState,
			AfterState:  &afterState,
		}); err != nil {
			return err
		}

		if err := actions.ExecuteApprovedPlan(ctx, &plan); err != nil {
			return err
		}

		fresh, err := model.Query[models.AgentActionPlan]().
			With("active_promotion", "inventory_batch.menu_item").
			WhereEq("id", plan.ID).
			First(ctx)
		if err != nil {
			return err
		}

		response = web.JSON(map[string]any{
			"message": "Plan dimodifikasi, disetujui, dan dieksekusi ke POS.",
			"data":    fresh,
		})
		return nil
	})
	if err != nil {
		return web.Fail(err)
	}

	return response
}
