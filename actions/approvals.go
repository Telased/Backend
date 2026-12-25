package actions

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"

	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/models"
	"app/weather"
)

var ErrOptionNotFound = errors.New("Opsi yang dipilih tidak ditemukan.")

// PlanConflictError explains why a plan can't be decided anymore.
type PlanConflictError struct {
	Message string
}

func (e *PlanConflictError) Error() string {
	return e.Message
}

// ApprovePlan executes a staged option of a pending plan of batchID. It changes nothing when it returns an error, which is a
// *PlanConflictError, ErrOptionNotFound, or a *GuardrailError when the plan can't be executed as it is.
func ApprovePlan(ctx context.Context, planID, batchID int64, optionIndex int, sendWebhook bool) (*models.AgentActionPlan, error) {
	const verb = "di-approve"

	return db.TransactionValueWithAttempts(ctx, planLockAttempts, func(ctx context.Context) (*models.AgentActionPlan, error) {
		plan, err := lockPendingPlan(ctx, planID, batchID, verb)
		if err != nil {
			return nil, err
		}

		options := plan.ProposedOptions.V
		if optionIndex < 0 || optionIndex >= len(options) {
			return nil, ErrOptionNotFound
		}
		payload := optionPayload(options[optionIndex])
		if err := checkOffer(ctx, plan.InventoryBatch, payload, verb); err != nil {
			return nil, err
		}
		payload["send_promo_webhook"] = sendWebhook

		return executeDecision(ctx, plan, models.PlanStatusApproved, payload, models.ExecutionAuditLog{
			ActionName: "approve_plan",
			ToolInput:  jsonOf(map[string]any{"selected_option_index": optionIndex}),
			AfterState: jsonOf(map[string]any{"status": models.PlanStatusApproved}),
		})
	})
}

// ModifyPlan executes the manager's own offer instead of a staged one, and fails like ApprovePlan. The manager may
// discount a product that the agent would have to hold.
func ModifyPlan(ctx context.Context, planID, batchID int64, offer PlanOption, sendWebhook *bool, w weather.Context) (*models.AgentActionPlan, error) {
	const verb = "dimodifikasi"

	return db.TransactionValueWithAttempts(ctx, planLockAttempts, func(ctx context.Context) (*models.AgentActionPlan, error) {
		plan, err := lockPendingPlan(ctx, planID, batchID, verb)
		if err != nil {
			return nil, err
		}

		option := normalizeOptions([]PlanOption{offer})[0]
		if err := checkOffer(ctx, plan.InventoryBatch, guardrailPayload(option), verb); err != nil {
			return nil, err
		}

		demand, err := ForecastDemand(ctx, plan.InventoryBatch, w)
		if err != nil {
			return nil, err
		}
		projection, err := SimulatePricing(ctx, plan.InventoryBatch, option, demand)
		if err != nil {
			return nil, fmt.Errorf("project the modified option: %w", err)
		}
		option.Projection = &projection

		payload, err := toJSONValue[map[string]any](option)
		if err != nil {
			return nil, err
		}
		if sendWebhook != nil {
			payload["send_promo_webhook"] = *sendWebhook
		}

		return executeDecision(ctx, plan, models.PlanStatusModified, payload, models.ExecutionAuditLog{
			ActionName: "modify_and_approve_plan",
			ToolInput:  jsonOf(payload),
			AfterState: jsonOf(map[string]any{"status": models.PlanStatusModified, "selected_payload": payload}),
		})
	})
}

