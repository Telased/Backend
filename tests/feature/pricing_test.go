package feature_test

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/numeric"

	"app/actions"
	"app/models"
	"app/tests"
	"app/weather"
)

const simulatePath = "/api/tools/simulate-pricing"

type simulationResponse struct {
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

func markdownAt(price float64) actions.PlanOption {
	return actions.PlanOption{StrategyType: "MARKDOWN", Title: "Flash Sale", ProposedPrice: price}
}

func bundleAt(price float64, pairedSKUID int64) actions.PlanOption {
	return actions.PlanOption{StrategyType: "BUNDLE", Title: "Paket Hujan", ProposedPrice: price, PairedSKUID: &pairedSKUID}
}

func seedBatchWithMenu(t *testing.T, client *laraveltest.Client) (*models.InventoryBatch, models.MenuItem) {
	t.Helper()
	pastry, beverage, batch := seedTestMenuAndBatch(t, client.Context())
	batch.MenuItem = &pastry
	return &batch, beverage
}

func simulate(t *testing.T, client *laraveltest.Client, input map[string]any) simulationResponse {
	t.Helper()
	resp := client.PostJSON(simulatePath, input).AssertOK()

	var simulation simulationResponse
	decoder := json.NewDecoder(strings.NewReader(resp.Body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&simulation); err != nil {
		t.Fatal(err)
	}
	return simulation
}

func TestSimulatePricingProjectsClearance(t *testing.T) {
	client := tests.New(t)
	batch, beverage := seedBatchWithMenu(t, client)

	cases := map[string]struct {
		remaining, organic     int64
		option                 actions.PlanOption
		cleared, waste         int64
		zeroActionNet, recover float64
	}{
		"bundle":                {14, 2, bundleAt(45000, beverage.ID), 11, 3, -132000, 351000},
		"markdown":              {14, 2, markdownAt(24000), 10, 4, -132000, 176000},
		"partial discount":      {14, 2, markdownAt(28000), 6, 8, -132000, 104000},
		"no discount":           {14, 2, markdownAt(32000), 2, 12, -132000, 0},
		"bundle above base":     {14, 2, bundleAt(60000, beverage.ID), 2, 12, -132000, 0},
		"markdown above base":   {14, 2, markdownAt(40000), 2, 12, -132000, 16000},
		"sold out organic":      {14, 14, bundleAt(45000, beverage.ID), 14, 0, 252000, 0},
		"small bundle discount": {14, 2, bundleAt(51300, beverage.ID), 8, 6, -132000, 271800},
		"nothing remaining":     {0, 0, markdownAt(24000), 0, 0, 0, 0},
		"stale demand":          {1, 2, markdownAt(24000), 1, 0, 18000, -8000},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			batch.RemainingQty = tc.remaining
			got, err := actions.SimulatePricing(client.Context(), batch, tc.option, actions.Demand{OrganicUnits: tc.organic})
			if err != nil {
				t.Fatal(err)
			}
			if got.ProjectedUnitsCleared != tc.cleared || got.ProjectedWasteUnits != tc.waste {
				t.Errorf("expected %d cleared and %d wasted, got %+v", tc.cleared, tc.waste, got)
			}
			if got.ZeroActionNetRp != tc.zeroActionNet || got.NetMarginRecoveryRp != tc.recover {
				t.Errorf("expected zero action %v and recovery %v, got %+v", tc.zeroActionNet, tc.recover, got)
			}
		})
	}
}

func TestSimulatePricingUsesBatchCost(t *testing.T) {
	client := tests.New(t)
	batch, _ := seedBatchWithMenu(t, client)
	batch.UnitCogs = numeric.FromInt(10000)

	got, err := actions.SimulatePricing(client.Context(), batch, markdownAt(24000), actions.Demand{OrganicUnits: 2})
	if err != nil {
		t.Fatal(err)
	}
	if got.WasteLossZeroActionRp != 120000 || got.ZeroActionNetRp != -76000 || got.NetMarginRecoveryRp != 176000 {
		t.Fatalf("expected the batch's own cost of 10000 per unit, got %+v", got)
	}
	if got.BlendedMarginPct != 58.33 {
		t.Fatalf("expected a 58.33%% margin, got %v", got.BlendedMarginPct)
	}
}

