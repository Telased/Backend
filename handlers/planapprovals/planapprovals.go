package planapprovals

import (
	"context"
	"fmt"
	"maps"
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
	SelectedOptionIndex *int  `json:"selected_option_index"`
	SendPromoWebhook    *bool `json:"send_promo_webhook"`
}

func (f *Input) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.SelectedOptionIndex, rule.Min(0)),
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
				"message": fmt.Sprintf("Plan tidak bisa di-approve karena status saat ini adalah %s.", plan.Status),
			}).WithStatus(http.StatusConflict)
			return nil
		}

		idx := 0
		if input.SelectedOptionIndex != nil {
			idx = *input.SelectedOptionIndex
		}

		options := plan.ProposedOptions.V
		if idx < 0 || idx >= len(options) {
			response = web.JSON(map[string]any{
				"message": "Opsi yang dipilih tidak ditemukan.",
			}).WithStatus(http.StatusUnprocessableEntity)
			return nil
		}

		selectedPayload := maps.Clone(options[idx])
		sendWebhook := true
		if input.SendPromoWebhook != nil {
			sendWebhook = *input.SendPromoWebhook
		}
		selectedPayload["send_promo_webhook"] = sendWebhook

		now, _, err := actions.JakartaNow(ctx)
		if err != nil {
			return err
		}

		selectedJSON := db.NewJSON(selectedPayload)
		if err := model.Update(ctx, &plan, db.Values{
			"status":           models.PlanStatusApproved,
			"selected_payload": selectedPayload,
			"decided_at":       now,
		}); err != nil {
			return err
		}
		plan.SelectedPayload = &selectedJSON

		toolInput := db.NewJSON(map[string]any{"selected_option_index": idx})
		beforeState := db.NewJSON(map[string]any{"status": models.PlanStatusPendingApproval})
		afterState := db.NewJSON(map[string]any{"status": models.PlanStatusApproved})

		if err := model.Create(ctx, &models.ExecutionAuditLog{
			PlanID:      &plan.ID,
			ActorType:   models.ActorHuman,
			ActionName:  "approve_plan",
			ToolInput:   &toolInput,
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
			"message": "Plan disetujui dan langsung dieksekusi ke POS.",
			"data":    fresh,
		})
		return nil
	})
	if err != nil {
		return web.Fail(err)
	}

	return response
}
