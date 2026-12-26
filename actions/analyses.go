package actions

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/models"
	"app/services"
)

const (
	// It includes the time a job waits in the queue...
	staleAnalysisAfter = 10 * time.Minute
	planLockAttempts   = 3
)

var (
	ErrStoreClosed = errors.New("Toko sudah tutup.")
	ErrBatchBusy   = errors.New("Batch sudah punya plan aktif, atau produknya sedang dipromosikan.")
)

var openPlanStatuses = []models.StatusAction{models.PlanStatusAnalyzing, models.PlanStatusPendingApproval}

// OpenAnalyses creates an analyzing plan for every batch that expires soon and isn't busy, soonest first,
// after closing stale plans. It returns ErrStoreClosed after closing time.
func OpenAnalyses(ctx context.Context) ([]int64, error) {
	now, _, err := JakartaNow(ctx)
	if err != nil {
		return nil, err
	}
	if storeClosed(now) {
		return nil, ErrStoreClosed
	}
	if err := CloseStalePlans(ctx); err != nil {
		return nil, err
	}

	expiring, err := ExpiringBatches(ctx, services.From(ctx).Store.ClearanceWindowHours)
	if err != nil {
		return nil, err
	}
	if len(expiring) == 0 {
		return []int64{}, nil
	}
	batchIDs := make([]int64, len(expiring))
	for i, batch := range expiring {
		batchIDs[i] = batch.BatchID
	}

	return db.TransactionValueWithAttempts(ctx, planLockAttempts, func(ctx context.Context) ([]int64, error) {
		batches, err := lockBatches(ctx, batchIDs)
		if err != nil {
			return nil, err
		}

		planIDs := make([]int64, 0, len(expiring))
		for _, candidate := range expiring {
			index := slices.IndexFunc(batches, func(batch models.InventoryBatch) bool { return batch.ID == candidate.BatchID })
			if index < 0 || len(SellingProblems(now, &batches[index])) > 0 {
				continue
			}
			busy, err := batchBusy(ctx, &batches[index])
			if err != nil {
				return nil, err
			}
			if busy {
				continue
			}

			plan := models.AgentActionPlan{BatchID: candidate.BatchID, Status: models.PlanStatusAnalyzing}
			if err := model.Create(ctx, &plan); err != nil {
				return nil, fmt.Errorf("create plan for batch %d: %w", candidate.BatchID, err)
			}
			planIDs = append(planIDs, plan.ID)
		}
		return planIDs, nil
	})
}

// CloseStalePlans fails the analyses that never finished and the plans that nobody decided before their promo's end.
func CloseStalePlans(ctx context.Context) error {
	now, _, err := JakartaNow(ctx)
	if err != nil {
		return err
	}
	stale, err := stalePlans(date.Now(ctx), now).Get(ctx)
	if err != nil {
		return fmt.Errorf("query stale plans: %w", err)
	}
	if len(stale) == 0 {
		return nil
	}
	batchIDs := make([]int64, len(stale))
	for i, plan := range stale {
		batchIDs[i] = plan.BatchID
	}

	return db.TransactionWithAttempts(ctx, planLockAttempts, func(ctx context.Context) error {
		if _, err := lockBatches(ctx, batchIDs); err != nil {
			return err
		}
		return closePlans(ctx, now, stale)
	})
}

// closeStalePlansOf does the same for one batch, which must be locked.
func closeStalePlansOf(ctx context.Context, batchID int64) error {
	now, _, err := JakartaNow(ctx)
	if err != nil {
		return err
	}
	stale, err := stalePlans(date.Now(ctx), now).WhereEq("batch_id", batchID).Get(ctx)
	if err != nil {
		return fmt.Errorf("query stale plans of batch %d: %w", batchID, err)
	}
	return closePlans(ctx, now, stale)
}

func stalePlans(now, storeNow time.Time) *model.Builder[models.AgentActionPlan] {
	type plans = model.Builder[models.AgentActionPlan]
	return model.Query[models.AgentActionPlan]().
		WhereGroup(func(q *plans) *plans {
			return q.
				WhereGroup(func(q *plans) *plans {
					return q.WhereEq("status", models.PlanStatusAnalyzing).WhereLt("created_at", now.Add(-staleAnalysisAfter))
				}).
				OrWhereGroup(func(q *plans) *plans {
					return q.WhereEq("status", models.PlanStatusPendingApproval).WhereLe("revert_at", storeNow)
				})
		}).
		OrderBy("id")
}

