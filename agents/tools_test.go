package agents_test

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"go.laravel.com/ai"
	"go.laravel.com/aitest"
	"go.laravel.com/db"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/numeric"

	"app/actions"
	"app/agents"
	"app/models"
	"app/services"
	"app/tests"
	"app/weather"
)

const genericFailure = "Tool gagal karena masalah internal. Coba lagi atau lanjutkan dengan data yang ada."

type fixture struct {
	t        *testing.T
	client   *laraveltest.Client
	fake     *aitest.Fake
	now      time.Time
	pastry   models.MenuItem
	beverage models.MenuItem
	batch    models.InventoryBatch
	plan     models.AgentActionPlan
}

type toolResult struct {
	Output map[string]any
	Error  string
}

func newFixture(t *testing.T, with ...laraveltest.Option) fixture {
	t.Helper()
	client := tests.New(t, with...)
	httpclienttest.New(client).PreventStrayRequests()
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatal(err)
	}
	f := fixture{
		t:      t,
		client: client,
		fake:   aitest.New(client).PreventStrayPrompts(),
		now:    time.Date(2026, time.December, 25, 15, 0, 0, 0, loc),
	}
	client.TravelTo(f.now)
	if err := weather.SetMode(client.Context(), weather.ModeHeavyRain); err != nil {
		t.Fatal(err)
	}

	f.pastry = models.MenuItem{
		SKUCode: "PST-TEST", Name: "Almond Croissant", Category: models.CategoryPastry,
		BasePrice: numeric.FromInt(32000), ActivePrice: numeric.FromInt(32000),
		UnitCOGS: numeric.FromInt(14000), PackagingCost: numeric.FromInt(3000), IsPerishable: true,
	}
	create(f, &f.pastry)
	f.beverage = models.MenuItem{
		SKUCode: "BEV-TEST", Name: "Iced Americano", Category: models.CategoryBeverages,
		BasePrice: numeric.FromInt(25000), ActivePrice: numeric.FromInt(25000),
		UnitCOGS: numeric.FromInt(6000), PackagingCost: numeric.FromInt(2500),
	}
	create(f, &f.beverage)
	f.batch = models.InventoryBatch{
		SKUID: f.pastry.ID, InitialQty: 24, RemainingQty: 14, UnitCogs: numeric.FromInt(14000),
		BakedAt: f.now.Add(-8 * time.Hour), ExpiresAt: f.now.Add(4 * time.Hour), Status: models.StatusActive,
	}
	create(f, &f.batch)
	f.plan = models.AgentActionPlan{BatchID: f.batch.ID, Status: models.PlanStatusAnalyzing}
	create(f, &f.plan)
	return f
}

func create[M any](f fixture, record *M) {
	f.t.Helper()
	if err := model.Create(f.client.Context(), record); err != nil {
		f.t.Fatal(err)
	}
}

func (f fixture) sell(qty int64, soldAt time.Time) {
	f.t.Helper()
	create(f, &models.PosTransaction{SKUID: f.pastry.ID, QTY: qty, UnitPriceSold: numeric.FromInt(32000), SoldAt: soldAt})
}

func (f fixture) call(tool string, args map[string]any) toolResult {
	f.t.Helper()
	return f.callOn(f.plan.ID, f.batch.ID, tool, args)
}

