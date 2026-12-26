package stagedplans

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/models"
)

type Input struct {
	BatchID          int64            `json:"batch_id"`
	WeatherSnapshot  map[string]any   `json:"weather_snapshot"`
	VelocitySnapshot map[string]any   `json:"velocity_snapshot"`
	ReasoningSummary string           `json:"reasoning_summary"`
	ProposedOptions  []map[string]any `json:"proposed_options"`
	RevertAt         *time.Time       `json:"revert_at"`
}

func (f *Input) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.BatchID, rule.Required, rule.Exists("inventory_batches", "id")),
		rule.Field(&f.WeatherSnapshot, rule.Required),
		rule.Field(&f.VelocitySnapshot, rule.Required),
		rule.Field(&f.ReasoningSummary, rule.Required),
		rule.Field(&f.ProposedOptions, rule.Required, rule.Min(1)),
	)
}

func Store(r *web.Request) *web.Response {
	input, err := r.Validate[Input]()
	if err != nil {
		return web.Fail(err)
	}

	batch, err := model.Query[models.InventoryBatch]().
		With("menu_item").
		WhereEq("id", input.BatchID).
		First(r)
	if err != nil {
		return web.Fail(err)
	}

	now, loc, err := actions.JakartaNow(r)
	if err != nil {
		return web.Fail(err)
	}

	closingTime := time.Date(now.Year(), now.Month(), now.Day(), 21, 0, 0, 0, loc)
	if !closingTime.After(now) {
		closingTime = closingTime.AddDate(0, 0, 1)
	}
	revertAt := closingTime
	if input.RevertAt != nil {
		parsed := input.RevertAt.In(loc)
		if !parsed.After(closingTime) {
			revertAt = parsed
		}
	}

	for index, option := range input.ProposedOptions {
		_, hasPrice := option["proposed_price"]
		_, hasStrategy := option["strategy_type"]
		if !hasPrice || !hasStrategy {
			continue
		}

		guardrailErrs, err := actions.ValidateGuardrails(r, &batch, option)
		if err != nil {
			return web.Fail(err)
		}
		if len(guardrailErrs) > 0 {
			return web.JSON(map[string]any{
				"message": fmt.Sprintf("Opsi #%d gagal melewati guardrail backend.", index),
				"errors":  guardrailErrs,
			}).WithStatus(http.StatusUnprocessableEntity)
		}
	}

	var plan models.AgentActionPlan
	err = db.Transaction(r, func(ctx context.Context) error {
		reasoning := input.ReasoningSummary
		plan = models.AgentActionPlan{
			BatchID:          input.BatchID,
			Status:           models.PlanStatusPendingApproval,
			WeatherSnapshot:  db.NewJSON(input.WeatherSnapshot),
			VelocitySnapshot: db.NewJSON(input.VelocitySnapshot),
			ReasoningSummary: &reasoning,
			ProposedOptions:  db.NewJSON(input.ProposedOptions),
			RevertAt:         &revertAt,
		}
		if err := model.Create(ctx, &plan); err != nil {
			return err
		}

		toolInput := db.NewJSON(map[string]any{
			"batch_id":          input.BatchID,
			"weather_snapshot":  input.WeatherSnapshot,
			"velocity_snapshot": input.VelocitySnapshot,
			"reasoning_summary": input.ReasoningSummary,
			"proposed_options":  input.ProposedOptions,
			"revert_at":         revertAt.Format(time.RFC3339),
		})
		toolOutput := db.NewJSON(map[string]any{
			"plan_id": plan.ID,
			"status":  models.PlanStatusPendingApproval,
		})

		return model.Create(ctx, &models.ExecutionAuditLog{
			PlanID:     &plan.ID,
			ActorType:  models.ActorAgent,
			ActionName: "stage_action_plan",
			ToolInput:  &toolInput,
			ToolOutput: &toolOutput,
		})
	})
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{
		"message": "Plan berhasil di-stage dan menunggu persetujuan manager.",
		"data":    plan,
	}).WithStatus(http.StatusCreated)
}
