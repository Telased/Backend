package feature_test

import (
	"net/http"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/queuetest"

	"app/actions"
	"app/jobs"
	"app/models"
	"app/services"
)

const (
	rainyTuesday  = "rainy_tuesday"
	sunnySaturday = "sunny_saturday"
)

// newDemoFixture has a croissant that sold 2 units an hour in the last 8 weeks.
func newDemoFixture(t *testing.T, hour int) stagingFixture {
	t.Helper()
	f := newStagingFixture(t, 0)
	f.now = time.Date(2026, time.December, 25, hour, 0, 0, 0, f.now.Location())
	f.client.TravelTo(f.now)
	f.update(t, &f.pastry, db.Values{"sku_code": "PST-ALM"})
	for week := 1; week <= 8; week++ {
		for hoursAgo := 1; hoursAgo <= 3; hoursAgo++ {
			recordSale(t, f.client, f.pastry.ID, 2, f.now.AddDate(0, 0, -7*week).Add(-time.Duration(hoursAgo)*time.Hour))
		}
	}
	return f
}

func (f stagingFixture) reset(t *testing.T, preset string) models.InventoryBatch {
	t.Helper()
	f.client.PostJSON("/api/demo/reset-scenario", map[string]any{"preset": preset}).AssertOK()
	batches, err := model.Query[models.InventoryBatch]().
		With("menu_item").
		WhereEq("sku_id", f.pastry.ID).
		WhereEq("status", models.StatusActive).
		Get(f.client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(batches) != 1 || batches[0].RemainingQty != 14 {
		t.Fatalf("expected one croissant batch with 14 units, got %+v", batches)
	}
	return batches[0]
}

func TestDemoScenarioDecidesWhetherToHold(t *testing.T) {
	for _, tc := range []struct {
		name    string
		preset  string
		hour    int
		organic int64
		hold    bool
	}{
		{"rainy", rainyTuesday, 15, 2, false},
		{"sunny", sunnySaturday, 15, 14, true},
		{"sunny at 18:00", sunnySaturday, 18, 14, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDemoFixture(t, tc.hour)

			// The second reset must not add to the sales of the first...
			f.reset(t, tc.preset)
			batch := f.reset(t, tc.preset)

			ctx := f.client.Context()
			demand, err := actions.ForecastDemand(ctx, &batch, services.From(ctx).Weather.Current(ctx))
			if err != nil {
				t.Fatal(err)
			}
			if demand.Velocity.HistoricalAvgRate != 2 || demand.OrganicUnits != tc.organic || demand.ShouldHold(batch.RemainingQty) != tc.hold {
				t.Errorf("expected %d organic units and hold %v, got %+v", tc.organic, tc.hold, demand)
			}
		})
	}
}

func TestDemoScenarioCanBeRepeated(t *testing.T) {
	for name, runBetween := range map[string]bool{"reset twice": false, "run between resets": true} {
		t.Run(name, func(t *testing.T) {
			f := newDemoFixture(t, 15)
			queued := queuetest.New(f.client)

			f.reset(t, rainyTuesday)
			var abandoned []int64
			if runBetween {
				abandoned = f.startRun(t)
			}
			batch := f.reset(t, rainyTuesday)
			planIDs := f.startRun(t)

			if len(planIDs) != 1 || f.client.Find[models.AgentActionPlan](planIDs[0]).BatchID != batch.ID {
				t.Fatalf("expected one plan for batch %d, got %v", batch.ID, planIDs)
			}
			f.client.AssertDatabaseCount("agent_action_plans", len(abandoned)+1)
			if pushed := len(queued.Pushed[jobs.AnalyzeBatch]()); pushed != len(abandoned)+1 {
				t.Errorf("expected one job per plan, got %d", pushed)
			}
		})
	}
}

