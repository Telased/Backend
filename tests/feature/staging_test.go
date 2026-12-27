package feature_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	"app/actions"
	"app/models"
)

const stagePath = "/api/plans/stage"

type stagingFixture struct {
	client   *laraveltest.Client
	now      time.Time
	pastry   models.MenuItem
	beverage models.MenuItem
	batch    models.InventoryBatch
}

type stagedPlan struct {
	ID               int64          `json:"id"`
	Status           string         `json:"status"`
	RevertAt         time.Time      `json:"revert_at"`
	WeatherSnapshot  map[string]any `json:"weather_snapshot"`
	VelocitySnapshot map[string]any `json:"velocity_snapshot"`
	ProposedOptions  []struct {
		StrategyType  string              `json:"strategy_type"`
		Title         string              `json:"title"`
		ProposedPrice float64             `json:"proposed_price"`
		PairedSKUID   *int64              `json:"paired_sku_id"`
		PromoMessage  string              `json:"promo_message"`
		Projection    *simulationResponse `json:"projection"`
	} `json:"proposed_options"`
}

func newStagingFixture(t *testing.T, weatherCode int) stagingFixture {
	t.Helper()
	return newStagingFixtureWith(t, weatherCode)
}

func newStagingFixtureWith(t *testing.T, weatherCode int, with ...laraveltest.Option) stagingFixture {
	t.Helper()
	client := newWeatherClient(t, nil, with...)
	now := travelToAfternoon(t, client)
	fakeForecast(client, forecast(weatherCode))
	pastry, beverage, batch := seedTestMenuAndBatch(t, client.Context())
	return stagingFixture{client: client, now: now, pastry: pastry, beverage: beverage, batch: batch}
}

func (f stagingFixture) bundle() map[string]any {
	return map[string]any{
		"strategy_type":  "BUNDLE",
		"title":          "Paket Hujan",
		"proposed_price": 45000,
		"paired_sku_id":  f.beverage.ID,
		"promo_message":  "Croissant dan kopi hangat!",
	}
}

func (f stagingFixture) markdown() map[string]any {
	return map[string]any{
		"strategy_type":  "MARKDOWN",
		"title":          "Flash Sale",
		"proposed_price": 24000,
	}
}

func (f stagingFixture) input(options ...map[string]any) map[string]any {
	return map[string]any{
		"batch_id":          f.batch.ID,
		"weather_snapshot":  map[string]any{"description": "SNOW"},
		"velocity_snapshot": map[string]any{"velocity_ratio": 0.01},
		"reasoning_summary": "Penjualan melambat saat hujan sore.",
		"proposed_options":  options,
	}
}

func (f stagingFixture) stage(t *testing.T, input map[string]any) stagedPlan {
	t.Helper()
	resp := f.client.PostJSON(stagePath, input).AssertStatus(http.StatusCreated)
	var body struct {
		Data stagedPlan `json:"data"`
	}
	if err := json.Unmarshal([]byte(resp.Body), &body); err != nil {
		t.Fatal(err)
	}
	return body.Data
}

func (f stagingFixture) assertRejected(t *testing.T, input map[string]any, want ...string) {
	t.Helper()
	resp := f.client.PostJSON(stagePath, input).AssertStatus(http.StatusUnprocessableEntity)
	var body struct {
		Message string   `json:"message"`
		Errors  []string `json:"errors"`
	}
	if err := json.Unmarshal([]byte(resp.Body), &body); err != nil {
		t.Error(err)
	}
	if body.Message == "" || !reflect.DeepEqual(body.Errors, want) {
		t.Errorf("expected errors %q, got %+v", want, body)
	}
	f.client.AssertDatabaseCount("agent_action_plans", 0)
	f.client.AssertDatabaseCount("execution_audit_logs", 0)
}

func with(option map[string]any, field string, value any) map[string]any {
	if value == nil {
		delete(option, field)
	} else {
		option[field] = value
	}
	return option
}

