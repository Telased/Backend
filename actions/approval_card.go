package actions

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"go.laravel.com/model"

	"app/models"
)

// ApprovalCard is what a manager sees before deciding a plan: the snapshots and projections it was staged with, next
// to the stock and prices at CurrentAsOf, which are marked as current.
type ApprovalCard struct {
	PlanID           int64          `json:"plan_id"`
	StagedAt         time.Time      `json:"staged_at"`
	CurrentAsOf      time.Time      `json:"current_as_of"`
	Risk             CardRisk       `json:"risk"`
	Weather          map[string]any `json:"weather"`
	Velocity         map[string]any `json:"velocity"`
	ReasoningSummary string         `json:"reasoning_summary"`
	Options          []CardOption   `json:"options"`
	ZeroActionNetRp  *float64       `json:"zero_action_net_rp"`
	RevertAt         *time.Time     `json:"revert_at"`
}

type CardRisk struct {
	BatchID      int64     `json:"batch_id"`
	SKUID        int64     `json:"sku_id"`
	SKUCode      string    `json:"sku_code"`
	Name         string    `json:"name"`
	UnitsAtRisk  int64     `json:"units_at_risk"`
	HoursLeft    float64   `json:"hours_left"`
	COGSAtRiskRp float64   `json:"cogs_at_risk_rp"`
	ExpiresAt    time.Time `json:"expires_at"`
	IsCurrent    bool      `json:"is_current"`
}

type CardOption struct {
	Index         int          `json:"index"`
	IsRecommended bool         `json:"is_recommended"`
	StrategyType  string       `json:"strategy_type"`
	Title         string       `json:"title"`
	ProposedPrice float64      `json:"proposed_price"`
	PairedSKUID   *int64       `json:"paired_sku_id"`
	PairedName    *string      `json:"paired_name"`
	PromoMessage  string       `json:"promo_message"`
	PriceChange   *PriceChange `json:"price_change"`
	// Projection is null for plans staged without one, which a nil map would show as {}...
	Projection any `json:"projection"`
}

type PriceChange struct {
	From          float64 `json:"from"`
	To            float64 `json:"to"`
	FromIsCurrent bool    `json:"from_is_current"`
}

// PendingApprovalCards returns a card for every plan that can still be decided in time, soonest expiry first.
func PendingApprovalCards(ctx context.Context) ([]ApprovalCard, error) {
	now, _, err := JakartaNow(ctx)
	if err != nil {
		return nil, err
	}

	plans, err := model.Query[models.AgentActionPlan]().
		With("inventory_batch.menu_item").
		WhereEq("status", models.PlanStatusPendingApproval).
		WhereGroup(func(q *model.Builder[models.AgentActionPlan]) *model.Builder[models.AgentActionPlan] {
			return q.WhereNull("revert_at").OrWhereGroup(func(q *model.Builder[models.AgentActionPlan]) *model.Builder[models.AgentActionPlan] {
				return q.WhereGt("revert_at", now)
			})
		}).
		WhereRelation("inventory_batch", "expires_at", ">", now).
		OrderBy("id").
		Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("query pending plans: %w", err)
	}
	slices.SortStableFunc(plans, func(a, b models.AgentActionPlan) int {
		return a.InventoryBatch.ExpiresAt.Compare(b.InventoryBatch.ExpiresAt)
	})

	return approvalCards(ctx, now, plans)
}

// BuildApprovalCard needs the plan's inventory_batch.menu_item.
func BuildApprovalCard(ctx context.Context, plan *models.AgentActionPlan) (ApprovalCard, error) {
	if plan.InventoryBatch == nil || plan.InventoryBatch.MenuItem == nil {
		return ApprovalCard{}, errors.New("plan inventory_batch.menu_item must be loaded")
	}
	now, _, err := JakartaNow(ctx)
	if err != nil {
		return ApprovalCard{}, err
	}
	cards, err := approvalCards(ctx, now, []models.AgentActionPlan{*plan})
	if err != nil {
		return ApprovalCard{}, err
	}
	return cards[0], nil
}