func TestSimulatePricingRejectsIncompleteOptions(t *testing.T) {
	client := tests.New(t)
	batch, _ := seedBatchWithMenu(t, client)

	for name, option := range map[string]actions.PlanOption{
		"bundle without pair": {StrategyType: "BUNDLE", ProposedPrice: 45000},
		"bundle unknown pair": bundleAt(45000, -1),
		"unknown strategy":    {StrategyType: "GIVEAWAY", ProposedPrice: 24000},
	} {
		if _, err := actions.SimulatePricing(client.Context(), batch, option, actions.Demand{}); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}

	batch.MenuItem = nil
	if _, err := actions.SimulatePricing(client.Context(), batch, markdownAt(24000), actions.Demand{}); err == nil {
		t.Error("expected an error without the menu item")
	}
}

func TestShouldHold(t *testing.T) {
	for _, tc := range []struct {
		ratio              float64
		organic, remaining int64
		want               bool
	}{
		{1.5, 14, 14, true},
		{1, 14, 14, true},
		{1.5, 10, 14, false},
		{0.5, 14, 14, false},
	} {
		demand := actions.Demand{Velocity: actions.Velocity{VelocityRatio: tc.ratio}, OrganicUnits: tc.organic}
		if got := demand.ShouldHold(tc.remaining); got != tc.want {
			t.Errorf("ratio %v with %d of %d: expected %v, got %v", tc.ratio, tc.organic, tc.remaining, tc.want, got)
		}
	}
}

func TestForecastDoesNotDoubleCountRain(t *testing.T) {
	client := tests.New(t)
	now := travelToAfternoon(t, client)
	batch, _ := seedBatchWithMenu(t, client)
	batch.ExpiresAt = now.Add(6 * time.Hour)
	recordSale(t, client, batch.SKUID, 6, now.AddDate(0, 0, -7).Add(-time.Hour))
	recordSale(t, client, batch.SKUID, 3, now.Add(-time.Hour))

	heavyRain := weather.Context{TrafficMultiplier: 0.55, WeatherStatus: "OK"}
	demand, err := actions.ForecastDemand(client.Context(), batch, heavyRain)
	if err != nil {
		t.Fatal(err)
	}
	if demand.Velocity.HistoricalAvgRate != 2 || demand.Velocity.VelocityRatio != 0.5 {
		t.Fatalf("expected 2 per hour historically at ratio 0.5, got %+v", demand.Velocity)
	}
	if demand.OrganicUnits != 6 || demand.HoursLeft != 6 || demand.Weather != heavyRain {
		t.Fatalf("expected 6 units over 6 hours of rain, got %+v", demand)
	}
}

func TestForecastDemandFollowsWeather(t *testing.T) {
	for name, tc := range map[string]struct {
		history, today int64
		multiplier     float64
		organic        int64
	}{
		"clear uses today's rate":               {6, 9, 1, 12},
		"rain caps strong sales":                {6, 9, 0.55, 4},
		"clear is capped at the stock":          {6, 60, 1, 14},
		"rain without samples uses today":       {0, 6, 0.55, 8},
		"no sales at all in clear weather":      {0, 0, 1, 0},
		"no sales at all in rain":               {0, 0, 0.55, 0},
		"slow sales in clear weather stay slow": {6, 3, 1, 4},
	} {
		t.Run(name, func(t *testing.T) {
			client := tests.New(t)
			now := travelToAfternoon(t, client)
			batch, _ := seedBatchWithMenu(t, client)
			if tc.history > 0 {
				recordSale(t, client, batch.SKUID, tc.history, now.AddDate(0, 0, -7).Add(-time.Hour))
			}
			if tc.today > 0 {
				recordSale(t, client, batch.SKUID, tc.today, now.Add(-time.Hour))
			}

			demand, err := actions.ForecastDemand(client.Context(), batch, weather.Context{TrafficMultiplier: tc.multiplier})
			if err != nil {
				t.Fatal(err)
			}
			if demand.OrganicUnits != tc.organic {
				t.Fatalf("expected %d units, got %+v", tc.organic, demand)
			}
		})
	}
}

