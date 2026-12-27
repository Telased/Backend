package actions

import (
	"context"
	"fmt"

	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/models"
)

func RollbackPromotions(ctx context.Context, forceAll bool) ([]int64, error) {
	now, _, err := JakartaNow(ctx)
	if err != nil {
		return nil, err
	}

	var rolledBackIDs []int64
	// An approval locks the menu item before it adds the promo, the opposite order...
	err = db.TransactionWithAttempts(ctx, planLockAttempts, func(ctx context.Context) error {
		rolledBackIDs = make([]int64, 0)

		q := model.Query[models.ActivePromotion]().
			With("agent_action_plan", "primary_sku").
			WhereEq("is_active", true).
			LockForUpdate()

		if !forceAll {
			q = q.WhereLe("revert_at", now)
		}

		promos, err := q.Get(ctx)
		if err != nil {
			return fmt.Errorf("query active promotions: %w", err)
		}

		for i := range promos {
			promo := &promos[i]
			if promo.PrimarySKU == nil {
				continue
			}

			primary := promo.PrimarySKU
			beforePrice := primary.ActivePrice.Float64()

			if promo.PromoType == models.PromoTypeMarkdown {
				if err := model.Update(ctx, primary, db.Values{"active_price": primary.BasePrice}); err != nil {
					return fmt.Errorf("restore active_price for menu_item %d: %w", primary.ID, err)
				}
			}

			if err := model.Update(ctx, promo, db.Values{"is_active": false}); err != nil {
				return fmt.Errorf("deactivate promotion %d: %w", promo.ID, err)
			}

			if promo.AgentActionPlan != nil {
				if err := model.Update(ctx, promo.AgentActionPlan, db.Values{"status": models.PlanStatusRolledBack}); err != nil {
					return fmt.Errorf("mark plan %d rolled_back: %w", promo.PlanID, err)
				}
			}

			toolInput := db.NewJSON(map[string]any{
				"promo_id":  promo.ID,
				"force_all": forceAll,
			})
			beforeState := db.NewJSON(map[string]any{
				"active_price": beforePrice,
				"is_active":    true,
			})
			afterState := db.NewJSON(map[string]any{
				"active_price": primary.BasePrice.Float64(),
				"is_active":    false,
			})

			if err := model.Create(ctx, &models.ExecutionAuditLog{
				PlanID:      &promo.PlanID,
				ActorType:   models.ActorSystemScheduler,
				ActionName:  "rollback_promotion",
				ToolInput:   &toolInput,
				BeforeState: &beforeState,
				AfterState:  &afterState,
			}); err != nil {
				return fmt.Errorf("log rollback for promotion %d: %w", promo.ID, err)
			}

			rolledBackIDs = append(rolledBackIDs, promo.ID)
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return rolledBackIDs, nil
}
