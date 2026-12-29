package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/models"
)

const (
	minPlanOptions        = 2
	maxPlanOptions        = 5
	maxTitleLength        = 150
	maxPromoMessageLength = 500
)

var ErrPlanNotAnalyzing = errors.New("plan sudah tidak berstatus analyzing")

type StageInput struct {
	PlanID    int64
	BatchID   int64
	Reasoning string
	Options   []PlanOption
	RevertAt  *time.Time
	Demand    Demand
}

type GuardrailError struct {
	Messages []string
}

func (e *GuardrailError) Error() string {
	return strings.Join(e.Messages, " ")
}

// StagePlan submits options for approval, on a new plan when PlanID is 0 and on that analyzing plan otherwise.
// It returns a *GuardrailError listing every problem when the options can't be staged, and ErrBatchBusy when a new
// plan would compete with the batch's open plan or promo.
func StagePlan(ctx context.Context, in StageInput) (*models.AgentActionPlan, error) {
	if len(in.Options) > maxPlanOptions {
		return nil, &GuardrailError{Messages: []string{fmt.Sprintf("Maksimal %d opsi boleh diajukan.", maxPlanOptions)}}
	}

	return db.TransactionValue(ctx, func(ctx context.Context) (*models.AgentActionPlan, error) {
		batch, err := model.Query[models.InventoryBatch]().
			With("menu_item").
			WhereEq("id", in.BatchID).
			LockForUpdate().
			First(ctx)
		if err != nil {
			return nil, fmt.Errorf("lock batch %d: %w", in.BatchID, err)
		}

		plan, err := planToStage(ctx, in, &batch)
		if err != nil {
			return nil, err
		}

		now, _, err := JakartaNow(ctx)
		if err != nil {
			return nil, err
		}

		options := normalizeOptions(in.Options)
		problems, err := stagingProblems(ctx, now, &batch, in, options)
		if err != nil {
			return nil, err
		}
		if len(problems) > 0 {
			return nil, &GuardrailError{Messages: problems}
		}

		for i := range options {
			projection, err := SimulatePricing(ctx, &batch, options[i], in.Demand)
			if err != nil {
				return nil, fmt.Errorf("project option %d: %w", i+1, err)
			}
			options[i].Projection = &projection
		}

		revertAt := nextClosingTime(now)
		if in.RevertAt != nil && in.RevertAt.Before(revertAt) {
			revertAt = *in.RevertAt
		}

		return plan, submitPlan(ctx, plan, in, options, revertAt)
	})
}

// HoldFullPrice closes an analyzing plan without a promo, so the product keeps its regular price.
func HoldFullPrice(ctx context.Context, planID, batchID int64, reasoning string, d Demand) (*models.AgentActionPlan, error) {
	weatherSnapshot, err := toJSONValue[map[string]any](d.Weather)
	if err != nil {
		return nil, err
	}
	velocitySnapshot, err := toJSONValue[map[string]any](d.Velocity)
	if err != nil {
		return nil, err
	}

	return db.TransactionValue(ctx, func(ctx context.Context) (*models.AgentActionPlan, error) {
		plan, err := lockAnalyzingPlan(ctx, planID, batchID)
		if err != nil {
			return nil, err
		}

		beforeState := db.NewJSON(map[string]any{"status": plan.Status})
		plan.Status = models.PlanStatusNoAction
		plan.WeatherSnapshot = db.NewJSON(weatherSnapshot)
		plan.VelocitySnapshot = db.NewJSON(velocitySnapshot)
		plan.ReasoningSummary = &reasoning
		if err := model.Save(ctx, plan); err != nil {
			return nil, fmt.Errorf("save held plan: %w", err)
		}

		toolInput := db.NewJSON(map[string]any{
			"batch_id":          batchID,
			"weather_snapshot":  weatherSnapshot,
			"velocity_snapshot": velocitySnapshot,
			"reasoning_summary": reasoning,
		})
		toolOutput := db.NewJSON(map[string]any{"plan_id": plan.ID, "status": plan.Status})
		afterState := db.NewJSON(map[string]any{"status": plan.Status})
		if err := model.Create(ctx, &models.ExecutionAuditLog{
			PlanID:      &plan.ID,
			ActorType:   models.ActorAgent,
			ActionName:  "hold_full_price",
			ToolInput:   &toolInput,
			ToolOutput:  &toolOutput,
			BeforeState: &beforeState,
			AfterState:  &afterState,
		}); err != nil {
			return nil, fmt.Errorf("log hold_full_price: %w", err)
		}
		return plan, nil
	})
}