func (f fixture) callOn(planID, batchID int64, tool string, args map[string]any) toolResult {
	f.t.Helper()
	f.fake.Respond(aitest.Call(tool, args), aitest.Text("Selesai."))
	res, err := ai.Agent("tool-test").
		Tools(agents.ClearanceTools(planID, batchID)...).
		Prompt("Analisis batch ini.").
		Run(f.client.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	if len(res.ToolResults) != 1 {
		f.t.Fatalf("expected one tool result, got %+v", res.ToolResults)
	}

	var output map[string]any
	if err := json.Unmarshal(res.ToolResults[0].Output, &output); err != nil {
		f.t.Fatal(err)
	}
	if !res.ToolResults[0].IsError {
		return toolResult{Output: output}
	}
	message, _ := output["error"].(string)
	return toolResult{Error: message}
}

func (f fixture) logs() []models.ExecutionAuditLog {
	f.t.Helper()
	logs, err := model.Query[models.ExecutionAuditLog]().OrderBy("id").Get(f.client.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	return logs
}

// assertLogged checks the newest of want audit logs.
func (f fixture) assertLogged(want int, action string, output map[string]any) models.ExecutionAuditLog {
	f.t.Helper()
	logs := f.logs()
	if len(logs) != want {
		f.t.Fatalf("expected %d audit logs, got %d", want, len(logs))
	}
	log := logs[want-1]
	if log.PlanID == nil || *log.PlanID != f.plan.ID || log.ActorType != models.ActorAgent || log.ActionName != action {
		f.t.Errorf("expected %s by the agent on plan %d, got %+v", action, f.plan.ID, log)
	}
	if log.ToolInput == nil || log.ToolOutput == nil {
		f.t.Fatalf("expected the input and output, got %+v", log)
	}
	if output != nil && !reflect.DeepEqual(log.ToolOutput.V, output) {
		f.t.Errorf("expected output %v, got %v", output, log.ToolOutput.V)
	}
	return log
}

func (f fixture) assertFailed(got toolResult, want string, logCount int, action string) {
	f.t.Helper()
	if got.Error != want {
		f.t.Errorf("expected the error %q, got %+v", want, got)
	}
	f.assertLogged(logCount, action, map[string]any{"error": want})
}

func (f fixture) stageInput(markdownPrice float64) map[string]any {
	return map[string]any{
		"reasoning_summary": "Hujan lebat menurunkan pengunjung.",
		"options": []map[string]any{
			{"strategy_type": "BUNDLE", "title": "Paket Hujan", "proposed_price": 45000, "paired_sku_id": f.beverage.ID, "promo_message": "Croissant dan kopi!"},
			{"strategy_type": "MARKDOWN", "title": "Flash Sale", "proposed_price": markdownPrice},
		},
	}
}

func TestAgentToolList(t *testing.T) {
	var names []string
	for _, tool := range agents.ClearanceTools(1, 1) {
		spec := tool.Spec()
		names = append(names, spec.Name)

		schema, err := json.Marshal(spec.Schema.Raw)
		if err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{`"batch_id"`, `"plan_id"`, `"projection"`} {
			if strings.Contains(string(schema), field) {
				t.Errorf("%s: expected no %s input, got %s", spec.Name, field, schema)
			}
		}
	}
	want := []string{
		"get_expiring_batches", "get_sales_velocity", "get_weather_context", "get_high_margin_pairings",
		"simulate_pricing_plan", "stage_action_plan", "hold_full_price",
	}
	if !slices.Equal(names, want) {
		t.Errorf("expected %q, got %q", want, names)
	}
}

func TestAgentToolSimulatesItsBatch(t *testing.T) {
	f := newFixture(t)
	f.sell(3, f.now.AddDate(0, 0, -7).Add(-time.Hour))
	f.sell(3, f.now.Add(-time.Hour))

	got := f.call("simulate_pricing_plan", map[string]any{"strategy_type": " bundle ", "proposed_price": 45000, "paired_sku_id": f.beverage.ID})
	if got.Output["projected_units_cleared"] != 11.0 || got.Output["net_margin_recovery_rp"] != 351000.0 || got.Output["hold_required"] != false {
		t.Errorf("expected the projection of 14 croissants, got %+v", got)
	}
	log := f.assertLogged(1, "simulate_pricing_plan", got.Output)
	wantInput := map[string]any{"strategy_type": " bundle ", "proposed_price": 45000.0, "paired_sku_id": float64(f.beverage.ID)}
	if !reflect.DeepEqual(log.ToolInput.V, wantInput) {
		t.Errorf("expected the input %v, got %v", wantInput, log.ToolInput.V)
	}
}

func TestAgentToolSimulationRejections(t *testing.T) {
	f := newFixture(t)
	for i, tc := range []struct {
		args map[string]any
		err  string
	}{
		{map[string]any{"strategy_type": "MARKDOWN", "proposed_price": 3000}, "Diskon melebihi batas maksimal 50%. Harga akhir harus di atas packaging_cost (Rp 3000.00)."},
		{map[string]any{"strategy_type": "MARKDOWN", "proposed_price": 1e307}, "Harga harus di bawah harga dasar (Rp 32000.00)."},
		{map[string]any{"strategy_type": "MARKDOWN", "proposed_price": -1}, "proposed_price wajib diisi dan harus lebih dari 0."},
		{map[string]any{"strategy_type": "GIVEAWAY", "proposed_price": 24000}, "strategy_type harus BUNDLE atau MARKDOWN."},
		{map[string]any{"strategy_type": "BUNDLE", "proposed_price": 45000}, "paired_sku_id wajib diisi untuk strategi BUNDLE."},
		{map[string]any{"strategy_type": "BUNDLE", "proposed_price": 45000, "paired_sku_id": -1}, "paired_sku_id tidak ditemukan."},
	} {
		f.assertFailed(f.call("simulate_pricing_plan", tc.args), tc.err, i+1, "simulate_pricing_plan")
	}

	f.client.TravelTo(f.now.Add(7 * time.Hour))
	f.assertFailed(f.call("simulate_pricing_plan", map[string]any{"strategy_type": "MARKDOWN", "proposed_price": 24000}),
		"Batch sudah kedaluwarsa. Toko sudah tutup (pukul 21:00 WIB).", 7, "simulate_pricing_plan")
}

func TestAgentToolStagesOnce(t *testing.T) {
	f := newFixture(t)

	f.assertFailed(f.call("stage_action_plan", f.stageInput(12800)), "Opsi #2: Diskon melebihi batas maksimal 50%.", 1, "stage_action_plan")
	blank := f.stageInput(24000)
	blank["reasoning_summary"] = " "
	f.assertFailed(f.call("stage_action_plan", blank), "reasoning_summary wajib diisi.", 2, "stage_action_plan")
	f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": f.plan.ID, "status": "analyzing"})

	got := f.call("stage_action_plan", f.stageInput(24000))
	if got.Output["status"] != "pending_approval" {
		t.Errorf("expected the plan to be staged, got %+v", got)
	}
	f.assertLogged(3, "stage_action_plan", nil)
	plan := f.client.Find[models.AgentActionPlan](f.plan.ID)
	bundle := plan.ProposedOptions.V[0]
	if bundle["title"] != "Paket Hujan" || bundle["promo_message"] != "Croissant dan kopi!" || plan.ProposedOptions.V[1]["title"] != "Flash Sale" {
		t.Errorf("expected the titles and message to be saved, got %v", plan.ProposedOptions.V)
	}
	if plan.WeatherSnapshot.V["description"] != "HEAVY_RAIN" || plan.VelocitySnapshot.V["sku_id"] != float64(f.pastry.ID) {
		t.Errorf("expected measured snapshots, got %v and %v", plan.WeatherSnapshot.V, plan.VelocitySnapshot.V)
	}

	decided := actions.ErrPlanNotAnalyzing.Error()
	f.assertFailed(f.call("stage_action_plan", f.stageInput(24000)), decided, 4, "stage_action_plan")
	f.assertFailed(f.call("hold_full_price", map[string]any{"reasoning_summary": "Laku."}), decided, 5, "hold_full_price")
	f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": f.plan.ID, "status": "pending_approval"})
	f.client.AssertDatabaseCount("agent_action_plans", 1)
}

func TestAgentToolCannotStageFastMovers(t *testing.T) {
	f := newFixture(t)
	if err := weather.SetMode(f.client.Context(), weather.ModeSunny); err != nil {
		t.Fatal(err)
	}
	f.sell(12, f.now.AddDate(0, 0, -7).Add(-time.Hour))
	f.sell(12, f.now.Add(-time.Hour))

	if got := f.call("simulate_pricing_plan", map[string]any{"strategy_type": "MARKDOWN", "proposed_price": 24000}); got.Output["hold_required"] != true {
		t.Errorf("expected a required hold, got %+v", got)
	}
	f.assertFailed(f.call("stage_action_plan", f.stageInput(24000)),
		"Produk masih laku dan stok diproyeksikan habis dengan harga normal: wajib Hold Full Price.", 2, "stage_action_plan")
}

func TestAgentToolHoldsOnce(t *testing.T) {
	f := newFixture(t)

	f.assertFailed(f.call("hold_full_price", map[string]any{"reasoning_summary": ""}), "reasoning_summary wajib diisi.", 1, "hold_full_price")

	got := f.call("hold_full_price", map[string]any{"reasoning_summary": "Croissant masih laku."})
	if got.Output["status"] != "no_action" {
		t.Errorf("expected a hold, got %+v", got)
	}
	log := f.assertLogged(2, "hold_full_price", nil)
	if log.BeforeState.V["status"] != "analyzing" || log.AfterState.V["status"] != "no_action" {
		t.Errorf("expected the status change, got %+v", log)
	}

	plan := f.client.Find[models.AgentActionPlan](f.plan.ID)
	if plan.Status != models.PlanStatusNoAction || plan.ReasoningSummary == nil || *plan.ReasoningSummary != "Croissant masih laku." ||
		plan.WeatherSnapshot.V["description"] != "HEAVY_RAIN" || plan.VelocitySnapshot.V["sku_id"] != float64(f.pastry.ID) {
		t.Errorf("expected the reasoning and snapshots, got %+v", plan)
	}
	f.client.AssertDatabaseHas("menu_items", db.Values{"id": f.pastry.ID, "active_price": 32000})

	decided := actions.ErrPlanNotAnalyzing.Error()
	f.assertFailed(f.call("hold_full_price", map[string]any{"reasoning_summary": "Lagi."}), decided, 3, "hold_full_price")
	f.assertFailed(f.call("stage_action_plan", f.stageInput(24000)), decided, 4, "stage_action_plan")
}

func TestAgentToolReasoningLimit(t *testing.T) {
	f := newFixture(t)
	tooLong := strings.Repeat("é", 1001)
	stage := f.stageInput(24000)
	stage["reasoning_summary"] = tooLong

	const want = "reasoning_summary maksimal 1000 karakter."
	f.assertFailed(f.call("stage_action_plan", stage), want, 1, "stage_action_plan")
	f.assertFailed(f.call("hold_full_price", map[string]any{"reasoning_summary": tooLong}), want, 2, "hold_full_price")

	stage["reasoning_summary"] = tooLong[len("é"):]
	if got := f.call("stage_action_plan", stage); got.Output["status"] != "pending_approval" {
		t.Errorf("expected 1000 characters to be accepted, got %+v", got)
	}
}

func TestAgentToolHoldsUnsellableBatches(t *testing.T) {
	f := newFixture(t)
	if err := model.Update(f.client.Context(), &f.batch, db.Values{"remaining_qty": 0}); err != nil {
		t.Fatal(err)
	}
	f.client.TravelTo(f.now.Add(7 * time.Hour))

	f.assertFailed(f.call("simulate_pricing_plan", map[string]any{"strategy_type": "MARKDOWN", "proposed_price": 24000}),
		"Batch sudah kedaluwarsa. Toko sudah tutup (pukul 21:00 WIB). Stok batch sudah habis.", 1, "simulate_pricing_plan")
	if got := f.call("hold_full_price", map[string]any{"reasoning_summary": "Stok habis dan toko tutup."}); got.Output["status"] != "no_action" {
		t.Errorf("expected a hold, got %+v", got)
	}
}

func TestAgentToolReads(t *testing.T) {
	f := newFixture(t)
	f.sell(6, f.now.Add(-5*time.Hour))
	other := models.InventoryBatch{
		SKUID: f.pastry.ID, InitialQty: 5, RemainingQty: 5, UnitCogs: numeric.FromInt(14000),
		BakedAt: f.now, ExpiresAt: f.now.Add(5 * time.Hour), Status: models.StatusActive,
	}
	create(f, &other)

	for i, tc := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"get_expiring_batches", map[string]any{}, `{"analyzed_batch":ANALYZED,"other_batches":[{"batch_id":OTHER,"sku_id":PASTRY,"name":"Almond Croissant","remaining_qty":5,
			"base_price_rp":32000,"packaging_cost_rp":3000,"cogs_at_risk_rp":70000,"hours_left":5}]}`},
		{"get_expiring_batches", map[string]any{"hours_ahead": 3}, `{"analyzed_batch":ANALYZED,"other_batches":[]}`},
		{"get_sales_velocity", map[string]any{"sku_id": f.pastry.ID}, `{"sku_id":PASTRY,"lookback_hours":3,"today_units_sold":0,
			"current_hourly_rate":0,"historical_avg_rate":0,"velocity_ratio":1,"sample_days":0}`},
		{"get_sales_velocity", map[string]any{"sku_id": f.pastry.ID, "lookback_hours": 12}, `{"sku_id":PASTRY,"lookback_hours":12,"today_units_sold":6,
			"current_hourly_rate":0.5,"historical_avg_rate":0,"velocity_ratio":1,"sample_days":0}`},
		{"get_weather_context", map[string]any{}, `{"description":"HEAVY_RAIN","precipitation_mm":12,"temp_c":24,"traffic_multiplier":0.55,"weather_status":"OK"}`},
		{"get_high_margin_pairings", map[string]any{"category": " Beverages "}, `{"pairings":[{"sku_id":BEVERAGE,"name":"Iced Americano","base_price_rp":25000,"gross_margin_pct":76}]}`},
		{"get_high_margin_pairings", map[string]any{"category": "beverages", "min_margin_pct": 80}, `{"pairings":[]}`},
		{"get_high_margin_pairings", map[string]any{"category": "pastry", "min_margin_pct": 0}, `{"pairings":[]}`},
	} {
		got := f.call(tc.tool, tc.args)
		ids := strings.NewReplacer("ANALYZED", analyzed, "OTHER", jsonOf(other.ID), "BATCH", jsonOf(f.batch.ID), "PASTRY", jsonOf(f.pastry.ID), "BEVERAGE", jsonOf(f.beverage.ID))
		var want map[string]any
		if err := json.Unmarshal([]byte(ids.Replace(ids.Replace(tc.want))), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got.Output, want) {
			t.Errorf("%s %v: expected %v, got %+v", tc.tool, tc.args, want, got)
		}
		f.assertLogged(i+1, tc.tool, want)
	}
}