func TestForecastNewProductFollowsTodayInRain(t *testing.T) {
	for name, tc := range map[string]struct {
		today, organic int64
		hold           bool
	}{
		"sells part of the stock": {6, 8, false},
		"sells all the stock":     {12, 14, true},
	} {
		t.Run(name, func(t *testing.T) {
			client := tests.New(t)
			now := travelToAfternoon(t, client)
			batch, beverage := seedBatchWithMenu(t, client)
			recordSale(t, client, beverage.ID, 5, now.AddDate(0, 0, -14).Add(-time.Hour))
			recordSale(t, client, batch.SKUID, tc.today, now.Add(-time.Hour))

			demand, err := actions.ForecastDemand(client.Context(), batch, weather.Context{TrafficMultiplier: 0.55})
			if err != nil {
				t.Fatal(err)
			}
			if demand.Velocity.SampleDays != 2 || demand.Velocity.HistoricalAvgRate != 0 {
				t.Fatalf("expected two empty sample weeks, got %+v", demand.Velocity)
			}
			if demand.OrganicUnits != tc.organic || demand.ShouldHold(batch.RemainingQty) != tc.hold {
				t.Errorf("%d sold today: expected %d units and hold %v, got %+v", tc.today, tc.organic, tc.hold, demand)
			}
		})
	}
}

func TestForecastUsesUnroundedCurrentRate(t *testing.T) {
	client := tests.New(t)
	now := travelToAfternoon(t, client)
	batch, _ := seedBatchWithMenu(t, client)
	batch.ExpiresAt = now.Add(4*time.Hour + 30*time.Minute)
	recordSale(t, client, batch.SKUID, 3, now.AddDate(0, 0, -7).Add(-time.Hour))
	recordSale(t, client, batch.SKUID, 1, now.Add(-time.Hour))

	for _, multiplier := range []float64{1, 0.55} {
		demand, err := actions.ForecastDemand(client.Context(), batch, weather.Context{TrafficMultiplier: multiplier})
		if err != nil {
			t.Fatal(err)
		}
		if demand.OrganicUnits != 2 {
			t.Errorf("x%v: expected a third of a unit per hour to round to 2 over 4.5 hours, got %+v", multiplier, demand)
		}
	}
}

func TestForecastUsesUnroundedHistoricalRate(t *testing.T) {
	client := tests.New(t)
	now := travelToAfternoon(t, client)
	batch, _ := seedBatchWithMenu(t, client)
	batch.ExpiresAt = now.Add(4*time.Hour + 5*time.Minute)
	recordSale(t, client, batch.SKUID, 2, now.AddDate(0, 0, -7).Add(-time.Hour))
	recordSale(t, client, batch.SKUID, 6, now.Add(-time.Hour))

	demand, err := actions.ForecastDemand(client.Context(), batch, weather.Context{TrafficMultiplier: 0.55})
	if err != nil {
		t.Fatal(err)
	}
	if demand.Velocity.HistoricalAvgRate != 0.67 {
		t.Fatalf("expected the displayed rate to stay rounded, got %+v", demand.Velocity)
	}
	if demand.OrganicUnits != 1 {
		t.Fatalf("expected 1.497 units to round to 1, got %+v", demand)
	}
}

