package pricingsimulations

import (
	"net/http"

	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/models"
	"app/services"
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
		rule.Field(&f.ProposedPrice, rule.Required, rule.Min(0), rule.Max(actions.MaxPriceRp)),
		rule.Field(&f.BundleSKUID, rule.Exists("menu_items", "id")),
		rule.Field(&f.PairedSKUID, rule.Exists("menu_items", "id")),
		rule.Field(&f.ExpectedSellThroughPct, rule.Min(0), rule.Max(100)),
	)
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
	if input.BundleSKUID != nil && *input.BundleSKUID != *pairedSKUID {
		return unprocessable("bundle_sku_id dan paired_sku_id harus sama jika keduanya diisi.")
	}
	if input.StrategyType == "BUNDLE" && pairedSKUID == nil {
		return unprocessable("bundle_sku_id wajib diisi untuk strategi BUNDLE.")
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

	now, _, err := actions.JakartaNow(r)
	if err != nil {
		return web.Fail(err)
	}
	if problems := actions.SellingProblems(now, &batch); len(problems) > 0 {
		return web.JSON(map[string]any{
			"message": "Batch tidak bisa disimulasikan.",
			"errors":  problems,
		}).WithStatus(http.StatusUnprocessableEntity)
	}

	demand, err := actions.ForecastDemand(r, &batch, services.From(r).Weather.Current(r))
	if err != nil {
		return web.Fail(err)
	}

	option := actions.PlanOption{
		StrategyType:  input.StrategyType,
		ProposedPrice: input.ProposedPrice,
		PairedSKUID:   pairedSKUID,
	}

	var projection actions.Projection
	if input.ExpectedSellThroughPct != nil {
		projection, err = actions.SimulatePricingAtSellThrough(r, &batch, option, demand, *input.ExpectedSellThroughPct)
	} else {
		projection, err = actions.SimulatePricing(r, &batch, option, demand)
	}
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(projection)
}

func unprocessable(message string) *web.Response {
	return web.JSON(map[string]any{"message": message}).WithStatus(http.StatusUnprocessableEntity)
}