const analyzed = `{"batch_id":BATCH,"sku_id":PASTRY,"name":"Almond Croissant","remaining_qty":14,"base_price_rp":32000,
	"packaging_cost_rp":3000,"expires_at":"2026-12-25T19:00:00+07:00","hours_left":4,"status":"active"}`

func TestAgentToolAlwaysShowsTheAnalyzedBatch(t *testing.T) {
	f := newFixture(t)
	if err := model.Update(f.client.Context(), &f.batch, db.Values{
		"status": models.StatusExpired, "remaining_qty": 0, "expires_at": f.now.Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	got := f.call("get_expiring_batches", map[string]any{})
	batch, _ := got.Output["analyzed_batch"].(map[string]any)
	if batch["batch_id"] != float64(f.batch.ID) || batch["status"] != "expired" || batch["remaining_qty"] != 0.0 || batch["hours_left"] != 0.0 {
		t.Errorf("expected the expired batch, got %+v", got)
	}
}

func jsonOf(id int64) string {
	encoded, _ := json.Marshal(id)
	return string(encoded)
}

func TestAgentToolAcceptsNullForOptionalArguments(t *testing.T) {
	f := newFixture(t)
	stage := f.stageInput(24000)
	markdown := stage["options"].([]map[string]any)[1]
	markdown["paired_sku_id"], markdown["promo_message"] = nil, nil

	for i, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"get_expiring_batches", map[string]any{"hours_ahead": nil}},
		{"get_sales_velocity", map[string]any{"sku_id": f.pastry.ID, "lookback_hours": nil}},
		{"get_high_margin_pairings", map[string]any{"category": "beverages", "min_margin_pct": nil}},
		{"simulate_pricing_plan", map[string]any{"strategy_type": "MARKDOWN", "proposed_price": 24000, "paired_sku_id": nil}},
		{"stage_action_plan", stage},
	} {
		if got := f.call(tc.tool, tc.args); got.Error != "" {
			t.Errorf("%s: expected null to mean left out, got %q", tc.tool, got.Error)
		}
		f.assertLogged(i+1, tc.tool, nil)
	}

	if got := f.call("simulate_pricing_plan", map[string]any{"strategy_type": "MARKDOWN", "proposed_price": nil}); got.Error == "" {
		t.Error("expected null to stay invalid for a required argument")
	}
}

