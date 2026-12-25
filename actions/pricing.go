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

	maxDiscountPct = 50.0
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

	hoursLeft := sellingHoursLeft(now, batch.ExpiresAt)
	expected := int64(math.Round(expectedHourlyRate(velocity, w) * hoursLeft))

	return Demand{
		Velocity:     velocity,
		Weather:      w,
		HoursLeft:    hoursLeft,
		OrganicUnits: min(batch.RemainingQty, expected),
	}, nil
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
	baseTotal, unitCost, minFloor := base, cogs, batch.MenuItem.PackagingCost.Float64()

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
		minFloor += paired.PackagingCost.Float64()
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

	guardrailErrors := pricingGuardrailErrors(opt, discountPct, minFloor)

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

func sellingHoursLeft(now, expiresAt time.Time) float64 {
	end := time.Date(now.Year(), now.Month(), now.Day(), storeClosingHour, 0, 0, 0, now.Location())
	if expiresAt.Before(end) {
		end = expiresAt
	}
	return max(0, end.Sub(now).Hours())
}

func expectedHourlyRate(v Velocity, w weather.Context) float64 {
	// CurrentHourlyRate is rounded for display, which can shift the forecast by a unit...
	current := float64(v.TodayUnitsSold) / float64(v.LookbackHours)
	if w.TrafficMultiplier >= 1 || v.HistoricalAvgRate == 0 {
		return current
	}

	// Today's sales may already be slow because of the rain, so applying both factors would count it twice...
	return min(current, v.HistoricalAvgRate*w.TrafficMultiplier)
}

func clearanceShare(strategy string, discountPct float64) float64 {
	share, fullDiscountPct := markdownClearanceShare, markdownFullDiscountPct
	if strategy == strategyBundle {
		share, fullDiscountPct = bundleClearanceShare, bundleFullDiscountPct
	}
	return share * min(1, max(0, discountPct/fullDiscountPct))
}

func pricingGuardrailErrors(opt PlanOption, discountPct, minFloor float64) []string {
	discountError := "Diskon melebihi batas maksimal 50% dari base_price."
	floorError := "Harga jual harus di atas packaging_cost (Rp %.2f)."
	if opt.StrategyType == strategyBundle {
		discountError = "Potongan harga bundle melebihi batas maksimal 50%."
		floorError = "Harga bundle harus di atas total packaging_cost (Rp %.2f)."
	}

	messages := make([]string, 0)
	if discountPct > maxDiscountPct {
		messages = append(messages, discountError)
	}
	if opt.ProposedPrice <= minFloor {
		messages = append(messages, fmt.Sprintf(floorError, minFloor))
	}
	return messages
}
