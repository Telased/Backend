package pricingsimulations

import (
	"fmt"
	"math"
	"net/http"

	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/models"
)

type Input struct {
	BatchID                int64    `json:"batch_id"`
	StrategyType           string   `json:"strategy_type"`
	ProposedPrice          float64  `json:"proposed_price"`
	BundleSKUID            *int64   `json:"bundle_sku_id"`
	PairedSKUID            *int64   `json:"paired_sku_id"`
	ExpectedSellThroughPct *float64 `json:"expected_sell_through_pct"`
}

func (f *Input) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.BatchID, rule.Required, rule.Exists("inventory_batches", "id")),
		rule.Field(&f.StrategyType, rule.Required, rule.In("BUNDLE", "MARKDOWN")),
		rule.Field(&f.ProposedPrice, rule.Required, rule.Min(0)),
		rule.Field(&f.BundleSKUID, rule.Exists("menu_items", "id")),
		rule.Field(&f.PairedSKUID, rule.Exists("menu_items", "id")),
		rule.Field(&f.ExpectedSellThroughPct, rule.Min(0), rule.Max(100)),
	)
}

type Response struct {
	BatchID                int64    `json:"batch_id"`
	StrategyType           string   `json:"strategy_type"`
	BaseTotalPriceRp       float64  `json:"base_total_price_rp"`
	ProposedPriceRp        float64  `json:"proposed_price_rp"`
	DiscountPct            float64  `json:"discount_pct"`
	ProjectedUnitsCleared  int64    `json:"projected_units_cleared"`
	ProjectedWasteUnits    int64    `json:"projected_waste_units"`
	WasteLossZeroActionRp  float64  `json:"waste_loss_zero_action_rp"`
	NetMarginRecoveryRp    float64  `json:"net_margin_recovery_rp"`
	BlendedMarginPct       float64  `json:"blended_margin_pct"`
	GuardrailPass          bool     `json:"guardrail_pass"`
	GuardrailErrors        []string `json:"guardrail_errors"`
}

func Store(r *web.Request) *web.Response {
	input, err := r.Validate[Input]()
	if err != nil {
		return web.Fail(err)
	}

	pairedSKUID := input.PairedSKUID
	if pairedSKUID == nil {
		pairedSKUID = input.BundleSKUID
	}

	if input.StrategyType == "BUNDLE" && pairedSKUID == nil {
		return web.JSON(map[string]any{
			"message": "paired_sku_id (atau bundle_sku_id) wajib diisi untuk strategi BUNDLE.",
		}).WithStatus(http.StatusUnprocessableEntity)
	}

	batch, err := model.Query[models.InventoryBatch]().
		With("menu_item").
		WhereEq("id", input.BatchID).
		First(r)
	if err != nil {
		return web.Fail(err)
	}
	if batch.MenuItem == nil {
		return web.Abort(http.StatusNotFound)
	}

	primary := batch.MenuItem
	remainingQty := batch.RemainingQty
	primaryCOGS := batch.UnitCogs.Float64()
	primaryPkg := primary.PackagingCost.Float64()
	wasteLossZeroAction := float64(remainingQty) * primaryCOGS

	var baseTotal, unitCost, minFloor, discountPct float64
	guardrailErrors := make([]string, 0)

	if input.StrategyType == "MARKDOWN" {
		baseTotal = primary.BasePrice.Float64()
		unitCost = primaryCOGS
		minFloor = primaryPkg
		if baseTotal > 0 {
			discountPct = ((baseTotal - input.ProposedPrice) / baseTotal) * 100
		}

		if discountPct > 50 {
			guardrailErrors = append(guardrailErrors, "Diskon melebihi batas maksimal 50% dari base_price.")
		}
		if input.ProposedPrice <= minFloor {
			guardrailErrors = append(guardrailErrors, fmt.Sprintf("Harga jual harus di atas packaging_cost (Rp %.2f).", minFloor))
		}
	} else {
		paired, err := model.Find[models.MenuItem](r, *pairedSKUID)
		if err != nil {
			return web.Fail(err)
		}

		baseTotal = primary.BasePrice.Float64() + paired.BasePrice.Float64()
		unitCost = primaryCOGS + paired.UnitCOGS.Float64()
		minFloor = primaryPkg + paired.PackagingCost.Float64()
		if baseTotal > 0 {
			discountPct = ((baseTotal - input.ProposedPrice) / baseTotal) * 100
		}

		if discountPct > 50 {
			guardrailErrors = append(guardrailErrors, "Potongan harga bundle melebihi batas maksimal 50%.")
		}
		if input.ProposedPrice <= minFloor {
			guardrailErrors = append(guardrailErrors, fmt.Sprintf("Harga bundle harus di atas total packaging_cost (Rp %.2f).", minFloor))
		}
	}

	sellThroughPct := 65.0
	if input.StrategyType == "BUNDLE" {
		sellThroughPct = 75.0
	}
	if input.ExpectedSellThroughPct != nil {
		sellThroughPct = *input.ExpectedSellThroughPct
	}

	projectedCleared := int64(math.Round(float64(remainingQty) * (sellThroughPct / 100)))
	projectedWaste := max(int64(0), remainingQty-projectedCleared)

	revenue := float64(projectedCleared) * input.ProposedPrice
	totalCost := (float64(projectedCleared) * unitCost) + (float64(projectedWaste) * primaryCOGS)
	netProfit := revenue - totalCost
	netMarginRecovery := netProfit - (-wasteLossZeroAction)

	var blendedMarginPct float64
	if input.ProposedPrice > 0 {
		blendedMarginPct = round2(((input.ProposedPrice - unitCost) / input.ProposedPrice) * 100)
	}

	return web.JSON(Response{
		BatchID:               batch.ID,
		StrategyType:          input.StrategyType,
		BaseTotalPriceRp:      round2(baseTotal),
		ProposedPriceRp:       round2(input.ProposedPrice),
		DiscountPct:           round2(discountPct),
		ProjectedUnitsCleared: projectedCleared,
		ProjectedWasteUnits:   projectedWaste,
		WasteLossZeroActionRp: round2(wasteLossZeroAction),
		NetMarginRecoveryRp:   round2(netMarginRecovery),
		BlendedMarginPct:      blendedMarginPct,
		GuardrailPass:         len(guardrailErrors) == 0,
		GuardrailErrors:       guardrailErrors,
	})
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