func TestForecastSharesDemandBetweenBatches(t *testing.T) {
	client := tests.New(t)
	now := travelToAfternoon(t, client)
	first, beverage := seedBatchWithMenu(t, client)
	addBatch := func(skuID int64, expiresAt time.Time, status models.StatusInventory) *models.InventoryBatch {
		batch := models.InventoryBatch{
			SKUID:        skuID,
			InitialQty:   14,
			RemainingQty: 14,
			UnitCogs:     numeric.FromInt(14000),
			BakedAt:      now.Add(-8 * time.Hour),
			ExpiresAt:    expiresAt,
			Status:       status,
		}
		if err := model.Create(client.Context(), &batch); err != nil {
			t.Fatal(err)
		}
		return &batch
	}
	second := addBatch(first.SKUID, now.Add(5*time.Hour), models.StatusActive)
	sameExpiry := addBatch(first.SKUID, now.Add(5*time.Hour), models.StatusActive)
	addBatch(first.SKUID, now.Add(-time.Hour), models.StatusActive)
	addBatch(first.SKUID, now.Add(time.Hour), models.StatusCleared)
	addBatch(beverage.ID, now.Add(time.Hour), models.StatusActive)
	recordSale(t, client, first.SKUID, 12, now.AddDate(0, 0, -7).Add(-time.Hour))
	recordSale(t, client, first.SKUID, 12, now.Add(-time.Hour))

	for name, tc := range map[string]struct {
		batch   *models.InventoryBatch
		organic int64
		hold    bool
	}{
		"expires first":      {first, 14, true},
		"expires second":     {second, 6, false},
		"same expiry, newer": {sameExpiry, 0, false},
	} {
		demand, err := actions.ForecastDemand(client.Context(), tc.batch, weather.Context{TrafficMultiplier: 1})
		if err != nil {
			t.Fatal(err)
		}
		if demand.Velocity.VelocityRatio != 1 {
			t.Fatalf("expected ratio 1, got %+v", demand.Velocity)
		}
		if demand.OrganicUnits != tc.organic || demand.ShouldHold(tc.batch.RemainingQty) != tc.hold {
			t.Errorf("%s: expected %d units and hold %v, got %+v", name, tc.organic, tc.hold, demand)
		}
	}
}

func TestForecastHoursLeft(t *testing.T) {
	client := tests.New(t)
	batch, _ := seedBatchWithMenu(t, client)
	afternoon := travelToAfternoon(t, client)
	at := func(hour, minute int) time.Time {
		return time.Date(afternoon.Year(), afternoon.Month(), afternoon.Day(), hour, minute, 0, 0, afternoon.Location())
	}

	for name, tc := range map[string]struct {
		now, expiresAt time.Time
		want           float64
	}{
		"expires before closing": {at(15, 0), at(16, 30), 1.5},
		"closes before expiry":   {at(15, 0), at(23, 0), 6},
		"previous day in UTC":    {at(6, 0), at(23, 0), 15},
		"already expired":        {at(15, 0), at(14, 0), 0},
		"at closing":             {at(21, 0), at(23, 0), 0},
		"after closing":          {at(21, 30), at(23, 0), 0},
	} {
		client.TravelTo(tc.now)
		recordSale(t, client, batch.SKUID, 3, tc.now.Add(-time.Hour))
		batch.ExpiresAt = tc.expiresAt.UTC()

		demand, err := actions.ForecastDemand(client.Context(), batch, weather.Context{TrafficMultiplier: 1})
		if err != nil {
			t.Fatal(err)
		}
		if math.Abs(demand.HoursLeft-tc.want) > 1e-9 {
			t.Errorf("%s: expected %v hours, got %v", name, tc.want, demand.HoursLeft)
		}
		if sells := demand.OrganicUnits > 0; sells != (tc.want > 0) {
			t.Errorf("%s: unexpected organic units %d", name, demand.OrganicUnits)
		}
	}
}

