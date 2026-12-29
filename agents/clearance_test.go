package agents_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.laravel.com/ai"
	"go.laravel.com/aitest"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	"app/agents"
	"app/models"
	"app/weather"
)

func (f fixture) run() {
	f.t.Helper()
	if err := agents.RunClearance(f.client.Context(), f.plan.ID); err != nil {
		f.t.Fatal(err)
	}
}

func (f fixture) assertActions(want ...string) {
	f.t.Helper()
	var got []string
	for _, log := range f.logs() {
		got = append(got, log.ActionName)
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		f.t.Errorf("expected the audit logs %q, got %q", want, got)
	}
}

func (f fixture) assertRunFailed(reason string) {
	f.t.Helper()
	f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": f.plan.ID, "status": "failed"})

	var failures []models.ExecutionAuditLog
	for _, log := range f.logs() {
		if log.ActionName == "agent_run_failed" {
			failures = append(failures, log)
		}
	}
	if len(failures) != 1 {
		f.t.Fatalf("expected one agent_run_failed log, got %d", len(failures))
	}
	log := failures[0]
	if log.PlanID == nil || *log.PlanID != f.plan.ID || log.ToolOutput.V["error"] != reason ||
		log.BeforeState.V["status"] != "analyzing" || log.AfterState.V["status"] != "failed" {
		f.t.Errorf("expected plan %d to fail with %q, got %+v with %v", f.plan.ID, reason, log, log.ToolOutput.V)
	}
}

func hold() aitest.Reply {
	return aitest.Call("hold_full_price", map[string]any{"reasoning_summary": "Produk masih laku."})
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	original := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(original) })
	return &logs
}

func TestClearanceAgentStagesOnARainyDay(t *testing.T) {
	f := newFixture(t)
	f.fake.Respond(
		aitest.Call("get_sales_velocity", map[string]any{"sku_id": f.pastry.ID}).Call("get_weather_context", map[string]any{}),
		aitest.Call("simulate_pricing_plan", map[string]any{"strategy_type": "BUNDLE", "proposed_price": 45000, "paired_sku_id": f.beverage.ID}).
			Call("simulate_pricing_plan", map[string]any{"strategy_type": "MARKDOWN", "proposed_price": 24000, "paired_sku_id": nil}),
		aitest.Call("stage_action_plan", f.stageInput(24000)),
	)

	f.run()

	plan := f.client.Find[models.AgentActionPlan](f.plan.ID)
	if plan.Status != models.PlanStatusPendingApproval || len(plan.ProposedOptions.V) != 2 || plan.ProposedOptions.V[0]["strategy_type"] != "BUNDLE" {
		t.Errorf("expected a bundle and a markdown awaiting approval, got %+v", plan)
	}
	f.fake.AssertPromptedCount(3)
	f.assertActions("get_sales_velocity", "get_weather_context", "simulate_pricing_plan", "simulate_pricing_plan", "stage_action_plan")

	first := f.fake.Requests()[0]
	if first.Agent != "clearance-agent" || first.Request.Temperature == nil || *first.Request.Temperature != 0.2 {
		t.Errorf("expected the clearance agent at temperature 0.2, got %+v", first)
	}
	for _, fact := range []string{
		"2026-12-25 15:00 WIB", `"batch_id":` + jsonOf(f.batch.ID), `"sku_id":` + jsonOf(f.pastry.ID), `"name":"Almond Croissant"`,
		`"remaining_qty":14`, `"base_price_rp":32000`, `"packaging_cost_rp":3000`, `"expires_at":"2026-12-25T19:00:00+07:00"`,
	} {
		f.fake.AssertPromptedText(fact)
	}
	for _, tool := range first.Request.Tools {
		if !strings.Contains(first.Request.Instructions, tool.Name) {
			t.Errorf("expected the instructions to mention %s", tool.Name)
		}
	}
}

func TestClearanceAgentHoldsOnASunnyDay(t *testing.T) {
	f := newFixture(t)
	if err := weather.SetMode(f.client.Context(), weather.ModeSunny); err != nil {
		t.Fatal(err)
	}
	f.fake.Respond(hold())

	f.run()

	f.fake.AssertPromptedCount(1)
	f.assertActions("hold_full_price")
	f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": f.plan.ID, "status": "no_action"})
	f.client.AssertDatabaseHas("menu_items", db.Values{"id": f.pastry.ID, "active_price": 32000})
}