func TestStageRejectsBrokenOptions(t *testing.T) {
	f := newStagingFixture(t, 0)

	for name, tc := range map[string]struct {
		options []map[string]any
		errors  []string
	}{
		"one option": {
			[]map[string]any{f.markdown()},
			[]string{"Minimal 2 opsi harus diajukan."},
		},
		"too many options": {
			slices.Repeat([]map[string]any{with(f.markdown(), "proposed_price", nil)}, 6),
			[]string{"Maksimal 5 opsi boleh diajukan."},
		},
		"blank title": {
			[]map[string]any{with(f.bundle(), "title", nil), with(f.markdown(), "title", " \n")},
			[]string{"Opsi #1: title wajib diisi.", "Opsi #2: title wajib diisi."},
		},
		"no price": {
			[]map[string]any{f.bundle(), with(f.markdown(), "proposed_price", nil)},
			[]string{"Opsi #2: proposed_price wajib diisi dan harus lebih dari 0."},
		},
		"no strategy": {
			[]map[string]any{with(f.markdown(), "strategy_type", nil), f.markdown()},
			[]string{"Opsi #1: strategy_type harus BUNDLE atau MARKDOWN."},
		},
		"unknown strategy": {
			[]map[string]any{with(f.markdown(), "strategy_type", "GIVEAWAY"), f.markdown()},
			[]string{"Opsi #1: strategy_type harus BUNDLE atau MARKDOWN."},
		},
		"bundle without pair": {
			[]map[string]any{with(f.bundle(), "paired_sku_id", nil), f.markdown()},
			[]string{"Opsi #1: paired_sku_id wajib diisi untuk strategi BUNDLE."},
		},
		"bundle with itself": {
			[]map[string]any{with(f.bundle(), "paired_sku_id", f.pastry.ID), f.markdown()},
			[]string{"Opsi #1: paired_sku_id tidak boleh sama dengan produk batch ini."},
		},
		"bundle with unknown product": {
			[]map[string]any{with(f.bundle(), "paired_sku_id", -1), f.markdown()},
			[]string{"Opsi #1: paired_sku_id tidak ditemukan."},
		},
		"markdown at base price": {
			[]map[string]any{f.bundle(), with(f.markdown(), "proposed_price", 32000)},
			[]string{"Opsi #2: Harga harus di bawah harga dasar (Rp 32000.00)."},
		},
		"bundle above base price": {
			[]map[string]any{with(f.bundle(), "proposed_price", 1e307), f.markdown()},
			[]string{"Opsi #1: Harga harus di bawah harga dasar (Rp 57000.00)."},
		},
		"same markdown twice": {
			[]map[string]any{f.markdown(), with(with(with(f.markdown(), "strategy_type", " markdown "), "proposed_price", 24000.004), "paired_sku_id", f.beverage.ID)},
			[]string{"Opsi #2: identik dengan opsi #1 (strategi, harga, dan pasangan sama)."},
		},
		"same bundle twice": {
			[]map[string]any{f.bundle(), f.markdown(), with(f.bundle(), "title", "Paket Lain")},
			[]string{"Opsi #3: identik dengan opsi #1 (strategi, harga, dan pasangan sama)."},
		},
		"text too long": {
			[]map[string]any{f.bundle(), with(with(f.markdown(), "title", strings.Repeat("a", 151)), "promo_message", strings.Repeat("a", 501))},
			[]string{"Opsi #2: title maksimal 150 karakter.", "Opsi #2: promo_message maksimal 500 karakter."},
		},
		"several problems": {
			[]map[string]any{with(f.bundle(), "paired_sku_id", nil), with(f.markdown(), "proposed_price", 3000)},
			[]string{
				"Opsi #1: paired_sku_id wajib diisi untuk strategi BUNDLE.",
				"Opsi #2: Diskon melebihi batas maksimal 50%.",
				"Opsi #2: Harga akhir harus di atas packaging_cost (Rp 3000.00).",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f.assertRejected(t, f.input(tc.options...), tc.errors...)
		})
	}

	past := f.input(f.bundle(), f.markdown())
	past["revert_at"] = f.now.Add(-time.Minute)
	f.assertRejected(t, past, "revert_at harus setelah waktu sekarang.")
}