// FailPlan closes an analyzing plan that got no decision. It returns ErrPlanNotAnalyzing when the plan has one.
func FailPlan(ctx context.Context, planID int64, reason string) error {
	return db.Transaction(ctx, func(ctx context.Context) error {
		plan, err := lockPlan(ctx, planID)
		if err != nil {
			return err
		}
		if plan.Status != models.PlanStatusAnalyzing {
			return ErrPlanNotAnalyzing
		}
		return failLockedPlan(ctx, plan, models.ActorAgent, "agent_run_failed", reason)
	})
}

func failLockedPlan(ctx context.Context, plan *models.AgentActionPlan, actor models.ActorType, action, reason string) error {
	beforeState := db.NewJSON(map[string]any{"status": plan.Status})
	if err := model.Update(ctx, plan, db.Values{"status": models.PlanStatusFailed}); err != nil {
		return fmt.Errorf("save failed plan: %w", err)
	}

	toolOutput := db.NewJSON(map[string]any{"error": reason})
	afterState := db.NewJSON(map[string]any{"status": models.PlanStatusFailed})
	if err := model.Create(ctx, &models.ExecutionAuditLog{
		PlanID:      &plan.ID,
		ActorType:   actor,
		ActionName:  action,
		ToolOutput:  &toolOutput,
		BeforeState: &beforeState,
		AfterState:  &afterState,
	}); err != nil {
		return fmt.Errorf("log %s: %w", action, err)
	}
	return nil
}

func planToStage(ctx context.Context, in StageInput, batch *models.InventoryBatch) (*models.AgentActionPlan, error) {
	if in.PlanID == 0 {
		if err := closeStalePlansOf(ctx, batch.ID); err != nil {
			return nil, err
		}
		busy, err := batchBusy(ctx, batch)
		if err != nil {
			return nil, err
		}
		if busy {
			return nil, ErrBatchBusy
		}
		return &models.AgentActionPlan{BatchID: in.BatchID}, nil
	}
	return lockAnalyzingPlan(ctx, in.PlanID, in.BatchID)
}

func lockAnalyzingPlan(ctx context.Context, planID, batchID int64) (*models.AgentActionPlan, error) {
	plan, err := lockPlan(ctx, planID)
	if err != nil {
		return nil, err
	}
	if plan.BatchID != batchID {
		return nil, fmt.Errorf("plan %d belongs to batch %d, not %d", plan.ID, plan.BatchID, batchID)
	}
	if plan.Status != models.PlanStatusAnalyzing {
		return nil, ErrPlanNotAnalyzing
	}
	return plan, nil
}

func lockPlan(ctx context.Context, planID int64) (*models.AgentActionPlan, error) {
	plan, err := model.Query[models.AgentActionPlan]().
		WhereEq("id", planID).
		LockForUpdate().
		First(ctx)
	if err != nil {
		return nil, fmt.Errorf("lock plan %d: %w", planID, err)
	}
	return &plan, nil
}

func normalizeOptions(options []PlanOption) []PlanOption {
	normalized := make([]PlanOption, len(options))
	for i, option := range options {
		option.StrategyType = strings.ToUpper(strings.TrimSpace(option.StrategyType))
		option.Title = strings.TrimSpace(option.Title)
		option.ProposedPrice = round2(option.ProposedPrice)
		option.Projection = nil
		if option.StrategyType == strategyMarkdown {
			option.PairedSKUID = nil
		}
		normalized[i] = option
	}
	return normalized
}

func (o PlanOption) sameOffer(other PlanOption) bool {
	samePair := o.PairedSKUID == other.PairedSKUID ||
		o.PairedSKUID != nil && other.PairedSKUID != nil && *o.PairedSKUID == *other.PairedSKUID
	return o.StrategyType == other.StrategyType && o.ProposedPrice == other.ProposedPrice && samePair
}

