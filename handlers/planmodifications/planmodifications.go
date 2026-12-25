package planmodifications

import (
	"errors"
	"net/http"

	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/models"
	"app/services"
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

	option := actions.PlanOption{
		StrategyType:  input.StrategyType,
		Title:         input.Title,
		ProposedPrice: input.ProposedPrice,
		PairedSKUID:   input.PairedSKUID,
	}
	if input.PromoMessage != nil {
		option.PromoMessage = *input.PromoMessage
	}

	plan, err := actions.ModifyPlan(r, routePlan.ID, routePlan.BatchID, option, input.SendPromoWebhook, services.From(r).Weather.Current(r))
	if conflict, ok := errors.AsType[*actions.PlanConflictError](err); ok {
		return web.JSON(map[string]any{"message": conflict.Message}).WithStatus(http.StatusConflict)
	}
	if guardrail, ok := errors.AsType[*actions.GuardrailError](err); ok {
		return web.JSON(map[string]any{
			"message": "Perubahan gagal melewati guardrail backend.",
			"errors":  guardrail.Messages,
		}).WithStatus(http.StatusUnprocessableEntity)
	}
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{
		"message": "Plan dimodifikasi, disetujui, dan dieksekusi ke POS.",
		"data":    plan,
	})
}