func TestClearanceAgentIsToldToHoldWhenNoPromoBeatsFullPrice(t *testing.T) {
	f := newFixture(t)
	f.fake.Respond(hold())

	f.run()

	request := f.fake.Requests()[0].Request
	texts := map[string]string{"instructions": request.Instructions}
	for _, tool := range request.Tools {
		if tool.Name == "stage_action_plan" || tool.Name == "hold_full_price" {
			texts[tool.Name] = tool.Description
		}
	}
	if len(texts) != 3 {
		t.Fatalf("expected the instructions and both decision tools, got %v", texts)
	}
	for name, text := range texts {
		if !strings.Contains(text, "net_margin_recovery_rp") {
			t.Errorf("expected %s to require a positive net_margin_recovery_rp, got %q", name, text)
		}
	}
}

func TestClearanceAgentRetriesRejectedOptions(t *testing.T) {
	f := newFixture(t)
	f.fake.Respond(
		aitest.Call("stage_action_plan", f.stageInput(12800)),
		aitest.Call("stage_action_plan", f.stageInput(24000)),
	)

	f.run()

	f.fake.AssertPromptedCount(2)
	f.assertActions("stage_action_plan", "stage_action_plan")
	f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": f.plan.ID, "status": "pending_approval"})
}

func TestClearanceAgentAuditsCallsThatNeverRun(t *testing.T) {
	f := newFixture(t)
	f.fake.Respond(
		aitest.Call("simulate_pricing_plan", map[string]any{"strategy_type": "MARKDOWN", "proposed_price": "murah"}),
		aitest.Call(strings.Repeat("approve_plan", 20), map[string]any{"plan_id": 1}),
		aitest.Reply{ToolCalls: []ai.ToolCall{{ID: "broken", Name: "get_weather_context", Arguments: []byte(`{"a":`)}}},
		hold(),
	)

	f.run()

	f.fake.AssertPromptedCount(4)
	f.assertActions("simulate_pricing_plan", "unknown_tool", "get_weather_context", "hold_full_price")
	logs := f.logs()
	arguments, _ := logs[0].ToolInput.V["arguments"].(map[string]any)
	if arguments["proposed_price"] != "murah" || logs[2].ToolInput.V["arguments"] != `{"a":` {
		t.Errorf("expected the arguments the model sent, got %v and %v", logs[0].ToolInput.V, logs[2].ToolInput.V)
	}
	for _, log := range logs[:3] {
		if message, _ := log.ToolOutput.V["error"].(string); message == "" {
			t.Errorf("%s: expected an error, got %v", log.ActionName, log.ToolOutput.V)
		}
	}
	f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": f.plan.ID, "status": "no_action"})
}

func providerError(status int) aitest.Responder {
	return func(aitest.RecordedRequest) (aitest.Reply, error) {
		return aitest.Fail(&ai.ProviderError{Provider: "gemini", Status: status, Message: "failed"}), nil
	}
}

func TestClearanceAgentFailures(t *testing.T) {
	const (
		unavailable = "Layanan AI sedang tidak tersedia. Jalankan analisis lagi nanti."
		refused     = "Layanan AI menolak permintaan. Periksa konfigurasi AI."
		internal    = "Analisis AI gagal karena masalah internal."
	)
	for name, tc := range map[string]struct {
		responder aitest.Responder
		prompts   int
		reason    string
	}{
		"overloaded":       {func(aitest.RecordedRequest) (aitest.Reply, error) { return aitest.Overloaded(), nil }, 1, unavailable},
		"server error":     {providerError(503), 1, unavailable},
		"no response":      {providerError(0), 1, unavailable},
		"bad request":      {providerError(400), 1, refused},
		"invalid key":      {providerError(401), 1, refused},
		"request timeout":  {providerError(408), 1, unavailable},
		"no credits":       {func(aitest.RecordedRequest) (aitest.Reply, error) { return aitest.InsufficientCredits(), nil }, 1, refused},
		"rate limited":     {func(aitest.RecordedRequest) (aitest.Reply, error) { return aitest.RateLimited(), nil }, 1, unavailable},
		"unexpected error": {func(aitest.RecordedRequest) (aitest.Reply, error) { return aitest.Fail(errors.New("boom")), nil }, 1, internal},
		"panic":            {func(aitest.RecordedRequest) (aitest.Reply, error) { panic("boom") }, 1, internal},
		"text answer": {func(aitest.RecordedRequest) (aitest.Reply, error) { return aitest.Text("Sebaiknya diskon 20%."), nil }, 1,
			"Agent AI berhenti tanpa mengambil keputusan."},
		"step limit": {func(aitest.RecordedRequest) (aitest.Reply, error) {
			return aitest.Call("get_weather_context", map[string]any{}), nil
		}, 10, "Agent AI mencapai batas langkah tanpa mengambil keputusan."},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.fake.RespondFunc(tc.responder)

			f.run()

			f.fake.AssertPromptedCount(tc.prompts)
			f.assertRunFailed(tc.reason)
		})
	}
}

