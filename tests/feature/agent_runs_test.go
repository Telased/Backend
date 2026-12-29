package feature_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/aitest"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/numeric"
	"go.laravel.com/queue"
	"go.laravel.com/queuetest"
	"go.laravel.com/schedule"

	"app/actions"
	"app/commands"
	"app/jobs"
	"app/models"
)

const agentRunsPath = "/api/agent/runs"

func (f stagingFixture) startRun(t *testing.T) []int64 {
	t.Helper()
	resp := f.client.PostJSON(agentRunsPath, nil).AssertStatus(http.StatusAccepted)
	var body struct {
		PlanIDs []int64 `json:"plan_ids"`
	}
	if err := json.Unmarshal([]byte(resp.Body), &body); err != nil {
		t.Fatal(err)
	}
	if body.PlanIDs == nil {
		t.Fatalf("expected plan_ids to be a list, got %s", resp.Body)
	}
	return body.PlanIDs
}

func (f stagingFixture) addBatch(t *testing.T, skuID int64, expiresAt time.Time) models.InventoryBatch {
	t.Helper()
	batch := models.InventoryBatch{
		SKUID: skuID, InitialQty: 10, RemainingQty: 10, UnitCogs: numeric.FromInt(6000),
		BakedAt: f.now.Add(-8 * time.Hour), ExpiresAt: expiresAt, Status: models.StatusActive,
	}
	if err := model.Create(f.client.Context(), &batch); err != nil {
		t.Fatal(err)
	}
	return batch
}

func (f stagingFixture) addPlan(t *testing.T, batchID int64, status models.StatusAction) models.AgentActionPlan {
	t.Helper()
	plan := models.AgentActionPlan{BatchID: batchID, Status: status}
	if err := model.Create(f.client.Context(), &plan); err != nil {
		t.Fatal(err)
	}
	return plan
}

func (f stagingFixture) addPromotion(t *testing.T, batch models.InventoryBatch, promoType models.PromoType) models.ActivePromotion {
	t.Helper()
	promo := models.ActivePromotion{
		PlanID: f.addPlan(t, batch.ID, models.PlanStatusExecuted).ID, PromoType: promoType, Title: "Promo", PrimarySKUID: batch.SKUID,
		OriginalPrice: numeric.FromInt(32000), PromoPrice: numeric.FromInt(24000), IsActive: true,
		StartsAt: f.now, RevertAt: f.now.Add(6 * time.Hour),
	}
	if err := model.Create(f.client.Context(), &promo); err != nil {
		t.Fatal(err)
	}
	return promo
}

func assertAnalyzed(t *testing.T, f stagingFixture, queued *queuetest.Fake, planIDs []int64, batchIDs ...int64) {
	t.Helper()
	var analyzed, dispatched []int64
	for _, planID := range planIDs {
		plan := f.client.Find[models.AgentActionPlan](planID)
		if plan.Status != models.PlanStatusAnalyzing {
			t.Errorf("expected plan %d to be analyzing, got %s", planID, plan.Status)
		}
		analyzed = append(analyzed, plan.BatchID)
	}
	if !slices.Equal(analyzed, batchIDs) {
		t.Errorf("expected analyses of the batches %v, got %v", batchIDs, analyzed)
	}
	for _, job := range queued.Pushed[jobs.AnalyzeBatch]() {
		dispatched = append(dispatched, job.Job.PlanID)
	}
	if !slices.Equal(dispatched, planIDs) {
		t.Errorf("expected one job for each of the plans %v, got %v", planIDs, dispatched)
	}
}

func TestAgentRunQueuesOneAnalysisPerExpiringBatch(t *testing.T) {
	f := newStagingFixture(t, 65)
	queued := queuetest.New(f.client)
	sooner := f.addBatch(t, f.beverage.ID, f.now.Add(time.Hour))
	f.addBatch(t, f.beverage.ID, f.now.Add(8*time.Hour+time.Minute))

	assertAnalyzed(t, f, queued, f.startRun(t), sooner.ID, f.batch.ID)
}

