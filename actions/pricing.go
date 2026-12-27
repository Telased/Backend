package actions

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"go.laravel.com/model"

	"app/models"
	"app/weather"
)

const (
	strategyBundle   = "BUNDLE"
	strategyMarkdown = "MARKDOWN"

	storeClosingHour      = 21
	forecastLookbackHours = 3

	// Demo assumptions, not measured from sales...
	markdownClearanceShare  = 0.65
	markdownFullDiscountPct = 25.0
	bundleClearanceShare    = 0.75
	bundleFullDiscountPct   = 15.0

	// MaxPriceRp is the largest amount the decimal(12, 2) price columns can store.
	MaxPriceRp = 9_999_999_999.99
)

type PlanOption struct {
	StrategyType  string      `json:"strategy_type"`
	Title         string      `json:"title"`
	ProposedPrice float64     `json:"proposed_price"`
	PairedSKUID   *int64      `json:"paired_sku_id,omitempty"`
	PromoMessage  string      `json:"promo_message,omitempty"`
	Projection    *Projection `json:"projection,omitempty"`
}

type Projection struct {
	BatchID               int64    `json:"batch_id"`
	StrategyType          string   `json:"strategy_type"`
	BaseTotalPriceRp      float64  `json:"base_total_price_rp"`
	ProposedPriceRp       float64  `json:"proposed_price_rp"`
	DiscountPct           float64  `json:"discount_pct"`
	OrganicUnits          int64    `json:"organic_units"`
	ProjectedUnitsCleared int64    `json:"projected_units_cleared"`
	ProjectedWasteUnits   int64    `json:"projected_waste_units"`
	WasteLossZeroActionRp float64  `json:"waste_loss_zero_action_rp"`
	ZeroActionNetRp       float64  `json:"zero_action_net_rp"`
	NetMarginRecoveryRp   float64  `json:"net_margin_recovery_rp"`
	BlendedMarginPct      float64  `json:"blended_margin_pct"`
	GuardrailPass         bool     `json:"guardrail_pass"`
	GuardrailErrors       []string `json:"guardrail_errors"`
}

type Demand struct {
	Velocity     Velocity
	Weather      weather.Context
	HoursLeft    float64
	OrganicUnits int64
}

func ForecastDemand(ctx context.Context, batch *models.InventoryBatch, w weather.Context) (Demand, error) {
	now, _, err := JakartaNow(ctx)
	if err != nil {
		return Demand{}, err
	}

	velocity, err := SalesVelocity(ctx, batch.SKUID, forecastLookbackHours)
	if err != nil {
		return Demand{}, err
	}

	ahead, err := unitsSoldFirst(ctx, batch, now)
	if err != nil {
		return Demand{}, err
	}

	hoursLeft := sellingHoursLeft(now, batch.ExpiresAt)
	expected := int64(math.Round(expectedHourlyRate(velocity, w)*hoursLeft)) - ahead

	return Demand{
		Velocity:     velocity,
		Weather:      w,
		HoursLeft:    hoursLeft,
		OrganicUnits: min(batch.RemainingQty, max(0, expected)),
	}, nil
}

// unitsSoldFirst counts the stock of the same product that the POS sells before this batch.
func unitsSoldFirst(ctx context.Context, batch *models.InventoryBatch, now time.Time) (int64, error) {
	units, err := model.Query[models.InventoryBatch]().
		WhereEq("sku_id", batch.SKUID).
		WhereNe("id", batch.ID).
		WhereEq("status", models.StatusActive).
		WhereGt("expires_at", now).
		WhereGroup(func(q *model.Builder[models.InventoryBatch]) *model.Builder[models.InventoryBatch] {
			return q.WhereLt("expires_at", batch.ExpiresAt).
				OrWhereGroup(func(q *model.Builder[models.InventoryBatch]) *model.Builder[models.InventoryBatch] {
					return q.WhereEq("expires_at", batch.ExpiresAt).WhereLt("id", batch.ID)
				})
		}).
		Sum[int64](ctx, "remaining_qty")
	if err != nil {
		return 0, fmt.Errorf("sum stock sold before batch %d: %w", batch.ID, err)
	}
	return units, nil
}

// SellingProblems adds to BatchProblems that the store is closed at now, which must be in the store's time zone.
func SellingProblems(now time.Time, batch *models.InventoryBatch) []string {
	problems := BatchProblems(now, batch)
	if storeClosed(now) {
		problems = append(problems, fmt.Sprintf("Toko sudah tutup (pukul %d:00 WIB).", storeClosingHour))
	}
	return problems
}

// BatchProblems explains why a batch can't be promoted. People may plan the next day's promos after closing time.
func BatchProblems(now time.Time, batch *models.InventoryBatch) []string {
	var problems []string
	if batch.Status != models.StatusActive {
		problems = append(problems, fmt.Sprintf("Batch tidak aktif (status: %s).", batch.Status))
	}
	if !batch.ExpiresAt.After(now) {
		problems = append(problems, "Batch sudah kedaluwarsa.")
	}
	if batch.RemainingQty <= 0 {
		problems = append(problems, "Stok batch sudah habis.")
	}
	return problems
}

func (d Demand) ShouldHold(remaining int64) bool {
	return d.Velocity.VelocityRatio >= 1 && d.OrganicUnits >= remaining
}

func SimulatePricing(ctx context.Context, batch *models.InventoryBatch, opt PlanOption, d Demand) (Projection, error) {
	return simulatePricing(ctx, batch, opt, d, nil)
}