func approvalCards(ctx context.Context, now time.Time, plans []models.AgentActionPlan) ([]ApprovalCard, error) {
	pairs, err := pairedItems(ctx, plans)
	if err != nil {
		return nil, err
	}
	cards := make([]ApprovalCard, len(plans))
	for i := range plans {
		cards[i] = approvalCard(now, &plans[i], pairs)
	}
	return cards, nil
}

func pairedItems(ctx context.Context, plans []models.AgentActionPlan) (map[int64]models.MenuItem, error) {
	var ids []int64
	for _, plan := range plans {
		for _, option := range plan.ProposedOptions.V {
			if id, ok := toInt64(optionPayload(option)["paired_sku_id"]); ok {
				ids = append(ids, id)
			}
		}
	}
	pairs := make(map[int64]models.MenuItem, len(ids))
	if len(ids) == 0 {
		return pairs, nil
	}

	items, err := model.Query[models.MenuItem]().WhereIn("id", ids).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("query paired menu items: %w", err)
	}
	for _, item := range items {
		pairs[item.ID] = item
	}
	return pairs, nil
}

func approvalCard(now time.Time, plan *models.AgentActionPlan, pairs map[int64]models.MenuItem) ApprovalCard {
	batch, item := plan.InventoryBatch, plan.InventoryBatch.MenuItem
	card := ApprovalCard{
		PlanID: plan.ID,
		// Nothing changes a pending plan after it is staged...
		StagedAt:    plan.UpdatedAt,
		CurrentAsOf: now,
		Risk: CardRisk{
			BatchID:      batch.ID,
			SKUID:        batch.SKUID,
			SKUCode:      item.SKUCode,
			Name:         item.Name,
			UnitsAtRisk:  batch.RemainingQty,
			HoursLeft:    round2(max(0, batch.ExpiresAt.Sub(now).Hours())),
			COGSAtRiskRp: round2(float64(batch.RemainingQty) * batch.UnitCogs.Float64()),
			ExpiresAt:    batch.ExpiresAt,
			IsCurrent:    true,
		},
		Weather:  plan.WeatherSnapshot.V,
		Velocity: plan.VelocitySnapshot.V,
		Options:  make([]CardOption, len(plan.ProposedOptions.V)),
		RevertAt: plan.RevertAt,
	}
	if plan.ReasoningSummary != nil {
		card.ReasoningSummary = *plan.ReasoningSummary
	}

	for i, option := range plan.ProposedOptions.V {
		card.Options[i] = cardOption(i, optionPayload(option), item, pairs)
		projection, _ := option["projection"].(map[string]any)
		// Doing nothing has the same result whichever option it is compared with...
		if net, ok := projection["zero_action_net_rp"].(float64); ok && card.ZeroActionNetRp == nil {
			card.ZeroActionNetRp = &net
		}
	}
	return card
}

func cardOption(index int, payload map[string]any, item *models.MenuItem, pairs map[int64]models.MenuItem) CardOption {
	option := CardOption{
		Index:         index,
		IsRecommended: index == 0,
		StrategyType:  toString(payload["strategy_type"]),
		Title:         toString(payload["title"]),
		ProposedPrice: toFloat64(payload["proposed_price"]),
		PromoMessage:  toString(payload["promo_message"]),
		Projection:    payload["projection"],
	}

	switch option.StrategyType {
	case strategyMarkdown:
		option.PriceChange = &PriceChange{From: item.ActivePrice.Float64(), To: option.ProposedPrice, FromIsCurrent: true}
	case strategyBundle:
		id, ok := toInt64(payload["paired_sku_id"])
		if !ok {
			break
		}
		option.PairedSKUID = &id
		if pair, found := pairs[id]; found {
			option.PairedName = &pair.Name
			option.PriceChange = &PriceChange{
				From:          round2(item.ActivePrice.Float64() + pair.ActivePrice.Float64()),
				To:            option.ProposedPrice,
				FromIsCurrent: true,
			}
		}
	}
	return option
}