func TestAgentRunStartsOnlyOnceForABatch(t *testing.T) {
	f := newStagingFixture(t, 65)
	queued := queuetest.New(f.client)

	first := f.startRun(t)
	if second := f.startRun(t); len(second) != 0 {
		t.Errorf("expected no second analysis, got %v", second)
	}

	assertAnalyzed(t, f, queued, first, f.batch.ID)
	f.client.AssertDatabaseCount("agent_action_plans", 1)
}

func TestAgentRunSkipsBusyBatches(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(t *testing.T, f stagingFixture)
		skipped bool
	}{
		"awaiting approval": {func(t *testing.T, f stagingFixture) { f.addPlan(t, f.batch.ID, models.PlanStatusPendingApproval) }, true},
		"active bundle":     {func(t *testing.T, f stagingFixture) { f.addPromotion(t, f.batch, models.PromoTypeBundle) }, true},
		"product marked down for another batch": {func(t *testing.T, f stagingFixture) {
			f.addPromotion(t, f.addBatch(t, f.pastry.ID, f.now.Add(24*time.Hour)), models.PromoTypeMarkdown)
		}, true},
		"product bundled for another batch": {func(t *testing.T, f stagingFixture) {
			f.addPromotion(t, f.addBatch(t, f.pastry.ID, f.now.Add(24*time.Hour)), models.PromoTypeBundle)
		}, false},
		"other product marked down": {func(t *testing.T, f stagingFixture) {
			f.addPromotion(t, f.addBatch(t, f.beverage.ID, f.now.Add(24*time.Hour)), models.PromoTypeMarkdown)
		}, false},
		"ended markdown": {func(t *testing.T, f stagingFixture) {
			promo := f.addPromotion(t, f.batch, models.PromoTypeMarkdown)
			if err := model.Update(f.client.Context(), &promo, db.Values{"is_active": false}); err != nil {
				t.Fatal(err)
			}
		}, false},
		"held":     {func(t *testing.T, f stagingFixture) { f.addPlan(t, f.batch.ID, models.PlanStatusNoAction) }, false},
		"rejected": {func(t *testing.T, f stagingFixture) { f.addPlan(t, f.batch.ID, models.PlanStatusRejected) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newStagingFixture(t, 65)
			queued := queuetest.New(f.client)
			tc.prepare(t, f)

			planIDs := f.startRun(t)

			if tc.skipped {
				assertAnalyzed(t, f, queued, planIDs)
				return
			}
			assertAnalyzed(t, f, queued, planIDs, f.batch.ID)
		})
	}
}

func TestAgentRunReplacesStaleAnalyses(t *testing.T) {
	f := newStagingFixture(t, 65)
	queued := queuetest.New(f.client)
	soldOut := f.addBatch(t, f.beverage.ID, f.now.Add(time.Hour))
	if err := model.Update(f.client.Context(), &soldOut, db.Values{"remaining_qty": 0, "status": models.StatusCleared}); err != nil {
		t.Fatal(err)
	}
	stale := []models.AgentActionPlan{f.addPlan(t, f.batch.ID, models.PlanStatusAnalyzing), f.addPlan(t, soldOut.ID, models.PlanStatusAnalyzing)}

	f.client.Travel(10 * time.Minute)
	if planIDs := f.startRun(t); len(planIDs) != 0 {
		t.Errorf("expected an analysis of 10 minutes to continue, got the new plans %v", planIDs)
	}

	f.client.Travel(time.Minute)
	assertAnalyzed(t, f, queued, f.startRun(t), f.batch.ID)
	for _, plan := range stale {
		f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": plan.ID, "status": "failed"})
		log, err := model.Query[models.ExecutionAuditLog]().WhereEq("plan_id", plan.ID).First(f.client.Context())
		if err != nil {
			t.Fatal(err)
		}
		if log.ActionName != "agent_run_failed" || log.ToolOutput.V["error"] != "Analisis AI tidak selesai dalam 10 menit." {
			t.Errorf("expected plan %d to time out, got %+v", plan.ID, log)
		}
	}
	f.client.AssertDatabaseCount("execution_audit_logs", 2)
}

