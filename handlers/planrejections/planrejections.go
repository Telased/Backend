package planrejections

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
	RejectionReason *string `json:"rejection_reason"`
}

func (f *Input) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.RejectionReason, rule.Max(500)),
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
			WhereEq("id", routePlan.ID).
			LockForUpdate().
			First(ctx)
		if err != nil {
			return err
		}

		if plan.Status != models.PlanStatusPendingApproval {
			response = web.JSON(map[string]any{
				"message": fmt.Sprintf("Plan tidak bisa ditolak karena status saat ini adalah %s.", plan.Status),
			}).WithStatus(http.StatusConflict)
			return nil
		}

		now, _, err := actions.JakartaNow(ctx)
		if err != nil {
			return err
		}

		if err := model.Update(ctx, &plan, db.Values{
			"status":           models.PlanStatusRejected,
			"rejection_reason": input.RejectionReason,
			"decided_at":       now,
		}); err != nil {
			return err
		}

		toolInput := db.NewJSON(map[string]any{
			"rejection_reason": input.RejectionReason,
		})
		beforeState := db.NewJSON(map[string]any{"status": models.PlanStatusPendingApproval})
		afterState := db.NewJSON(map[string]any{"status": models.PlanStatusRejected})

		if err := model.Create(ctx, &models.ExecutionAuditLog{
			PlanID:      &plan.ID,
			ActorType:   models.ActorHuman,
			ActionName:  "reject_plan",
			ToolInput:   &toolInput,
			BeforeState: &beforeState,
			AfterState:  &afterState,
		}); err != nil {
			return err
		}

		response = web.JSON(map[string]any{
			"message": "Plan ditolak. Harga POS tidak berubah.",
			"data":    plan,
		})
		return nil
	})
	if err != nil {
		return web.Fail(err)
	}

	return response
}
