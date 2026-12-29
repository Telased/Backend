package planapprovals

import (
	"errors"
	"net/http"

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

	optionIndex := 0
	if input.SelectedOptionIndex != nil {
		optionIndex = *input.SelectedOptionIndex
	}
	sendWebhook := true
	if input.SendPromoWebhook != nil {
		sendWebhook = *input.SendPromoWebhook
	}

	plan, err := actions.ApprovePlan(r, routePlan.ID, routePlan.BatchID, optionIndex, sendWebhook)
	if conflict, ok := errors.AsType[*actions.PlanConflictError](err); ok {
		return web.JSON(map[string]any{"message": conflict.Message}).WithStatus(http.StatusConflict)
	}
	if errors.Is(err, actions.ErrOptionNotFound) {
		return web.JSON(map[string]any{"message": err.Error()}).WithStatus(http.StatusUnprocessableEntity)
	}
	if guardrail, ok := errors.AsType[*actions.GuardrailError](err); ok {
		return web.JSON(map[string]any{
			"message": "Plan gagal melewati guardrail backend.",
			"errors":  guardrail.Messages,
		}).WithStatus(http.StatusUnprocessableEntity)
	}
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{
		"message": "Plan disetujui dan langsung dieksekusi ke POS.",
		"data":    plan,
	})
}