func (f stagingFixture) addPendingPlan(t *testing.T, batchID int64, revertAt *time.Time) models.AgentActionPlan {
	t.Helper()
	plan := models.AgentActionPlan{BatchID: batchID, Status: models.PlanStatusPendingApproval, RevertAt: revertAt}
	if err := model.Create(f.client.Context(), &plan); err != nil {
		t.Fatal(err)
	}
	return plan
}

func (f stagingFixture) assertExpired(t *testing.T, plan models.AgentActionPlan) {
	t.Helper()
	f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": plan.ID, "status": "failed"})
	log, err := model.Query[models.ExecutionAuditLog]().WhereEq("plan_id", plan.ID).First(f.client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if log.ActorType != "system_scheduler" || log.ActionName != "plan_expired" ||
		log.ToolOutput.V["error"] != "Plan tidak diputuskan sebelum waktu promonya berakhir." ||
		log.BeforeState.V["status"] != "pending_approval" || log.AfterState.V["status"] != "failed" {
		t.Errorf("expected plan %d to expire, got %+v", plan.ID, log)
	}
}

func TestStalePlansAreClosedAfterClosing(t *testing.T) {
	f := newStagingFixture(t, 65)
	closing := f.now.Add(6 * time.Hour)
	later := closing.Add(time.Hour)
	analyzing := f.addPlan(t, f.batch.ID, models.PlanStatusAnalyzing)
	expired := f.addPendingPlan(t, f.batch.ID, &closing)
	open := []models.AgentActionPlan{f.addPendingPlan(t, f.batch.ID, &later), f.addPendingPlan(t, f.batch.ID, nil)}

	f.client.TravelTo(closing)
	for range 2 {
		if err := actions.CloseStalePlans(f.client.Context()); err != nil {
			t.Fatal(err)
		}
	}

	f.assertExpired(t, expired)
	f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": analyzing.ID, "status": "failed"})
	f.client.AssertDatabaseHas("execution_audit_logs", db.Values{"plan_id": analyzing.ID, "action_name": "agent_run_failed"})
	for _, plan := range open {
		f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": plan.ID, "status": "pending_approval"})
	}
	f.client.AssertDatabaseCount("execution_audit_logs", 2)
}

func TestExpiredPlansDoNotBlockTheirBatch(t *testing.T) {
	t.Run("agent run", func(t *testing.T) {
		f := newStagingFixture(t, 65)
		queued := queuetest.New(f.client)
		expired := f.addPendingPlan(t, f.batch.ID, &f.now)

		assertAnalyzed(t, f, queued, f.startRun(t), f.batch.ID)
		f.assertExpired(t, expired)
	})
	t.Run("staging", func(t *testing.T) {
		f := newStagingFixture(t, 65)
		expired := f.addPendingPlan(t, f.batch.ID, &f.now)
		other := f.addPendingPlan(t, f.addBatch(t, f.beverage.ID, f.now.Add(time.Hour)).ID, &f.now)

		plan := f.stage(t, f.input(f.bundle(), f.markdown()))

		f.assertExpired(t, expired)
		f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": other.ID, "status": "pending_approval"})
		f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": plan.ID, "status": "pending_approval"})
	})
}

func TestScheduleRunsClearanceTwiceADay(t *testing.T) {
	f := newStagingFixture(t, 65)
	s := schedule.New(schedule.Config{})
	commands.Schedule(f.client.Context(), s)

	nextRun := func(name string, after time.Time) string {
		tasks, err := s.List(f.client.Context(), after)
		if err != nil {
			t.Fatal(err)
		}
		for _, task := range tasks {
			if task.Name == name {
				return task.Next.Format(time.RFC3339)
			}
		}
		t.Fatalf("expected a scheduled task named %s", name)
		return ""
	}

	midnight := time.Date(2026, time.December, 25, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		after time.Time
		want  string
	}{
		{"clearance-analysis", midnight, "2026-12-25T08:00:00Z"},
		{"clearance-analysis", midnight.Add(8 * time.Hour), "2026-12-25T10:00:00Z"},
		{"clearance-analysis", midnight.Add(10 * time.Hour), "2026-12-26T08:00:00Z"},
		{"close-stale-plans", midnight, "2026-12-25T00:01:00Z"},
	} {
		if got := nextRun(tc.name, tc.after); got != tc.want {
			t.Errorf("expected %s after %v at %s, got %s", tc.name, tc.after, tc.want, got)
		}
	}
}

func TestAgentRunIsRefusedAfterClosing(t *testing.T) {
	f := newStagingFixture(t, 65)
	queued := queuetest.New(f.client)

	for _, now := range []time.Time{f.now.Add(6 * time.Hour), f.now.Add(6*time.Hour + 30*time.Minute)} {
		f.client.TravelTo(now)
		if err := model.Update(f.client.Context(), &f.batch, db.Values{"expires_at": now.Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}

		resp := f.client.PostJSON(agentRunsPath, nil).AssertStatus(http.StatusConflict)

		var body struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal([]byte(resp.Body), &body); err != nil {
			t.Fatal(err)
		}
		if body.Message != "Toko sudah tutup." {
			t.Errorf("expected the store to be closed, got %q", body.Message)
		}
		if err := commands.RunScheduledClearance(f.client.Context()); err != nil {
			t.Errorf("expected the schedule to do nothing, got %v", err)
		}
	}
	queued.AssertNothingPushed()
	f.client.AssertDatabaseCount("agent_action_plans", 0)
}

func TestAgentRunWithoutExpiringBatches(t *testing.T) {
	f := newStagingFixture(t, 65)
	queued := queuetest.New(f.client)
	if err := model.Update(f.client.Context(), &f.batch, db.Values{"remaining_qty": 0}); err != nil {
		t.Fatal(err)
	}

	assertAnalyzed(t, f, queued, f.startRun(t))
}

func TestScheduledClearanceQueuesAnalyses(t *testing.T) {
	f := newStagingFixture(t, 65)
	queued := queuetest.New(f.client)

	if err := commands.RunScheduledClearance(f.client.Context()); err != nil {
		t.Fatal(err)
	}

	plan, err := model.Query[models.AgentActionPlan]().First(f.client.Context())
	if err != nil {
		t.Fatal(err)
	}
	assertAnalyzed(t, f, queued, []int64{plan.ID}, f.batch.ID)
}

func TestAgentRunStagesAPlanThroughTheQueue(t *testing.T) {
	var audited, inTransaction bool
	f := newStagingFixtureWith(t, 65, laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.QueryListener = func(ctx context.Context, q db.ExecutedQuery) {
			// The first audit log is the agent's own, for get_weather_context...
			if !audited && strings.HasPrefix(q.SQL, "insert") && strings.Contains(q.SQL, "execution_audit_logs") {
				audited, inTransaction = true, db.InTransaction(ctx)
			}
		}
	}))
	fake := aitest.New(f.client).PreventStrayPrompts().Respond(
		aitest.Call("get_weather_context", map[string]any{}),
		aitest.Call("stage_action_plan", map[string]any{
			"reasoning_summary": "Hujan lebat menurunkan pengunjung.",
			"options":           []map[string]any{f.bundle(), f.markdown()},
		}),
	)

	planIDs := f.startRun(t)

	if len(planIDs) != 1 {
		t.Fatalf("expected one plan, got %v", planIDs)
	}
	fake.AssertPromptedCount(2)
	f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": planIDs[0], "batch_id": f.batch.ID, "status": "pending_approval"})
	if !audited || inTransaction {
		t.Errorf("expected the agent to run outside a transaction, got audited %v in a transaction %v", audited, inTransaction)
	}
}