func TestSimulatePricingUsesVelocityAndWeather(t *testing.T) {
	client := newWeatherClient(t, nil)
	now := travelToAfternoon(t, client)
	provider := fakeForecast(client, forecast(65))
	pastry, beverage, batch := seedTestMenuAndBatch(t, client.Context())
	recordSale(t, client, pastry.ID, 3, now.AddDate(0, 0, -7).Add(-time.Hour))
	recordSale(t, client, pastry.ID, 3, now.Add(-time.Hour))

	want := simulationResponse{
		BatchID:               batch.ID,
		StrategyType:          "BUNDLE",
		BaseTotalPriceRp:      57000,
		ProposedPriceRp:       45000,
		DiscountPct:           21.05,
		OrganicUnits:          2,
		ProjectedUnitsCleared: 11,
		ProjectedWasteUnits:   3,
		WasteLossZeroActionRp: 168000,
		ZeroActionNetRp:       -132000,
		NetMarginRecoveryRp:   351000,
		BlendedMarginPct:      55.56,
		GuardrailPass:         true,
		GuardrailErrors:       []string{},
	}
	for _, pairs := range []map[string]any{
		{"bundle_sku_id": beverage.ID},
		{"paired_sku_id": beverage.ID},
		{"bundle_sku_id": beverage.ID, "paired_sku_id": beverage.ID},
	} {
		input := map[string]any{"batch_id": batch.ID, "strategy_type": "BUNDLE", "proposed_price": 45000}
		for field, id := range pairs {
			input[field] = id
		}
		if got := simulate(t, client, input); !reflect.DeepEqual(got, want) {
			t.Errorf("%v: expected %+v, got %+v", pairs, want, got)
		}
	}
	provider.AssertSentCount(1)

	for sellThrough, cleared := range map[float64]int64{0: 2, 50: 8, 100: 14} {
		got := simulate(t, client, map[string]any{
			"batch_id":                  batch.ID,
			"strategy_type":             "MARKDOWN",
			"proposed_price":            24000,
			"expected_sell_through_pct": sellThrough,
		})
		if got.ProjectedUnitsCleared != cleared || got.ProjectedWasteUnits != 14-cleared {
			t.Errorf("sell-through %v%%: expected %d cleared, got %+v", sellThrough, cleared, got)
		}
	}
}

func TestSimulatePricingSurvivesWeatherOutage(t *testing.T) {
	client := newWeatherClient(t, nil)
	now := travelToAfternoon(t, client)
	fakeForecast(client, httpclienttest.FailedConnection())
	pastry, _, batch := seedTestMenuAndBatch(t, client.Context())
	recordSale(t, client, pastry.ID, 3, now.Add(-time.Hour))

	got := simulate(t, client, map[string]any{"batch_id": batch.ID, "strategy_type": "MARKDOWN", "proposed_price": 24000})
	if got.OrganicUnits != 4 {
		t.Fatalf("expected 4 organic units at the normal rate, got %+v", got)
	}
}

func TestSimulatePricingRejectsInvalidPairs(t *testing.T) {
	client := newWeatherClient(t, nil)
	travelToAfternoon(t, client)
	provider := fakeForecast(client, forecast(0))
	pastry, beverage, batch := seedTestMenuAndBatch(t, client.Context())
	bundle := map[string]any{"batch_id": batch.ID, "strategy_type": "BUNDLE", "proposed_price": 45000}

	var missing struct {
		Message string `json:"message"`
	}
	resp := client.PostJSON(simulatePath, bundle).AssertStatus(http.StatusUnprocessableEntity)
	if err := json.Unmarshal([]byte(resp.Body), &missing); err != nil {
		t.Fatal(err)
	}
	if missing.Message != "bundle_sku_id wajib diisi untuk strategi BUNDLE." {
		t.Errorf("unexpected message %q", missing.Message)
	}

	bundle["paired_sku_id"] = -1
	client.PostJSON(simulatePath, bundle).AssertStatus(http.StatusUnprocessableEntity).AssertInvalid("paired_sku_id")

	bundle["paired_sku_id"] = beverage.ID
	bundle["bundle_sku_id"] = pastry.ID
	client.PostJSON(simulatePath, bundle).AssertStatus(http.StatusUnprocessableEntity)
	provider.AssertNothingSent()
}

