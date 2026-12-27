package stagedplans

import (
	"errors"
	"net/http"
	"time"

	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/models"
	"app/services"
)

type Input struct {
	BatchID          int64                `json:"batch_id"`
	ReasoningSummary string               `json:"reasoning_summary"`
	ProposedOptions  []actions.PlanOption `json:"proposed_options"`
	RevertAt         *time.Time           `json:"revert_at"`
}

func (f *Input) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.BatchID, rule.Required, rule.Exists("inventory_batches", "id")),
		rule.Field(&f.ReasoningSummary, rule.Required),
		rule.Field(&f.ProposedOptions, rule.Required),
	)
}

func Store(r *web.Request) *web.Response {
	input, err := r.Validate[Input]()
	if err != nil {
		return web.Fail(err)
	}

	batch, err := model.Find[models.InventoryBatch](r, input.BatchID)
	if err != nil {
		return web.Fail(err)
	}

	demand, err := actions.ForecastDemand(r, &batch, services.From(r).Weather.Current(r))
	if err != nil {
		return web.Fail(err)
	}

	plan, err := actions.StagePlan(r, actions.StageInput{
		BatchID:   batch.ID,
		Reasoning: input.ReasoningSummary,
		Options:   input.ProposedOptions,
		RevertAt:  input.RevertAt,
		Demand:    demand,
	})
	if guardrail, ok := errors.AsType[*actions.GuardrailError](err); ok {
		return web.JSON(map[string]any{
			"message": "Plan gagal melewati guardrail backend.",
			"errors":  guardrail.Messages,
		}).WithStatus(http.StatusUnprocessableEntity)
	}
	if errors.Is(err, actions.ErrBatchBusy) {
		return web.JSON(map[string]any{"message": err.Error()}).WithStatus(http.StatusConflict)
	}
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{
		"message": "Plan berhasil di-stage dan menunggu persetujuan manager.",
		"data":    plan,
	}).WithStatus(http.StatusCreated)
}