func TestAgentRunReportsJobsThatCannotBeQueued(t *testing.T) {
	f := newStagingFixtureWith(t, 65, laraveltest.Queue("database"), laraveltest.Env(map[string]string{"DB_QUEUE_TABLE": "missing_jobs"}))
	second := f.addBatch(t, f.beverage.ID, f.now.Add(5*time.Hour))

	f.client.PostJSON(agentRunsPath, nil).AssertStatus(http.StatusInternalServerError)

	for _, batchID := range []int64{f.batch.ID, second.ID} {
		f.client.AssertDatabaseHas("agent_action_plans", db.Values{"batch_id": batchID, "status": "analyzing"})
	}

	f.client.Travel(11 * time.Minute)
	f.client.PostJSON(agentRunsPath, nil).AssertStatus(http.StatusInternalServerError)
	for _, batchID := range []int64{f.batch.ID, second.ID} {
		f.client.AssertDatabaseHas("agent_action_plans", db.Values{"batch_id": batchID, "status": "failed"})
	}
}

type failingOnceQueue struct {
	queue.Driver
	failed bool
	pushed []string
}

func (q *failingOnceQueue) Push(_ context.Context, _ string, payload []byte, _ time.Duration) error {
	if !q.failed {
		q.failed = true
		return errors.New("the queue is down")
	}
	q.pushed = append(q.pushed, string(payload))
	return nil
}