func TestSimulationAgreesWithStaging(t *testing.T) {
	f := newStagingFixture(t, 0)

	for name, tc := range map[string]struct {
		option map[string]any
		errors []string
	}{
		"valid markdown":          {f.markdown(), []string{}},
		"valid bundle":            {f.bundle(), []string{}},
		"markdown at half price":  {with(f.markdown(), "proposed_price", 16000), []string{}},
		"markdown over the cap":   {with(f.markdown(), "proposed_price", 15900), []string{"Diskon melebihi batas maksimal 50%."}},
		"bundle over the cap":     {with(f.bundle(), "proposed_price", 28400), []string{"Diskon melebihi batas maksimal 50%."}},
		"markdown at base":        {with(f.markdown(), "proposed_price", 32000), []string{"Harga harus di bawah harga dasar (Rp 32000.00)."}},
		"markdown rounds to base": {with(f.markdown(), "proposed_price", 31999.999), []string{"Harga harus di bawah harga dasar (Rp 32000.00)."}},
		"bundle above base":       {with(f.bundle(), "proposed_price", 60000), []string{"Harga harus di bawah harga dasar (Rp 57000.00)."}},
		"bundle with itself":      {with(f.bundle(), "paired_sku_id", f.pastry.ID), []string{"paired_sku_id tidak boleh sama dengan produk batch ini."}},
		"markdown at the floor": {with(f.markdown(), "proposed_price", 3000), []string{
			"Diskon melebihi batas maksimal 50%.",
			"Harga akhir harus di atas packaging_cost (Rp 3000.00).",
		}},
	} {
		t.Run(name, func(t *testing.T) {
			simulation := map[string]any{"batch_id": f.batch.ID}
			for _, field := range []string{"strategy_type", "proposed_price", "paired_sku_id"} {
				if value, ok := tc.option[field]; ok {
					simulation[field] = value
				}
			}
			got := simulate(t, f.client, simulation)
			if got.GuardrailPass != (len(tc.errors) == 0) || !reflect.DeepEqual(got.GuardrailErrors, tc.errors) {
				t.Errorf("simulate: expected %q, got pass %v with %q", tc.errors, got.GuardrailPass, got.GuardrailErrors)
			}

			input := f.stageInput(0)
			input.Options = []actions.PlanOption{bundleAt(44000, f.beverage.ID), stageOption(t, tc.option)}
			plan, err := actions.StagePlan(f.client.Context(), input)
			if len(tc.errors) == 0 {
				if err != nil {
					t.Fatalf("stage: expected the option to pass, got %v", err)
				}
				if err := model.Update(f.client.Context(), plan, db.Values{"status": models.PlanStatusRejected}); err != nil {
					t.Fatal(err)
				}
				return
			}
			want := make([]string, len(tc.errors))
			for i, message := range tc.errors {
				want[i] = "Opsi #2: " + message
			}
			guardrail, ok := errors.AsType[*actions.GuardrailError](err)
			if !ok || !reflect.DeepEqual(guardrail.Messages, want) {
				t.Errorf("stage: expected %q, got %v", want, err)
			}
		})
	}
}