func TestClearanceAgentTimesOut(t *testing.T) {
	f := newFixture(t)
	agents.SetRunTimeout(t, 100*time.Millisecond)
	f.fake.RespondFunc(func(aitest.RecordedRequest) (aitest.Reply, error) {
		time.Sleep(150 * time.Millisecond)
		return hold(), nil
	})

	f.run()

	f.fake.AssertPromptedCount(1)
	f.assertRunFailed("Analisis AI melebihi batas waktu.")
}

func TestClearanceAgentFailsWhenCanceled(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(f.client.Context())
	defer cancel()
	f.fake.RespondFunc(func(aitest.RecordedRequest) (aitest.Reply, error) {
		cancel()
		return hold(), nil
	})

	if err := agents.RunClearance(ctx, f.plan.ID); err != nil {
		t.Fatal(err)
	}
	f.assertRunFailed("Analisis AI dibatalkan.")
}

func TestClearanceAgentSkipsDecidedPlans(t *testing.T) {
	f := newFixture(t)
	if err := model.Update(f.client.Context(), &f.plan, db.Values{"status": models.PlanStatusPendingApproval}); err != nil {
		t.Fatal(err)
	}

	f.run()

	f.fake.AssertNothingPrompted()
	f.assertActions()
	f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": f.plan.ID, "status": "pending_approval"})
}

func TestClearanceAgentKeepsADecisionWhenTheRunFails(t *testing.T) {
	f := newFixture(t)
	f.fake.RespondFunc(func(aitest.RecordedRequest) (aitest.Reply, error) {
		if err := model.Update(f.client.Context(), &f.plan, db.Values{"status": models.PlanStatusPendingApproval}); err != nil {
			t.Error(err)
		}
		return aitest.Overloaded(), nil
	})

	f.run()

	f.assertActions()
	f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": f.plan.ID, "status": "pending_approval"})
}

func TestClearanceAgentReportsUnsavedOutcomes(t *testing.T) {
	f := newFixture(t)
	f.fake.RespondFunc(func(aitest.RecordedRequest) (aitest.Reply, error) {
		if err := model.Delete(f.client.Context(), &f.plan); err != nil {
			t.Error(err)
		}
		return aitest.Overloaded(), nil
	})

	if err := agents.RunClearance(f.client.Context(), f.plan.ID); err == nil {
		t.Error("expected an error when the failure can't be saved")
	}
}

func TestClearanceAgentStopsOnlyOnAKnownDecision(t *testing.T) {
	f := newFixture(t)
	decided := func(ctx context.Context) bool { return agents.PlanDecided(ctx, f.plan.ID)(nil) }

	if decided(f.client.Context()) {
		t.Error("expected an analyzing plan to continue")
	}
	if err := model.Update(f.client.Context(), &f.plan, db.Values{"status": models.PlanStatusNoAction}); err != nil {
		t.Fatal(err)
	}
	if !decided(f.client.Context()) {
		t.Error("expected a decided plan to stop")
	}
	canceled, cancel := context.WithCancel(f.client.Context())
	cancel()
	if decided(canceled) {
		t.Error("expected a failed status read to continue")
	}
}

func TestClearanceAgentLogsUsageWithoutKeys(t *testing.T) {
	const key = "gemini-secret-key"
	f := newFixture(t, laraveltest.Env(map[string]string{"AI_PROVIDER": "gemini", "GEMINI_API_KEY": key}))
	logs := captureLogs(t)
	f.fake.Respond(
		aitest.Call("get_weather_context", map[string]any{}).WithUsage(ai.Usage{InputTokens: 1200, OutputTokens: 34}),
		aitest.Fail(&ai.ProviderError{Provider: "gemini", Status: 400, Message: "invalid key " + key}),
	)

	f.run()

	for _, want := range []string{"provider=gemini", "model=", "input_tokens=1200", "output_tokens=34", "duration=", "invalid key [redacted]"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("expected %q in the log, got %s", want, logs)
		}
	}
	if strings.Contains(logs.String(), key) {
		t.Errorf("expected no API key in the log, got %s", logs)
	}
	f.assertActions("get_weather_context", "agent_run_failed")
	f.assertRunFailed("Layanan AI menolak permintaan. Periksa konfigurasi AI.")
}
