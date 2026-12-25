package actions

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/models"
)

const (
	clearanceWindowHours = 6
	staleAnalysisAfter   = 5 * time.Minute
	openAnalysesAttempts = 3
)

var (
	ErrStoreClosed = errors.New("Toko sudah tutup.")
	ErrBatchBusy   = errors.New("Batch sudah punya plan aktif, atau produknya sedang dipromosikan.")
)

// OpenAnalyses creates an analyzing plan for every batch that expires soon and isn't busy, soonest first,
// after failing the analyses that never finished. It returns ErrStoreClosed after closing time.
func OpenAnalyses(ctx context.Context) ([]int64, error) {
	now, _, err := JakartaNow(ctx)
	if err != nil {
		return nil, err
	}
	if storeClosed(now) {
		return nil, ErrStoreClosed
	}

	expiring, err := ExpiringBatches(ctx, clearanceWindowHours)
	if err != nil {
		return nil, err
	}
	stale, err := model.Query[models.AgentActionPlan]().
		WhereEq("status", models.PlanStatusAnalyzing).
		WhereLt("created_at", now.Add(-staleAnalysisAfter)).
		OrderBy("id").
		Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("query stale analyses: %w", err)
	}

	batchIDs := make([]int64, 0, len(expiring)+len(stale))
	for _, batch := range expiring {
		batchIDs = append(batchIDs, batch.BatchID)
	}
	for _, plan := range stale {
		batchIDs = append(batchIDs, plan.BatchID)
	}
	if len(batchIDs) == 0 {
		return []int64{}, nil
	}

	return db.TransactionValueWithAttempts(ctx, openAnalysesAttempts, func(ctx context.Context) ([]int64, error) {
		batches, err := lockBatches(ctx, batchIDs)
		if err != nil {
			return nil, err
		}
		if err := failStaleAnalyses(ctx, stale); err != nil {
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

func failStaleAnalyses(ctx context.Context, plans []models.AgentActionPlan) error {
	reason := fmt.Sprintf("Analisis AI tidak selesai dalam %d menit.", int(staleAnalysisAfter.Minutes()))
	for _, plan := range plans {
		if err := FailPlan(ctx, plan.ID, reason); err != nil && !errors.Is(err, ErrPlanNotAnalyzing) {
			return err
		}
	}
	return nil
}

// batchBusy reports whether a locked batch already has an open plan or a promo. A markdown sets the price of the
// product, so it also keeps the product's other batches busy.
func batchBusy(ctx context.Context, batch *models.InventoryBatch) (bool, error) {
	planned, err := model.Query[models.AgentActionPlan]().
		WhereEq("batch_id", batch.ID).
		WhereIn("status", []models.StatusAction{models.PlanStatusAnalyzing, models.PlanStatusPendingApproval}).
		Exists(ctx)
	if err != nil {
		return false, fmt.Errorf("find open plans of batch %d: %w", batch.ID, err)
	}
	if planned {
		return true, nil
	}

	promoted, err := model.Query[models.ActivePromotion]().
		WhereEq("is_active", true).
		WhereGroup(func(q *model.Builder[models.ActivePromotion]) *model.Builder[models.ActivePromotion] {
			return q.WhereRelationEq("agent_action_plan", "batch_id", batch.ID).
				OrWhereGroup(func(q *model.Builder[models.ActivePromotion]) *model.Builder[models.ActivePromotion] {
					return q.WhereEq("primary_sku_id", batch.SKUID).WhereEq("promo_type", models.PromoTypeMarkdown)
				})
		}).
		Exists(ctx)
	if err != nil {
		return false, fmt.Errorf("find active promotions of batch %d: %w", batch.ID, err)
	}
	return promoted, nil
}