func TestAgentRunQueuesTheOtherPlansWhenOnePushFails(t *testing.T) {
	jobQueue := &failingOnceQueue{}
	f := newStagingFixtureWith(t, 65, laraveltest.Queue("flaky"), laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.QueueConnections = map[string]queue.Connection{"flaky": {Driver: jobQueue}}
	}))
	second := f.addBatch(t, f.beverage.ID, f.now.Add(5*time.Hour))

	f.client.PostJSON(agentRunsPath, nil).AssertStatus(http.StatusInternalServerError)

	plan, err := model.Query[models.AgentActionPlan]().WhereEq("batch_id", second.ID).First(f.client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(jobQueue.pushed) != 1 || !strings.Contains(jobQueue.pushed[0], fmt.Sprintf(`"PlanID":%d`, plan.ID)) {
		t.Errorf("expected one job for plan %d, got %q", plan.ID, jobQueue.pushed)
	}
}

func TestAnalyzeBatchIsNotRepeatedAfterItsWorkerDies(t *testing.T) {
	f := newStagingFixtureWith(t, 65, laraveltest.Queue("database"))
	fake := aitest.New(f.client).PreventStrayPrompts()
	planIDs := f.startRun(t)
	if len(planIDs) != 1 {
		t.Fatalf("expected one plan, got %v", planIDs)
	}
	if _, err := db.Table("jobs").Update(f.client.Context(), db.Values{"attempts": 1}); err != nil {
		t.Fatal(err)
	}

	f.client.Command("queue:work --stop-when-empty")

	fake.AssertNothingPrompted()
	f.client.AssertDatabaseCount("jobs", 0)
	f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": planIDs[0], "status": "failed"})
	f.client.AssertDatabaseHas("execution_audit_logs", db.Values{"plan_id": planIDs[0], "action_name": "agent_run_failed"})
}

func TestStageRefusesBusyBatches(t *testing.T) {
	for name, prepare := range map[string]func(t *testing.T, f stagingFixture){
		"analyzing":         func(t *testing.T, f stagingFixture) { f.addPlan(t, f.batch.ID, models.PlanStatusAnalyzing) },
		"awaiting approval": func(t *testing.T, f stagingFixture) { f.stage(t, f.input(f.bundle(), f.markdown())) },
		"active bundle":     func(t *testing.T, f stagingFixture) { f.addPromotion(t, f.batch, models.PromoTypeBundle) },
		"product marked down": func(t *testing.T, f stagingFixture) {
			f.addPromotion(t, f.addBatch(t, f.pastry.ID, f.now.Add(24*time.Hour)), models.PromoTypeMarkdown)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newStagingFixture(t, 65)
			prepare(t, f)
			before, err := model.Query[models.AgentActionPlan]().Count(f.client.Context())
			if err != nil {
				t.Fatal(err)
			}

			resp := f.client.PostJSON(stagePath, f.input(f.bundle(), f.markdown())).AssertStatus(http.StatusConflict)

			var body struct {
				Message string `json:"message"`
			}
			if err := json.Unmarshal([]byte(resp.Body), &body); err != nil {
				t.Fatal(err)
			}
			if body.Message != actions.ErrBatchBusy.Error() {
				t.Errorf("expected %q, got %q", actions.ErrBatchBusy, body.Message)
			}
			f.client.AssertDatabaseCount("agent_action_plans", int(before))
		})
	}
}