func TestAgentToolReadLimits(t *testing.T) {
	f := newFixture(t)
	for i, tc := range []struct {
		tool string
		args map[string]any
		err  string
	}{
		{"get_expiring_batches", map[string]any{"hours_ahead": 0}, "hours_ahead harus antara 1 dan 24."},
		{"get_expiring_batches", map[string]any{"hours_ahead": 25}, "hours_ahead harus antara 1 dan 24."},
		{"get_sales_velocity", map[string]any{"sku_id": f.pastry.ID, "lookback_hours": 0}, "lookback_hours harus antara 1 dan 12."},
		{"get_sales_velocity", map[string]any{"sku_id": f.pastry.ID, "lookback_hours": 13}, "lookback_hours harus antara 1 dan 12."},
		{"get_sales_velocity", map[string]any{"sku_id": -1}, "sku_id tidak ditemukan."},
		{"get_high_margin_pairings", map[string]any{"category": "minuman"}, "category harus beverages atau pastry."},
		{"get_high_margin_pairings", map[string]any{"category": ""}, "category harus beverages atau pastry."},
	} {
		f.assertFailed(f.call(tc.tool, tc.args), tc.err, i+1, tc.tool)
	}
}

func TestAgentToolHidesInternalErrors(t *testing.T) {
	f := newFixture(t)
	other := models.InventoryBatch{
		SKUID: f.pastry.ID, InitialQty: 5, RemainingQty: 5, UnitCogs: numeric.FromInt(14000),
		BakedAt: f.now, ExpiresAt: f.now.Add(time.Hour), Status: models.StatusActive,
	}
	create(f, &other)

	f.assertFailed(f.callOn(f.plan.ID, other.ID, "stage_action_plan", f.stageInput(24000)), genericFailure, 1, "stage_action_plan")
	f.assertFailed(f.callOn(f.plan.ID, other.ID, "hold_full_price", map[string]any{"reasoning_summary": "Laku."}), genericFailure, 2, "hold_full_price")
	f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": f.plan.ID, "status": "analyzing"})

	services.From(f.client.Context()).Weather = nil
	f.assertFailed(f.call("get_weather_context", map[string]any{}), genericFailure, 3, "get_weather_context")
}

func TestAgentToolFailsWithoutAuditLog(t *testing.T) {
	f := newFixture(t)

	if got := f.callOn(-1, f.batch.ID, "get_weather_context", map[string]any{}); got.Error != genericFailure {
		t.Errorf("expected a call that can't be audited to fail, got %+v", got)
	}
	if logs := f.logs(); len(logs) != 0 {
		t.Errorf("expected no audit logs, got %+v", logs)
	}
}

func TestAgentToolLogsCanceledCalls(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(f.client.Context())
	defer cancel()

	f.fake.Respond(aitest.Call("get_sales_velocity", map[string]any{"sku_id": f.pastry.ID}))
	_, err := ai.Agent("tool-test").
		Tools(agents.ClearanceTools(f.plan.ID, f.batch.ID)...).
		OnToolStart(func(context.Context, ai.ToolCall) error {
			cancel()
			return nil
		}).
		Prompt("Analisis batch ini.").
		Run(ctx)
	if err == nil {
		t.Error("expected the canceled run to fail")
	}
	f.assertLogged(1, "get_sales_velocity", map[string]any{"error": genericFailure})
}