func TestSimulatePricingRejectsUnsellableBatches(t *testing.T) {
	client := newWeatherClient(t, nil)
	afternoon := travelToAfternoon(t, client)
	provider := fakeForecast(client, forecast(0))
	_, _, batch := seedTestMenuAndBatch(t, client.Context())

	for name, tc := range map[string]struct {
		now, expiresAt time.Time
		status         models.StatusInventory
		message        string
	}{
		"not active": {afternoon, afternoon.Add(time.Hour), models.StatusCleared, "Batch tidak aktif (status: cleared)."},
		"expired":    {afternoon, afternoon, models.StatusActive, "Batch sudah kedaluwarsa."},
		"closed":     {afternoon.Add(6 * time.Hour), afternoon.Add(8 * time.Hour), models.StatusActive, "Toko sudah tutup (pukul 21:00 WIB)."},
	} {
		client.TravelTo(tc.now)
		if err := model.Update(client.Context(), &batch, db.Values{"expires_at": tc.expiresAt, "status": tc.status}); err != nil {
			t.Fatal(err)
		}

		resp := client.PostJSON(simulatePath, map[string]any{
			"batch_id": batch.ID, "strategy_type": "MARKDOWN", "proposed_price": 24000,
		}).AssertStatus(http.StatusUnprocessableEntity)
		var body struct {
			Message string   `json:"message"`
			Errors  []string `json:"errors"`
		}
		if err := json.Unmarshal([]byte(resp.Body), &body); err != nil {
			t.Fatal(err)
		}
		if body.Message == "" || !reflect.DeepEqual(body.Errors, []string{tc.message}) {
			t.Errorf("%s: expected %q, got %+v", name, tc.message, body)
		}
	}
	provider.AssertNothingSent()
}

func TestPricesAreCapped(t *testing.T) {
	client := newWeatherClient(t, nil)
	travelToAfternoon(t, client)
	fakeForecast(client, forecast(0))
	_, _, batch := seedTestMenuAndBatch(t, client.Context())
	plan := models.AgentActionPlan{BatchID: batch.ID, Status: models.PlanStatusPendingApproval}
	if err := model.Create(client.Context(), &plan); err != nil {
		t.Fatal(err)
	}

	client.PostJSON(simulatePath, map[string]any{
		"batch_id": batch.ID, "strategy_type": "MARKDOWN", "proposed_price": 1e307,
	}).AssertStatus(http.StatusUnprocessableEntity).AssertInvalid("proposed_price")
	client.PostJSON(fmt.Sprintf("/api/plans/%d/modify", plan.ID), map[string]any{
		"strategy_type": "MARKDOWN", "title": "Flash Sale", "proposed_price": 1e307,
	}).AssertStatus(http.StatusUnprocessableEntity).AssertInvalid("proposed_price")
}

func TestSimulatePricingAllowsHalfPrice(t *testing.T) {
	client := newWeatherClient(t, nil)
	travelToAfternoon(t, client)
	fakeForecast(client, forecast(0))
	_, beverage, batch := seedTestMenuAndBatch(t, client.Context())

	for strategy, price := range map[string]float64{"MARKDOWN": 16000, "BUNDLE": 28500} {
		got := simulate(t, client, map[string]any{
			"batch_id": batch.ID, "strategy_type": strategy, "proposed_price": price, "bundle_sku_id": beverage.ID,
		})
		if got.DiscountPct != 50 || !got.GuardrailPass || len(got.GuardrailErrors) != 0 {
			t.Errorf("%s: expected exactly 50%% to pass, got %+v", strategy, got)
		}
	}
}

func TestSimulatePricingReportsGuardrailMessages(t *testing.T) {
	client := newWeatherClient(t, nil)
	travelToAfternoon(t, client)
	fakeForecast(client, forecast(0))
	_, beverage, batch := seedTestMenuAndBatch(t, client.Context())

	for strategy, tc := range map[string]struct {
		price  float64
		errors []string
	}{
		"MARKDOWN": {3000, []string{
			"Diskon melebihi batas maksimal 50%.",
			"Harga akhir harus di atas packaging_cost (Rp 3000.00).",
		}},
		"BUNDLE": {5500, []string{
			"Diskon melebihi batas maksimal 50%.",
			"Harga akhir harus di atas packaging_cost (Rp 5500.00).",
		}},
	} {
		got := simulate(t, client, map[string]any{
			"batch_id": batch.ID, "strategy_type": strategy, "proposed_price": tc.price, "bundle_sku_id": beverage.ID,
		})
		if got.GuardrailPass || !reflect.DeepEqual(got.GuardrailErrors, tc.errors) {
			t.Errorf("%s: expected %v, got %+v", strategy, tc.errors, got)
		}
	}
}