func TestDemoScenarioClosesUndecidedPlans(t *testing.T) {
	f := newDemoFixture(t, 15)
	queued := queuetest.New(f.client)
	other := f.addBatch(t, f.beverage.ID, f.now.Add(5*time.Hour))
	open := []models.AgentActionPlan{
		f.addPlan(t, f.batch.ID, models.PlanStatusAnalyzing),
		f.addPendingPlan(t, other.ID, nil),
	}
	decided := f.addPlan(t, f.batch.ID, models.PlanStatusRejected)

	croissant := f.reset(t, rainyTuesday)

	for _, plan := range open {
		f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": plan.ID, "status": "failed"})
		logs := f.auditLogs(t, plan.ID, "demo_reset")
		if len(logs) != 1 {
			t.Fatalf("expected one demo_reset log for plan %d, got %+v", plan.ID, logs)
		}
		log := logs[0]
		if log.ActorType != models.ActorHuman || log.ToolOutput.V["error"] != "Plan ditutup karena skenario demo direset." ||
			log.BeforeState.V["status"] != string(plan.Status) || log.AfterState.V["status"] != "failed" {
			t.Errorf("expected the %s plan to be closed by the reset, got %+v", plan.Status, log)
		}
	}
	f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": decided.ID, "status": "rejected"})
	f.client.AssertDatabaseCount("execution_audit_logs", len(open))
	assertAnalyzed(t, f, queued, f.startRun(t), other.ID, croissant.ID)
}

func TestDemoScenarioRollsBackPromotions(t *testing.T) {
	for index, promoType := range []models.PromoType{models.PromoTypeBundle, models.PromoTypeMarkdown} {
		t.Run(string(promoType), func(t *testing.T) {
			f := newDemoFixture(t, 15)
			plan := f.stage(t, f.input(f.bundle(), f.markdown()))
			f.client.PostJSON(f.decisions(plan.ID)[0].path, map[string]any{"selected_option_index": index}).AssertOK()

			f.reset(t, sunnySaturday)

			f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": plan.ID, "status": "rolled_back"})
			f.client.AssertDatabaseHas("active_promotions", db.Values{"plan_id": plan.ID, "is_active": false})
			f.client.AssertDatabaseHas("menu_items", db.Values{"id": f.pastry.ID, "active_price": 32000})
			if logs := f.auditLogs(t, plan.ID, "rollback_promotion"); len(logs) != 1 {
				t.Errorf("expected the rollback in the audit log, got %+v", logs)
			}
		})
	}
}

func TestDemoScenarioRestoresPricesWithoutAPromotion(t *testing.T) {
	f := newDemoFixture(t, 15)
	f.update(t, &f.beverage, db.Values{"active_price": 20000})

	f.reset(t, rainyTuesday)

	beverage, err := model.Find[models.MenuItem](f.client.Context(), f.beverage.ID)
	if err != nil {
		t.Fatal(err)
	}
	if beverage.ActivePrice.Float64() != 25000 {
		t.Errorf("expected the base price 25000, got %v", beverage.ActivePrice.Float64())
	}
}

func TestDemoScenarioLeavesOtherExpiringBatchesToTheRun(t *testing.T) {
	f := newDemoFixture(t, 15)
	queued := queuetest.New(f.client)
	sooner := f.addBatch(t, f.beverage.ID, f.now.Add(5*time.Hour))
	later := f.addBatch(t, f.beverage.ID, f.now.Add(7*time.Hour))

	croissant := f.reset(t, sunnySaturday)
	assertAnalyzed(t, f, queued, f.startRun(t), sooner.ID, croissant.ID)

	f.client.AssertDatabaseHas("inventory_batches", db.Values{"id": later.ID, "status": "active"})
}

func TestDemoScenarioRejectsUnknownPresets(t *testing.T) {
	f := newDemoFixture(t, 15)
	plan := f.addPlan(t, f.batch.ID, models.PlanStatusAnalyzing)

	f.client.PostJSON("/api/demo/reset-scenario", map[string]any{"preset": "snowy_monday"}).
		AssertStatus(http.StatusUnprocessableEntity).
		AssertInvalid("preset")

	f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": plan.ID, "status": "analyzing"})
}