// SimulatePricingAtSellThrough replaces the assumed clearance share with a percentage of the units demand leaves over.
func SimulatePricingAtSellThrough(ctx context.Context, batch *models.InventoryBatch, opt PlanOption, d Demand, sellThroughPct float64) (Projection, error) {
	return simulatePricing(ctx, batch, opt, d, &sellThroughPct)
}

func simulatePricing(ctx context.Context, batch *models.InventoryBatch, opt PlanOption, d Demand, sellThroughPct *float64) (Projection, error) {
	if batch.MenuItem == nil {
		return Projection{}, errors.New("batch menu_item must be loaded")
	}

	base := batch.MenuItem.BasePrice.Float64()
	cogs := batch.UnitCogs.Float64()
	baseTotal, unitCost := base, cogs

	switch opt.StrategyType {
	case strategyMarkdown:
	case strategyBundle:
		if opt.PairedSKUID == nil {
			return Projection{}, errors.New("a bundle needs a paired_sku_id")
		}
		paired, err := model.Find[models.MenuItem](ctx, *opt.PairedSKUID)
		if err != nil {
			return Projection{}, fmt.Errorf("find paired menu_item %d: %w", *opt.PairedSKUID, err)
		}
		baseTotal += paired.BasePrice.Float64()
		unitCost += paired.UnitCOGS.Float64()
	default:
		return Projection{}, fmt.Errorf("unknown strategy %q", opt.StrategyType)
	}

	var discountPct float64
	if baseTotal > 0 {
		discountPct = (baseTotal - opt.ProposedPrice) / baseTotal * 100
	}

	share := clearanceShare(opt.StrategyType, discountPct)
	if sellThroughPct != nil {
		share = *sellThroughPct / 100
	}

	organic := min(batch.RemainingQty, d.OrganicUnits)
	leftover := batch.RemainingQty - organic
	extra := int64(math.Round(float64(leftover) * share))
	waste := leftover - extra

	// Organic buyers of a marked-down item pay the promo price, while a bundle leaves the regular price in place...
	organicPrice := base
	if opt.StrategyType == strategyMarkdown {
		organicPrice = opt.ProposedPrice
	}

	wasteLossZeroAction := float64(leftover) * cogs
	zeroActionNet := float64(organic)*(base-cogs) - wasteLossZeroAction
	planNet := float64(organic)*(organicPrice-cogs) + float64(extra)*(opt.ProposedPrice-unitCost) - float64(waste)*cogs

	var blendedMarginPct float64
	if opt.ProposedPrice > 0 {
		blendedMarginPct = (opt.ProposedPrice - unitCost) / opt.ProposedPrice * 100
	}

	guardrailErrors, err := ValidateGuardrails(ctx, batch, guardrailPayload(opt))
	if err != nil {
		return Projection{}, err
	}
	if guardrailErrors == nil {
		guardrailErrors = []string{}
	}

	return Projection{
		BatchID:               batch.ID,
		StrategyType:          opt.StrategyType,
		BaseTotalPriceRp:      round2(baseTotal),
		ProposedPriceRp:       round2(opt.ProposedPrice),
		DiscountPct:           round2(discountPct),
		OrganicUnits:          organic,
		ProjectedUnitsCleared: organic + extra,
		ProjectedWasteUnits:   waste,
		WasteLossZeroActionRp: round2(wasteLossZeroAction),
		ZeroActionNetRp:       round2(zeroActionNet),
		NetMarginRecoveryRp:   round2(planNet - zeroActionNet),
		BlendedMarginPct:      round2(blendedMarginPct),
		GuardrailPass:         len(guardrailErrors) == 0,
		GuardrailErrors:       guardrailErrors,
	}, nil
}

func closingTime(now time.Time) time.Time {
	return time.Date(now.Year(), now.Month(), now.Day(), storeClosingHour, 0, 0, 0, now.Location())
}

// nextClosingTime is tomorrow's once the store has closed.
func nextClosingTime(now time.Time) time.Time {
	closing := closingTime(now)
	if storeClosed(now) {
		return closing.AddDate(0, 0, 1)
	}
	return closing
}

func storeClosed(now time.Time) bool {
	return !now.Before(closingTime(now))
}

func sellingHoursLeft(now, expiresAt time.Time) float64 {
	end := closingTime(now)
	if expiresAt.Before(end) {
		end = expiresAt
	}
	return max(0, end.Sub(now).Hours())
}

func expectedHourlyRate(v Velocity, w weather.Context) float64 {
	// The displayed rates are rounded, which can shift the forecast by a unit...
	current := float64(v.TodayUnitsSold) / float64(v.LookbackHours)
	if w.TrafficMultiplier >= 1 || v.UnroundedHistoricalRate == 0 {
		return current
	}

	// Today's sales may already be slow because of the rain, so applying both factors would count it twice...
	return min(current, v.UnroundedHistoricalRate*w.TrafficMultiplier)
}

func clearanceShare(strategy string, discountPct float64) float64 {
	share, fullDiscountPct := markdownClearanceShare, markdownFullDiscountPct
	if strategy == strategyBundle {
		share, fullDiscountPct = bundleClearanceShare, bundleFullDiscountPct
	}
	return share * min(1, max(0, discountPct/fullDiscountPct))
}

func guardrailPayload(opt PlanOption) map[string]any {
	payload := map[string]any{
		"strategy_type":  opt.StrategyType,
		"proposed_price": opt.ProposedPrice,
	}
	if opt.PairedSKUID != nil {
		payload["paired_sku_id"] = *opt.PairedSKUID
	}
	return payload
}