// closePlans skips plans that were decided since they were read.
func closePlans(ctx context.Context, now time.Time, stale []models.AgentActionPlan) error {
	for _, candidate := range stale {
		plan, err := lockPlan(ctx, candidate.ID)
		if err != nil {
			return err
		}
		switch {
		case plan.Status == models.PlanStatusAnalyzing:
			reason := fmt.Sprintf("Analisis AI tidak selesai dalam %d menit.", int(staleAnalysisAfter.Minutes()))
			err = failLockedPlan(ctx, plan, models.ActorAgent, "agent_run_failed", reason)
		case plan.Status == models.PlanStatusPendingApproval && promoEnded(now, plan):
			err = failLockedPlan(ctx, plan, models.ActorSystemScheduler, "plan_expired", "Plan tidak diputuskan sebelum waktu promonya berakhir.")
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// CloseOpenPlans fails every plan that is still undecided. It must run its transaction's first query, like lockBatches:
// it locks all batches, so no plan can be opened or approved until that transaction ends.
func CloseOpenPlans(ctx context.Context, action, reason string) error {
	return db.TransactionWithAttempts(ctx, planLockAttempts, func(ctx context.Context) error {
		if _, err := model.Query[models.InventoryBatch]().OrderBy("id").LockForUpdate().Get(ctx); err != nil {
			return fmt.Errorf("lock all batches: %w", err)
		}
		open, err := model.Query[models.AgentActionPlan]().WhereIn("status", openPlanStatuses).OrderBy("id").Get(ctx)
		if err != nil {
			return fmt.Errorf("query open plans: %w", err)
		}
		for _, candidate := range open {
			// The agent and a rejection lock only the plan, so it may be decided by now...
			plan, err := lockPlan(ctx, candidate.ID)
			if err != nil {
				return err
			}
			if !slices.Contains(openPlanStatuses, plan.Status) {
				continue
			}
			if err := failLockedPlan(ctx, plan, models.ActorHuman, action, reason); err != nil {
				return err
			}
		}
		return nil
	})
}

func promoEnded(now time.Time, plan *models.AgentActionPlan) bool {
	return plan.RevertAt != nil && !plan.RevertAt.After(now)
}

// lockBatches must run the transaction's first query: MySQL fixes what plain reads see at the first of them,
// so an earlier read would hide plans that another transaction committed while this one waited for the locks.
func lockBatches(ctx context.Context, ids []int64) ([]models.InventoryBatch, error) {
	batches, err := model.Query[models.InventoryBatch]().
		WhereIn("id", ids).
		OrderBy("id").
		LockForUpdate().
		Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("lock batches: %w", err)
	}
	return batches, nil
}

// batchBusy reports whether a locked batch already has an open plan or a promo. A markdown sets the price of the
// product, so it also keeps the product's other batches busy.
func batchBusy(ctx context.Context, batch *models.InventoryBatch) (bool, error) {
	planned, err := model.Query[models.AgentActionPlan]().
		WhereEq("batch_id", batch.ID).
		WhereIn("status", openPlanStatuses).
		Exists(ctx)
	if err != nil {
		return false, fmt.Errorf("find open plans of batch %d: %w", batch.ID, err)
	}
	if planned {
		return true, nil
	}

	promoted, err := model.Query[models.ActivePromotion]().
		WhereEq("is_active", true).
		WhereRelationEq("agent_action_plan", "batch_id", batch.ID).
		Exists(ctx)
	if err != nil {
		return false, fmt.Errorf("find active promotions of batch %d: %w", batch.ID, err)
	}
	if promoted {
		return true, nil
	}
	return markedDown(ctx, batch.SKUID)
}

func markedDown(ctx context.Context, skuID int64) (bool, error) {
	found, err := model.Query[models.ActivePromotion]().
		WhereEq("is_active", true).
		WhereEq("primary_sku_id", skuID).
		WhereEq("promo_type", models.PromoTypeMarkdown).
		Exists(ctx)
	if err != nil {
		return false, fmt.Errorf("find active markdowns of menu_item %d: %w", skuID, err)
	}
	return found, nil
}