func stageOption(t *testing.T, option map[string]any) actions.PlanOption {
	t.Helper()
	encoded, err := json.Marshal(option)
	if err != nil {
		t.Fatal(err)
	}
	var decoded actions.PlanOption
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

func TestStageRejectsUnsellableBatches(t *testing.T) {
	f := newStagingFixture(t, 0)

	for name, tc := range map[string]struct {
		now    time.Time
		values db.Values
		err    string
	}{
		"cleared":  {f.now, db.Values{"status": models.StatusCleared}, "Batch tidak aktif (status: cleared)."},
		"expired":  {f.now, db.Values{"expires_at": f.now.Add(-time.Hour)}, "Batch sudah kedaluwarsa."},
		"sold out": {f.now, db.Values{"remaining_qty": 0}, "Stok batch sudah habis."},
	} {
		t.Run(name, func(t *testing.T) {
			f.client.TravelTo(tc.now)
			values := db.Values{"status": models.StatusActive, "remaining_qty": 14, "expires_at": f.now.Add(8 * time.Hour)}
			for column, value := range tc.values {
				values[column] = value
			}
			if err := model.Update(f.client.Context(), &f.batch, values); err != nil {
				t.Fatal(err)
			}
			f.assertRejected(t, f.input(f.bundle(), f.markdown()), tc.err)

			resp := f.client.PostJSON(simulatePath, map[string]any{"batch_id": f.batch.ID, "strategy_type": "MARKDOWN", "proposed_price": 24000}).
				AssertStatus(http.StatusUnprocessableEntity)
			var body struct {
				Errors []string `json:"errors"`
			}
			if err := json.Unmarshal([]byte(resp.Body), &body); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(body.Errors, []string{tc.err}) {
				t.Errorf("simulate: expected %q, got %q", tc.err, body.Errors)
			}
		})
	}
}

func TestPlansStagedAfterClosingRunUntilTheNextClosing(t *testing.T) {
	f := newStagingFixture(t, 65)
	closing := f.now.Add(6 * time.Hour)
	f.update(t, &f.batch, db.Values{"expires_at": closing.Add(12 * time.Hour)})

	for _, now := range []time.Time{closing, closing.Add(time.Hour)} {
		f.client.TravelTo(now)
		f.client.PostJSON(simulatePath, map[string]any{"batch_id": f.batch.ID, "strategy_type": "MARKDOWN", "proposed_price": 24000}).AssertOK()

		plan := f.stage(t, f.input(f.markdown(), f.bundle()))
		if tomorrow := closing.AddDate(0, 0, 1); !plan.RevertAt.Equal(tomorrow) {
			t.Errorf("expected a plan staged at %v to end at %v, got %v", now, tomorrow, plan.RevertAt)
		}
		if now.Equal(closing) {
			f.client.PostJSON(fmt.Sprintf("/api/plans/%d/reject", plan.ID), nil).AssertOK()
			continue
		}
		f.client.PostJSON(f.decisions(plan.ID)[0].path, nil).AssertOK()
		f.client.AssertDatabaseHas("menu_items", db.Values{"id": f.pastry.ID, "active_price": 24000})
	}
}

func TestStageHoldsFullPriceWhenSellingWell(t *testing.T) {
	f := newStagingFixture(t, 0)
	recordSale(t, f.client, f.pastry.ID, 12, f.now.AddDate(0, 0, -7).Add(-time.Hour))
	recordSale(t, f.client, f.pastry.ID, 12, f.now.Add(-time.Hour))

	f.assertRejected(t, f.input(f.bundle(), f.markdown()),
		"Produk masih laku dan stok diproyeksikan habis dengan harga normal: wajib Hold Full Price.")
}

func TestStageRecomputesWhatClientsSend(t *testing.T) {
	f := newStagingFixture(t, 65)
	recordSale(t, f.client, f.pastry.ID, 3, f.now.AddDate(0, 0, -7).Add(-time.Hour))
	recordSale(t, f.client, f.pastry.ID, 3, f.now.Add(-time.Hour))

	bundle := with(f.bundle(), "projection", map[string]any{"net_margin_recovery_rp": 999999999})
	bundle["discount_code"] = "GRATIS"
	input := f.input(bundle, f.markdown())
	input["revert_at"] = f.now.Add(8 * time.Hour)
	plan := f.stage(t, input)

	if plan.Status != "pending_approval" || len(plan.ProposedOptions) != 2 {
		t.Fatalf("expected two options awaiting approval, got %+v", plan)
	}
	if closing := f.now.Add(6 * time.Hour); !plan.RevertAt.Equal(closing) {
		t.Errorf("expected revert_at to be capped at %v, got %v", closing, plan.RevertAt)
	}
	if plan.WeatherSnapshot["description"] != "HEAVY_RAIN" || plan.WeatherSnapshot["traffic_multiplier"] != 0.55 {
		t.Errorf("expected the observed weather, got %v", plan.WeatherSnapshot)
	}
	if plan.VelocitySnapshot["velocity_ratio"] != 1.0 || plan.VelocitySnapshot["today_units_sold"] != 3.0 {
		t.Errorf("expected the measured velocity, got %v", plan.VelocitySnapshot)
	}
	for i, want := range []struct{ price, recovery float64 }{{45000, 351000}, {24000, 176000}} {
		projection := plan.ProposedOptions[i].Projection
		if projection == nil || projection.BatchID != f.batch.ID || projection.OrganicUnits != 2 ||
			projection.ProposedPriceRp != want.price || projection.NetMarginRecoveryRp != want.recovery {
			t.Errorf("option %d: expected a recovery of %v at %v, got %+v", i, want.recovery, want.price, projection)
		}
	}

	stored, err := model.Find[models.AgentActionPlan](f.client.Context(), plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := stored.ProposedOptions.V[0]["discount_code"]; ok {
		t.Error("expected unknown option keys to be dropped")
	}

	log, err := model.Query[models.ExecutionAuditLog]().WhereEq("plan_id", plan.ID).First(f.client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if log.ActorType != models.ActorAgent || log.ActionName != "stage_action_plan" ||
		!reflect.DeepEqual(log.ToolInput.V["proposed_options"], anySlice(stored.ProposedOptions.V)) {
		t.Errorf("expected the stored options in the audit log, got %+v", log)
	}
}

func TestStageStoresCleanedInput(t *testing.T) {
	f := newStagingFixture(t, 0)
	markdown := with(with(f.markdown(), "strategy_type", " markdown "), "proposed_price", 24000.004)
	input := f.input(f.bundle(), with(markdown, "paired_sku_id", f.beverage.ID))
	revertAt := f.now.Add(3 * time.Hour)
	input["revert_at"] = revertAt

	plan := f.client.Find[models.AgentActionPlan](f.stage(t, input).ID)
	if plan.RevertAt == nil || !plan.RevertAt.Equal(revertAt) {
		t.Errorf("expected revert_at %v, got %v", revertAt, plan.RevertAt)
	}
	if plan.ReasoningSummary == nil || *plan.ReasoningSummary != input["reasoning_summary"] {
		t.Errorf("expected the reasoning to be saved, got %v", plan.ReasoningSummary)
	}
	option := plan.ProposedOptions.V[1]
	if option["strategy_type"] != "MARKDOWN" || option["proposed_price"] != 24000.0 {
		t.Errorf("expected a markdown at 24000, got %v", option)
	}
	if pair, ok := option["paired_sku_id"]; ok {
		t.Errorf("expected the markdown's pair to be dropped, got %v", pair)
	}
}

func anySlice(options []map[string]any) []any {
	values := make([]any, len(options))
	for i, option := range options {
		values[i] = option
	}
	return values
}

func TestStagedBundleExecutesOnApproval(t *testing.T) {
	f := newStagingFixture(t, 65)
	plan := f.stage(t, f.input(f.bundle(), f.markdown()))

	f.client.PostJSON(fmt.Sprintf("/api/plans/%d/approve", plan.ID), map[string]any{"selected_option_index": 0}).AssertOK()

	promo, err := model.Query[models.ActivePromotion]().WhereEq("plan_id", plan.ID).First(f.client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if promo.PromoType != models.PromoTypeBundle || promo.Title != "Paket Hujan" || promo.PrimarySKUID != f.pastry.ID ||
		promo.PairedSKUID == nil || *promo.PairedSKUID != f.beverage.ID {
		t.Errorf("expected the croissant and coffee bundle, got %+v", promo)
	}
	if promo.OriginalPrice.Float64() != 57000 || promo.PromoPrice.Float64() != 45000 {
		t.Errorf("expected 57000 to become 45000, got %v and %v", promo.OriginalPrice, promo.PromoPrice)
	}
	f.client.AssertDatabaseHas("menu_items", db.Values{"id": f.pastry.ID, "active_price": 32000})

	webhook, err := model.Query[models.ExecutionAuditLog]().
		WhereEq("plan_id", plan.ID).
		WhereEq("action_name", "dispatch_promo_webhook").
		First(f.client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if webhook.ToolOutput.V["message_body"] != "Croissant dan kopi hangat!" {
		t.Errorf("expected the staged promo message, got %v", webhook.ToolOutput.V)
	}
}

func TestModifyStageGuardrails(t *testing.T) {
	f := newStagingFixture(t, 65)
	plan := f.stage(t, f.input(f.bundle(), f.markdown()))

	for name, tc := range map[string]struct {
		change map[string]any
		err    string
	}{
		"bundle with itself":  {with(f.bundle(), "paired_sku_id", f.pastry.ID), "paired_sku_id tidak boleh sama dengan produk batch ini."},
		"bundle at base":      {with(f.bundle(), "proposed_price", 57000), "Harga harus di bawah harga dasar (Rp 57000.00)."},
		"markdown above base": {with(f.markdown(), "proposed_price", 40000), "Harga harus di bawah harga dasar (Rp 32000.00)."},
	} {
		t.Run(name, func(t *testing.T) {
			resp := f.client.PostJSON(fmt.Sprintf("/api/plans/%d/modify", plan.ID), tc.change).
				AssertStatus(http.StatusUnprocessableEntity)
			var body struct {
				Errors []string `json:"errors"`
			}
			if err := json.Unmarshal([]byte(resp.Body), &body); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(body.Errors, []string{tc.err}) {
				t.Errorf("expected %q, got %q", tc.err, body.Errors)
			}
			f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": plan.ID, "status": "pending_approval"})
		})
	}
}

func (f stagingFixture) analyzingPlan(t *testing.T) models.AgentActionPlan {
	t.Helper()
	plan := models.AgentActionPlan{BatchID: f.batch.ID, Status: models.PlanStatusAnalyzing}
	if err := model.Create(f.client.Context(), &plan); err != nil {
		t.Fatal(err)
	}
	return plan
}

func (f stagingFixture) stageInput(planID int64) actions.StageInput {
	return actions.StageInput{
		PlanID:    planID,
		BatchID:   f.batch.ID,
		Reasoning: "Hujan lebat menurunkan pengunjung.",
		Options:   []actions.PlanOption{bundleAt(45000, f.beverage.ID), markdownAt(24000)},
		Demand:    actions.Demand{OrganicUnits: 2},
	}
}

func TestStagePlanMovesAnalyzingPlanOnce(t *testing.T) {
	f := newStagingFixture(t, 0)
	analyzing := f.analyzingPlan(t)
	if err := model.Update(f.client.Context(), &f.batch, db.Values{"remaining_qty": 5}); err != nil {
		t.Fatal(err)
	}

	input := f.stageInput(analyzing.ID)
	input.Options[0].Projection = &actions.Projection{NetMarginRecoveryRp: 999999999}
	plan, err := actions.StagePlan(f.client.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if plan.ID != analyzing.ID || plan.Status != models.PlanStatusPendingApproval {
		t.Fatalf("expected plan %d to await approval, got %+v", analyzing.ID, plan)
	}
	if input.Options[0].Projection.NetMarginRecoveryRp != 999999999 {
		t.Error("expected the caller's options to stay untouched")
	}

	projection := plan.ProposedOptions.V[0]["projection"].(map[string]any)
	if projection["projected_units_cleared"] != 4.0 || projection["projected_waste_units"] != 1.0 {
		t.Errorf("expected a projection of the 5 units left, got %v", projection)
	}
	log, err := model.Query[models.ExecutionAuditLog]().WhereEq("plan_id", plan.ID).First(f.client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if log.BeforeState == nil || log.BeforeState.V["status"] != "analyzing" || log.AfterState.V["status"] != "pending_approval" {
		t.Errorf("expected the status change in the audit log, got %+v", log)
	}

	if _, err := actions.StagePlan(f.client.Context(), input); !errors.Is(err, actions.ErrPlanNotAnalyzing) {
		t.Errorf("expected ErrPlanNotAnalyzing, got %v", err)
	}
	f.client.AssertDatabaseCount("agent_action_plans", 1)
	f.client.AssertDatabaseCount("execution_audit_logs", 1)
}

func TestStagePlanLeavesPlanAnalyzingOnRejection(t *testing.T) {
	f := newStagingFixture(t, 0)
	plan := f.analyzingPlan(t)

	input := f.stageInput(plan.ID)
	input.Options[1].ProposedPrice = 12800
	_, err := actions.StagePlan(f.client.Context(), input)
	guardrail, ok := errors.AsType[*actions.GuardrailError](err)
	if !ok || !reflect.DeepEqual(guardrail.Messages, []string{"Opsi #2: Diskon melebihi batas maksimal 50%."}) {
		t.Fatalf("expected the discount guardrail, got %v", err)
	}
	if !strings.Contains(err.Error(), guardrail.Messages[0]) {
		t.Errorf("expected the problems in the error text, got %q", err)
	}

	if err := model.Update(f.client.Context(), &f.batch, db.Values{"status": models.StatusCleared}); err != nil {
		t.Fatal(err)
	}
	if _, err := actions.StagePlan(f.client.Context(), f.stageInput(plan.ID)); err == nil {
		t.Error("expected the batch's current status to be checked")
	}

	f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": plan.ID, "status": "analyzing"})
	f.client.AssertDatabaseCount("execution_audit_logs", 0)
}

func TestStagePlanLimitsOptionsBeforeLocking(t *testing.T) {
	f := newStagingFixture(t, 0)

	input := f.stageInput(0)
	input.Options = []actions.PlanOption{markdownAt(24000), markdownAt(25000), markdownAt(26000), markdownAt(27000), markdownAt(28000)}
	if _, err := actions.StagePlan(f.client.Context(), input); err != nil {
		t.Errorf("expected five options to be accepted, got %v", err)
	}

	input.Options = append(input.Options, markdownAt(29000))
	input.BatchID = -1
	_, err := actions.StagePlan(f.client.Context(), input)
	guardrail, ok := errors.AsType[*actions.GuardrailError](err)
	if want := []string{"Maksimal 5 opsi boleh diajukan."}; !ok || !reflect.DeepEqual(guardrail.Messages, want) {
		t.Errorf("expected %q before the batch is read, got %v", want, err)
	}
}

func TestStagePlanAcceptsSamePriceBundlesWithDifferentPartners(t *testing.T) {
	f := newStagingFixture(t, 0)
	other := models.MenuItem{
		SKUCode: "BEV-OTHER", Name: "Iced Latte", Category: models.CategoryBeverages,
		BasePrice: f.beverage.BasePrice, ActivePrice: f.beverage.ActivePrice, UnitCOGS: f.beverage.UnitCOGS,
	}
	if err := model.Create(f.client.Context(), &other); err != nil {
		t.Fatal(err)
	}

	input := f.stageInput(0)
	input.Options = []actions.PlanOption{bundleAt(45000, f.beverage.ID), bundleAt(45000, other.ID)}
	plan, err := actions.StagePlan(f.client.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []int64{f.beverage.ID, other.ID} {
		if got := plan.ProposedOptions.V[i]["paired_sku_id"]; got != float64(want) {
			t.Errorf("option %d: expected the partner %d, got %v", i+1, want, got)
		}
	}
}

func TestStagePlanRejectsPlanOfAnotherBatch(t *testing.T) {
	f := newStagingFixture(t, 0)
	plan := f.analyzingPlan(t)
	other := models.InventoryBatch{
		SKUID: f.pastry.ID, InitialQty: 5, RemainingQty: 5, UnitCogs: f.batch.UnitCogs,
		BakedAt: f.now, ExpiresAt: f.now.Add(time.Hour), Status: models.StatusActive,
	}
	if err := model.Create(f.client.Context(), &other); err != nil {
		t.Fatal(err)
	}

	input := f.stageInput(plan.ID)
	input.BatchID = other.ID
	if _, err := actions.StagePlan(f.client.Context(), input); err == nil {
		t.Fatal("expected an error")
	}
	f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": plan.ID, "status": "analyzing"})
}

func TestGuardrailsReportNaNPrice(t *testing.T) {
	f := newStagingFixture(t, 0)

	input := f.stageInput(0)
	input.Options[1].ProposedPrice = math.NaN()
	_, err := actions.StagePlan(f.client.Context(), input)
	guardrail, ok := errors.AsType[*actions.GuardrailError](err)
	if want := []string{"Opsi #2: proposed_price wajib diisi dan harus lebih dari 0."}; !ok || !reflect.DeepEqual(guardrail.Messages, want) {
		t.Errorf("expected %q, got %v", want, err)
	}
}

func TestPlanStatusesCanBeStored(t *testing.T) {
	f := newStagingFixture(t, 0)

	unset := models.AgentActionPlan{BatchID: f.batch.ID}
	if err := model.Create(f.client.Context(), &unset); err != nil {
		t.Fatal(err)
	}
	if unset.Status != models.PlanStatusAnalyzing {
		t.Errorf("expected plans to start as analyzing, got %q", unset.Status)
	}

	for _, status := range []models.StatusAction{
		"analyzing", "pending_approval", "approved", "modified_and_approved", "rejected", "executed", "rolled_back",
		models.PlanStatusNoAction, models.PlanStatusFailed,
	} {
		plan := models.AgentActionPlan{BatchID: f.batch.ID, Status: status}
		if err := model.Create(f.client.Context(), &plan); err != nil {
			t.Errorf("%s: %v", status, err)
			continue
		}
		f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": plan.ID, "status": string(status)})
	}
}
