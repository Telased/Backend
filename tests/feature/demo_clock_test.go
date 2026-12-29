package feature_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/queuetest"

	"app/actions"
	"app/models"
	"app/services"
)

const demoClockPath = "/api/demo/clock"

func (f stagingFixture) at(hour, minute int) time.Time {
	return time.Date(f.now.Year(), f.now.Month(), f.now.Day(), hour, minute, 0, 0, f.now.Location())
}

func (f stagingFixture) assertStoreTime(t *testing.T, want time.Time) {
	t.Helper()
	now, _, err := actions.JakartaNow(f.client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !now.Equal(want) {
		t.Errorf("expected the store time %s, got %s", want, now)
	}
}

func (f stagingFixture) simulateClock(t *testing.T, clock string) {
	t.Helper()
	f.client.PutJSON(demoClockPath, map[string]any{"mode": "simulated", "time": clock}).AssertOK()
}

func TestDemoClockKeepsRunningUntilItIsReset(t *testing.T) {
	f := newStagingFixture(t, 65)
	f.client.TravelTo(f.at(22, 0))

	resp := f.client.PutJSON(demoClockPath, map[string]any{"mode": "simulated", "time": "15:00"}).AssertOK()
	var body struct {
		Mode      string    `json:"mode"`
		StoreTime time.Time `json:"store_time"`
	}
	if err := json.Unmarshal([]byte(resp.Body), &body); err != nil {
		t.Fatal(err)
	}
	if body.Mode != "simulated" || !body.StoreTime.Equal(f.at(15, 0)) {
		t.Errorf("expected a simulated 15:00, got %+v", body)
	}

	f.client.TravelTo(f.at(22, 30))
	f.assertStoreTime(t, f.at(15, 30))

	f.client.PutJSON(demoClockPath, map[string]any{"mode": "live"}).AssertOK()
	f.assertStoreTime(t, f.at(22, 30))
}

func TestDemoClockIsForgottenAfterTwelveHours(t *testing.T) {
	f := newStagingFixture(t, 65)
	f.client.TravelTo(f.at(22, 0))
	f.simulateClock(t, "15:00")

	later := f.at(22, 0).Add(12*time.Hour + time.Minute)
	f.client.TravelTo(later)
	f.assertStoreTime(t, later)
}

func TestDemoClockRejectsInvalidInput(t *testing.T) {
	f := newStagingFixture(t, 65)
	for name, tc := range map[string]struct {
		input map[string]any
		field string
	}{
		"unknown mode": {map[string]any{"mode": "paused"}, "mode"},
		"no time":      {map[string]any{"mode": "simulated"}, "time"},
		"bad time":     {map[string]any{"mode": "simulated", "time": "25:00"}, "time"},
	} {
		t.Run(name, func(t *testing.T) {
			f.client.PutJSON(demoClockPath, tc.input).AssertStatus(http.StatusUnprocessableEntity).AssertInvalid(tc.field)
		})
	}
	f.assertStoreTime(t, f.now)
}

func TestDemoRunsAfterClosingTime(t *testing.T) {
	f := newDemoFixture(t, 15)
	queued := queuetest.New(f.client)
	f.client.TravelTo(f.at(22, 0))
	f.client.PostJSON(agentRunsPath, nil).AssertStatus(http.StatusConflict)

	batch := f.reset(t, rainyTuesday)
	f.assertStoreTime(t, f.at(15, 0))
	assertAnalyzed(t, f, queued, f.startRun(t), batch.ID)

	batch = f.reset(t, rainyTuesday)
	f.batch = batch
	plan := f.stage(t, f.input(f.bundle(), f.markdown()))

	// The scheduler must not see the promo's end at the simulated 21:00 as already past...
	if err := actions.CloseStalePlans(f.client.Context()); err != nil {
		t.Fatal(err)
	}
	f.client.PostJSON(f.decisions(plan.ID)[0].path, map[string]any{"selected_option_index": 1}).AssertOK()
	f.rollBackEnded(t)
	f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": plan.ID, "status": models.PlanStatusExecuted})

	f.simulateClock(t, "21:00")
	f.rollBackEnded(t)
	f.client.AssertDatabaseHas("agent_action_plans", db.Values{"id": plan.ID, "status": models.PlanStatusRolledBack})
	f.client.AssertDatabaseHas("menu_items", db.Values{"id": f.pastry.ID, "active_price": 32000})
}

func (f stagingFixture) rollBackEnded(t *testing.T) {
	t.Helper()
	if _, err := actions.RollbackPromotions(f.client.Context(), false); err != nil {
		t.Fatal(err)
	}
}

func TestDemoScenarioKeepsTheClockDuringTheDay(t *testing.T) {
	f := newDemoFixture(t, 16)
	f.reset(t, rainyTuesday)
	f.assertStoreTime(t, f.now)
}

func TestStoreRulesAreConfigurable(t *testing.T) {
	client := newWeatherClient(t, map[string]string{
		"STORE_MAX_DISCOUNT_PCT": "20",
		"CLEARANCE_WINDOW_HOURS": "2",
	})
	now := travelToAfternoon(t, client)
	fakeForecast(client, forecast(65))
	pastry, beverage, batch := seedTestMenuAndBatch(t, client.Context())
	f := stagingFixture{client: client, now: now, pastry: pastry, beverage: beverage, batch: batch}
	queued := queuetest.New(client)
	soon := f.addBatch(t, beverage.ID, now.Add(time.Hour))

	assertAnalyzed(t, f, queued, f.startRun(t), soon.ID)

	// 24,000 is 25% below the base price...
	problems, err := actions.ValidateGuardrails(client.Context(), &models.InventoryBatch{MenuItem: &pastry},
		map[string]any{"strategy_type": "MARKDOWN", "proposed_price": 24000.0})
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 1 || problems[0] != "Diskon melebihi batas maksimal 20%." {
		t.Errorf("expected the 20%% limit to apply, got %v", problems)
	}
}

func TestInvalidStoreRulesAreReported(t *testing.T) {
	for name, value := range map[string]string{
		"STORE_MAX_DISCOUNT_PCT": "100",
		"CLEARANCE_WINDOW_HOURS": "0",
		"CLEARANCE_HOURS":        "15,21",
	} {
		env := config.NewEnv(map[string]string{name: value})
		services.New(env, nil)
		if env.Err() == nil {
			t.Errorf("expected %s=%s to be refused", name, value)
		}
	}
}