// lockPendingPlan locks the batch, the plan, and the menu item, and returns the plan with both loaded. The locks come
// before any plain read, so the checks that follow see what other transactions committed in the meantime. A sale
// locks the menu item first, so the caller must retry deadlocks.
func lockPendingPlan(ctx context.Context, planID, batchID int64, verb string) (*models.AgentActionPlan, error) {
	batches, err := lockBatches(ctx, []int64{batchID})
	if err != nil {
		return nil, err
	}
	if len(batches) == 0 {
		return nil, fmt.Errorf("batch %d not found", batchID)
	}
	batch := &batches[0]

	plan, err := lockPlan(ctx, planID)
	if err != nil {
		return nil, err
	}
	if plan.Status != models.PlanStatusPendingApproval {
		return nil, &PlanConflictError{Message: fmt.Sprintf("Plan tidak bisa %s karena status saat ini adalah %s.", verb, plan.Status)}
	}

	item, err := model.Query[models.MenuItem]().WhereEq("id", batch.SKUID).LockForUpdate().First(ctx)
	if err != nil {
		return nil, fmt.Errorf("lock menu_item %d: %w", batch.SKUID, err)
	}

	now, _, err := JakartaNow(ctx)
	if err != nil {
		return nil, err
	}
	problems := SellingProblems(now, batch)
	if promoEnded(now, plan) {
		problems = append(problems, "Waktu promonya sudah berakhir.")
	}
	if len(problems) > 0 {
		return nil, undecidable(verb, strings.Join(problems, " "))
	}

	batch.MenuItem = &item
	plan.InventoryBatch = batch
	return plan, nil
}

func checkOffer(ctx context.Context, batch *models.InventoryBatch, payload map[string]any, verb string) error {
	if payload["strategy_type"] == strategyMarkdown {
		taken, err := markedDown(ctx, batch.SKUID)
		if err != nil {
			return err
		}
		if taken {
			return undecidable(verb, "Harga produk ini sudah diturunkan oleh promo markdown lain.")
		}
	}

	problems, err := ValidateGuardrails(ctx, batch, payload)
	if err != nil {
		return err
	}
	if len(problems) > 0 {
		return &GuardrailError{Messages: problems}
	}
	return nil
}

func undecidable(verb, reason string) error {
	return &PlanConflictError{Message: fmt.Sprintf("Plan tidak bisa %s: %s", verb, reason)}
}

// optionPayload copies a staged option. Older plans may lack the strategy, which meant MARKDOWN, or have the pair of
// a bundle in bundle_sku_id.
func optionPayload(option map[string]any) map[string]any {
	payload := maps.Clone(option)
	if payload == nil {
		payload = map[string]any{}
	}

	strategy := strings.ToUpper(strings.TrimSpace(toString(payload["strategy_type"])))
	if strategy == "" {
		strategy = strategyMarkdown
	}
	payload["strategy_type"] = strategy

	if pair, ok := payload["bundle_sku_id"]; ok && payload["paired_sku_id"] == nil {
		payload["paired_sku_id"] = pair
		delete(payload, "bundle_sku_id")
	}
	return payload
}

func executeDecision(ctx context.Context, plan *models.AgentActionPlan, status models.StatusAction, payload map[string]any, log models.ExecutionAuditLog) (*models.AgentActionPlan, error) {
	now, _, err := JakartaNow(ctx)
	if err != nil {
		return nil, err
	}

	log.PlanID = &plan.ID
	log.ActorType = models.ActorHuman
	log.BeforeState = jsonOf(map[string]any{"status": plan.Status})

	if err := model.Update(ctx, plan, db.Values{
		"status":           status,
		"selected_payload": payload,
		"decided_at":       now,
	}); err != nil {
		return nil, fmt.Errorf("save the decision on plan %d: %w", plan.ID, err)
	}
	if err := model.Create(ctx, &log); err != nil {
		return nil, fmt.Errorf("log %s: %w", log.ActionName, err)
	}

	plan.SelectedPayload = jsonOf(payload)
	if err := ExecuteApprovedPlan(ctx, plan); err != nil {
		return nil, err
	}

	executed, err := model.Query[models.AgentActionPlan]().
		With("active_promotion", "inventory_batch.menu_item").
		WhereEq("id", plan.ID).
		First(ctx)
	if err != nil {
		return nil, fmt.Errorf("find executed plan %d: %w", plan.ID, err)
	}
	return &executed, nil
}

func jsonOf(value map[string]any) *db.JSON[map[string]any] {
	encoded := db.NewJSON(value)
	return &encoded
}