func stagingProblems(ctx context.Context, now time.Time, batch *models.InventoryBatch, in StageInput, options []PlanOption) ([]string, error) {
	problems := BatchProblems(now, batch)
	if in.PlanID != 0 {
		problems = SellingProblems(now, batch)
	}
	if batch.RemainingQty > 0 && in.Demand.ShouldHold(batch.RemainingQty) {
		problems = append(problems, "Produk masih laku dan stok diproyeksikan habis dengan harga normal: wajib Hold Full Price.")
	}
	if in.RevertAt != nil && !in.RevertAt.After(now) {
		problems = append(problems, "revert_at harus setelah waktu sekarang.")
	}
	if len(options) < minPlanOptions {
		problems = append(problems, fmt.Sprintf("Minimal %d opsi harus diajukan.", minPlanOptions))
	}

	for i, option := range options {
		messages, err := ValidateGuardrails(ctx, batch, guardrailPayload(option))
		if err != nil {
			return nil, err
		}
		if option.Title == "" {
			messages = append(messages, "title wajib diisi.")
		}
		if utf8.RuneCountInString(option.Title) > maxTitleLength {
			messages = append(messages, fmt.Sprintf("title maksimal %d karakter.", maxTitleLength))
		}
		if utf8.RuneCountInString(option.PromoMessage) > maxPromoMessageLength {
			messages = append(messages, fmt.Sprintf("promo_message maksimal %d karakter.", maxPromoMessageLength))
		}
		if first := slices.IndexFunc(options[:i], option.sameOffer); first >= 0 {
			messages = append(messages, fmt.Sprintf("identik dengan opsi #%d (strategi, harga, dan pasangan sama).", first+1))
		}
		for _, message := range messages {
			problems = append(problems, fmt.Sprintf("Opsi #%d: %s", i+1, message))
		}
	}
	return problems, nil
}

func submitPlan(ctx context.Context, plan *models.AgentActionPlan, in StageInput, options []PlanOption, revertAt time.Time) error {
	weatherSnapshot, err := toJSONValue[map[string]any](in.Demand.Weather)
	if err != nil {
		return err
	}
	velocitySnapshot, err := toJSONValue[map[string]any](in.Demand.Velocity)
	if err != nil {
		return err
	}
	proposedOptions, err := toJSONValue[[]map[string]any](options)
	if err != nil {
		return err
	}

	var beforeState *db.JSON[map[string]any]
	if plan.ID != 0 {
		before := db.NewJSON(map[string]any{"status": plan.Status})
		beforeState = &before
	}

	plan.Status = models.PlanStatusPendingApproval
	plan.WeatherSnapshot = db.NewJSON(weatherSnapshot)
	plan.VelocitySnapshot = db.NewJSON(velocitySnapshot)
	plan.ReasoningSummary = &in.Reasoning
	plan.ProposedOptions = db.NewJSON(proposedOptions)
	plan.RevertAt = &revertAt

	save := model.Save[models.AgentActionPlan]
	if plan.ID == 0 {
		save = model.Create[models.AgentActionPlan]
	}
	if err := save(ctx, plan); err != nil {
		return fmt.Errorf("save staged plan: %w", err)
	}

	toolInput := db.NewJSON(map[string]any{
		"batch_id":          in.BatchID,
		"weather_snapshot":  weatherSnapshot,
		"velocity_snapshot": velocitySnapshot,
		"reasoning_summary": in.Reasoning,
		"proposed_options":  proposedOptions,
		"revert_at":         revertAt.Format(time.RFC3339),
	})
	toolOutput := db.NewJSON(map[string]any{
		"plan_id": plan.ID,
		"status":  plan.Status,
	})
	afterState := db.NewJSON(map[string]any{"status": plan.Status})
	if err := model.Create(ctx, &models.ExecutionAuditLog{
		PlanID:      &plan.ID,
		ActorType:   models.ActorAgent,
		ActionName:  "stage_action_plan",
		ToolInput:   &toolInput,
		ToolOutput:  &toolOutput,
		BeforeState: beforeState,
		AfterState:  &afterState,
	}); err != nil {
		return fmt.Errorf("log stage_action_plan: %w", err)
	}
	return nil
}

func toJSONValue[T any](v any) (T, error) {
	var value T
	encoded, err := json.Marshal(v)
	if err != nil {
		return value, fmt.Errorf("encode %T: %w", v, err)
	}
	if err := json.Unmarshal(encoded, &value); err != nil {
		return value, fmt.Errorf("decode %T: %w", v, err)
	}
	return value, nil
}
