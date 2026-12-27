package feature_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/numeric"

	"app/actions"
	"app/models"
	"app/weather"
)

const approvalCardsPath = "/api/approval-cards"

type approvalCard struct {
	PlanID      int64     `json:"plan_id"`
	StagedAt    time.Time `json:"staged_at"`
	CurrentAsOf time.Time `json:"current_as_of"`
	Risk        struct {
		BatchID      int64     `json:"batch_id"`
		SKUID        int64     `json:"sku_id"`
		SKUCode      string    `json:"sku_code"`
		Name         string    `json:"name"`
		UnitsAtRisk  int64     `json:"units_at_risk"`
		HoursLeft    float64   `json:"hours_left"`
		COGSAtRiskRp float64   `json:"cogs_at_risk_rp"`
		ExpiresAt    time.Time `json:"expires_at"`
		IsCurrent    bool      `json:"is_current"`
	} `json:"risk"`
	Weather          map[string]any       `json:"weather"`
	Velocity         map[string]any       `json:"velocity"`
	ReasoningSummary string               `json:"reasoning_summary"`
	Options          []approvalCardOption `json:"options"`
	ZeroActionNetRp  *float64             `json:"zero_action_net_rp"`
	RevertAt         *time.Time           `json:"revert_at"`
}

type approvalCardOption struct {
	Index         int     `json:"index"`
	IsRecommended bool    `json:"is_recommended"`
	StrategyType  string  `json:"strategy_type"`
	Title         string  `json:"title"`
	ProposedPrice float64 `json:"proposed_price"`
	PairedSKUID   *int64  `json:"paired_sku_id"`
	PairedName    *string `json:"paired_name"`
	PromoMessage  string  `json:"promo_message"`
	PriceChange   *struct {
		From          float64 `json:"from"`
		To            float64 `json:"to"`
		FromIsCurrent bool    `json:"from_is_current"`
	} `json:"price_change"`
	Projection *simulationResponse `json:"projection"`
}

func (f stagingFixture) approvalCards(t *testing.T) []approvalCard {
	t.Helper()
	resp := f.client.GetJSON(approvalCardsPath).AssertOK()
	var body struct {
		Data []approvalCard `json:"data"`
	}
	if err := json.Unmarshal([]byte(resp.Body), &body); err != nil {
		t.Fatal(err)
	}
	if body.Data == nil {
		t.Fatalf("expected data to be a list, got %s", resp.Body)
	}
	return body.Data
}

func (f stagingFixture) update(t *testing.T, record any, values db.Values) {
	t.Helper()
	var err error
	switch record := record.(type) {
	case *models.InventoryBatch:
		err = model.Update(f.client.Context(), record, values)
	case *models.MenuItem:
		err = model.Update(f.client.Context(), record, values)
	case *models.AgentActionPlan:
		err = model.Update(f.client.Context(), record, values)
	default:
		t.Fatalf("unexpected record %T", record)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestApprovalCardShowsTheStagedPlan(t *testing.T) {
	f := newStagingFixture(t, 65)
	recordSale(t, f.client, f.pastry.ID, 3, f.now.AddDate(0, 0, -7).Add(-time.Hour))
	recordSale(t, f.client, f.pastry.ID, 3, f.now.Add(-time.Hour))
	plan := f.stage(t, f.input(f.bundle(), f.markdown()))

	cards := f.approvalCards(t)

	if len(cards) != 1 {
		t.Fatalf("expected one card, got %+v", cards)
	}
	card := cards[0]
	if card.PlanID != plan.ID || !card.StagedAt.Equal(f.now) || !card.CurrentAsOf.Equal(f.now) ||
		card.RevertAt == nil || !card.RevertAt.Equal(f.now.Add(6*time.Hour)) {
		t.Errorf("expected plan %d staged at %v, got %+v", plan.ID, f.now, card)
	}
	if risk := card.Risk; risk.BatchID != f.batch.ID || risk.SKUID != f.pastry.ID || risk.SKUCode != "PST-TEST" || risk.Name != "Almond Croissant" ||
		risk.UnitsAtRisk != 14 || risk.HoursLeft != 4 || risk.COGSAtRiskRp != 196000 || !risk.ExpiresAt.Equal(f.batch.ExpiresAt) || !risk.IsCurrent {
		t.Errorf("expected 14 croissants worth 196000 at risk, got %+v", risk)
	}
	if card.Weather["description"] != "HEAVY_RAIN" || card.Weather["weather_status"] != "OK" || card.Velocity["today_units_sold"] != 3.0 {
		t.Errorf("expected the staged snapshots, got %v and %v", card.Weather, card.Velocity)
	}
	if card.ReasoningSummary != "Penjualan melambat saat hujan sore." {
		t.Errorf("expected the reasoning, got %q", card.ReasoningSummary)
	}
	if card.ZeroActionNetRp == nil || *card.ZeroActionNetRp != -132000 {
		t.Errorf("expected doing nothing to lose 132000, got %v", card.ZeroActionNetRp)
	}

	if len(card.Options) != 2 {
		t.Fatalf("expected two options, got %+v", card.Options)
	}
	bundle, markdown := card.Options[0], card.Options[1]
	if !bundle.IsRecommended || bundle.Index != 0 || bundle.StrategyType != "BUNDLE" || bundle.Title != "Paket Hujan" || bundle.ProposedPrice != 45000 ||
		bundle.PairedSKUID == nil || *bundle.PairedSKUID != f.beverage.ID || bundle.PairedName == nil || *bundle.PairedName != "Iced Americano" ||
		bundle.PromoMessage != "Croissant dan kopi hangat!" {
		t.Errorf("expected the recommended bundle first, got %+v", bundle)
	}
	if change := bundle.PriceChange; change == nil || change.From != 57000 || change.To != 45000 || !change.FromIsCurrent {
		t.Errorf("expected the bundle to go from 57000 to 45000, got %+v", change)
	}
	if markdown.IsRecommended || markdown.Index != 1 || markdown.StrategyType != "MARKDOWN" || markdown.PairedSKUID != nil || markdown.PairedName != nil {
		t.Errorf("expected the markdown second, got %+v", markdown)
	}
	if change := markdown.PriceChange; change == nil || change.From != 32000 || change.To != 24000 || !change.FromIsCurrent {
		t.Errorf("expected the markdown to go from 32000 to 24000, got %+v", change)
	}
	for i, option := range card.Options {
		if !reflect.DeepEqual(option.Projection, plan.ProposedOptions[i].Projection) {
			t.Errorf("option %d: expected the staged projection, got %+v", i, option.Projection)
		}
	}
}

func TestApprovalCardSeparatesStagedAndCurrentValues(t *testing.T) {
	client := newWeatherClient(t, nil)
	now := travelToAfternoon(t, client)
	provider := fakeForecast(client, forecast(65))
	pastry, beverage, batch := seedTestMenuAndBatch(t, client.Context())
	f := stagingFixture{client: client, now: now, pastry: pastry, beverage: beverage, batch: batch}
	plan := f.stage(t, f.input(f.markdown(), f.bundle()))

	f.client.Travel(time.Hour)
	f.update(t, &f.batch, db.Values{"remaining_qty": 5})
	f.update(t, &f.pastry, db.Values{"active_price": 24000})
	f.update(t, &f.beverage, db.Values{"active_price": 20000})
	card := f.approvalCards(t)[0]

	provider.AssertSentCount(1)
	if !card.StagedAt.Equal(now) || !card.CurrentAsOf.Equal(now.Add(time.Hour)) {
		t.Errorf("expected values staged at %v and read an hour later, got %v and %v", now, card.StagedAt, card.CurrentAsOf)
	}
	if card.Risk.UnitsAtRisk != 5 || card.Risk.HoursLeft != 3 || card.Risk.COGSAtRiskRp != 70000 {
		t.Errorf("expected the current stock at risk, got %+v", card.Risk)
	}
	if card.Options[0].PriceChange.From != 24000 || card.Options[1].PriceChange.From != 44000 {
		t.Errorf("expected the current prices, got %+v and %+v", card.Options[0].PriceChange, card.Options[1].PriceChange)
	}
	if !reflect.DeepEqual(card.Options[0].Projection, plan.ProposedOptions[0].Projection) {
		t.Errorf("expected the staged projection, got %+v", card.Options[0].Projection)
	}
}

func TestApprovalCardsListOpenPlansByExpiry(t *testing.T) {
	f := newStagingFixture(t, 65)
	closing := f.now.Add(6 * time.Hour)
	if cards := f.approvalCards(t); len(cards) != 0 {
		t.Fatalf("expected no cards, got %+v", cards)
	}

	last := f.addPendingPlan(t, f.batch.ID, &closing)
	first := f.addPendingPlan(t, f.addBatch(t, f.beverage.ID, f.now.Add(time.Hour)).ID, nil)
	f.addPendingPlan(t, f.batch.ID, &f.now)
	f.addPendingPlan(t, f.addBatch(t, f.beverage.ID, f.now).ID, &closing)
	f.addPlan(t, f.batch.ID, models.PlanStatusAnalyzing)
	f.addPlan(t, f.batch.ID, models.PlanStatusRejected)

	var planIDs []int64
	for _, card := range f.approvalCards(t) {
		planIDs = append(planIDs, card.PlanID)
	}
	if want := []int64{first.ID, last.ID}; !reflect.DeepEqual(planIDs, want) {
		t.Errorf("expected the plans %v, got %v", want, planIDs)
	}
}

func TestApprovalCardsUseTheSameQueriesForAnyNumberOfPlans(t *testing.T) {
	queries := 0
	f := newStagingFixtureWith(t, 65, laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
		options.QueryListener = func(context.Context, db.ExecutedQuery) { queries++ }
	}))
	closing := f.now.Add(6 * time.Hour)
	count := func() int {
		queries = 0
		f.approvalCards(t)
		return queries
	}
	add := func() {
		plan := f.addPendingPlan(t, f.addBatch(t, f.pastry.ID, f.now.Add(time.Hour)).ID, &closing)
		f.update(t, &plan, db.Values{"proposed_options": []map[string]any{f.bundle(), f.markdown()}})
	}

	add()
	one := count()
	add()
	add()
	if three := count(); three != one {
		t.Errorf("expected %d queries for three plans, got %d", one, three)
	}
}

func (f stagingFixture) legacyPlan(t *testing.T, options ...map[string]any) models.AgentActionPlan {
	t.Helper()
	closing := f.now.Add(6 * time.Hour)
	plan := f.addPendingPlan(t, f.batch.ID, &closing)
	f.update(t, &plan, db.Values{"proposed_options": options, "weather_snapshot": map[string]any{"condition": "HEAVY_RAIN"}})
	return plan
}

func TestApprovalCardShowsPlansStagedWithoutProjections(t *testing.T) {
	f := newStagingFixture(t, 65)
	f.legacyPlan(t,
		map[string]any{"title": "Diskon", "proposed_price": 24000},
		map[string]any{"strategy_type": "bundle", "title": "Paket", "proposed_price": 45000, "bundle_sku_id": f.beverage.ID},
		map[string]any{"strategy_type": "BUNDLE", "title": "Paket", "proposed_price": 45000, "paired_sku_id": -1},
		nil,
	)

	card := f.approvalCards(t)[0]

	if card.ZeroActionNetRp != nil || card.Weather["condition"] != "HEAVY_RAIN" || card.Velocity == nil || len(card.Options) != 4 {
		t.Fatalf("expected a card without projections, got %+v", card)
	}
	if option := card.Options[0]; option.StrategyType != "MARKDOWN" || option.Projection != nil || option.PriceChange == nil || option.PriceChange.From != 32000 {
		t.Errorf("expected a markdown from 32000, got %+v", option)
	}
	if option := card.Options[1]; option.StrategyType != "BUNDLE" || option.PairedSKUID == nil || *option.PairedSKUID != f.beverage.ID || option.PriceChange.From != 57000 {
		t.Errorf("expected a bundle from 57000, got %+v", option)
	}
	if option := card.Options[2]; option.PriceChange != nil {
		t.Errorf("expected no price change for an unknown pair, got %+v", option)
	}
}

func TestBuildApprovalCardNeedsTheBatch(t *testing.T) {
	f := newStagingFixture(t, 65)
	plan := f.legacyPlan(t, f.markdown())

	if _, err := actions.BuildApprovalCard(f.client.Context(), &plan); err == nil {
		t.Error("expected an error without the batch")
	}
	if err := model.Load(f.client.Context(), &plan, "inventory_batch.menu_item"); err != nil {
		t.Fatal(err)
	}
	card, err := actions.BuildApprovalCard(f.client.Context(), &plan)
	if err != nil {
		t.Fatal(err)
	}
	if card.PlanID != plan.ID || len(card.Options) != 1 {
		t.Errorf("expected the card of plan %d, got %+v", plan.ID, card)
	}
}

type planChange struct {
	name string
	path string
	body map[string]any
}

func (f stagingFixture) decisions(planID int64) []planChange {
	return []planChange{
		{"approve", fmt.Sprintf("/api/plans/%d/approve", planID), map[string]any{"selected_option_index": 0}},
		{"modify", fmt.Sprintf("/api/plans/%d/modify", planID), f.markdown()},
	}
}

func (f stagingFixture) records(t *testing.T) [][]map[string]any {
	t.Helper()
	return [][]map[string]any{
		recordsOf[models.AgentActionPlan](t, f), recordsOf[models.MenuItem](t, f), recordsOf[models.InventoryBatch](t, f),
		recordsOf[models.ActivePromotion](t, f), recordsOf[models.ExecutionAuditLog](t, f),
	}
}

func recordsOf[M any](t *testing.T, f stagingFixture) []map[string]any {
	t.Helper()
	found, err := model.Query[M]().OrderBy("id").Get(f.client.Context())
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(found)
	if err != nil {
		t.Fatal(err)
	}
	var records []map[string]any
	if err := json.Unmarshal(encoded, &records); err != nil {
		t.Fatal(err)
	}
	return records
}

// assertRefused sends the change and checks that it left every table as it was.
func (f stagingFixture) assertRefused(t *testing.T, change planChange, status int, message string, errs ...string) {
	t.Helper()
	before := f.records(t)

	resp := f.client.PostJSON(change.path, change.body).AssertStatus(status)

	var body struct {
		Message string   `json:"message"`
		Errors  []string `json:"errors"`
	}
	if err := json.Unmarshal([]byte(resp.Body), &body); err != nil {
		t.Fatal(err)
	}
	if body.Message != message || !reflect.DeepEqual(body.Errors, errs) {
		t.Errorf("%s: expected %q with %q, got %+v", change.name, message, errs, body)
	}
	if after := f.records(t); !reflect.DeepEqual(after, before) {
		t.Errorf("%s: expected nothing to change, got\n%v\ninstead of\n%v", change.name, after, before)
	}
}

func TestApproveAndModifyRefuseUnsellableBatches(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(t *testing.T, f stagingFixture)
		reason  string
	}{
		"cleared": {func(t *testing.T, f stagingFixture) {
			f.update(t, &f.batch, db.Values{"status": models.StatusCleared})
		}, "Batch tidak aktif (status: cleared)."},
		"sold out": {func(t *testing.T, f stagingFixture) {
			f.update(t, &f.batch, db.Values{"remaining_qty": 0})
		}, "Stok batch sudah habis."},
		"expired": {func(t *testing.T, f stagingFixture) {
			f.client.Travel(4 * time.Hour)
		}, "Batch sudah kedaluwarsa."},
		"past revert_at": {func(t *testing.T, f stagingFixture) {
			f.client.Travel(3 * time.Hour)
		}, "Waktu promonya sudah berakhir."},
	} {
		t.Run(name, func(t *testing.T) {
			f := newStagingFixture(t, 65)
			input := f.input(f.markdown(), f.bundle())
			if name == "past revert_at" {
				input["revert_at"] = f.now.Add(3 * time.Hour)
			}
			plan := f.stage(t, input)
			tc.prepare(t, f)

			decisions := f.decisions(plan.ID)
			f.assertRefused(t, decisions[0], http.StatusConflict, "Plan tidak bisa di-approve: "+tc.reason)
			f.assertRefused(t, decisions[1], http.StatusConflict, "Plan tidak bisa dimodifikasi: "+tc.reason)
		})
	}
}

func TestApproveAndModifyRefuseASecondMarkdown(t *testing.T) {
	f := newStagingFixture(t, 65)
	plan := f.stage(t, f.input(f.markdown(), f.bundle()))
	f.addPromotion(t, f.addBatch(t, f.pastry.ID, f.now.Add(24*time.Hour)), models.PromoTypeMarkdown)

	decisions := f.decisions(plan.ID)
	const reason = "Harga produk ini sudah diturunkan oleh promo markdown lain."
	f.assertRefused(t, decisions[0], http.StatusConflict, "Plan tidak bisa di-approve: "+reason)
	f.assertRefused(t, decisions[1], http.StatusConflict, "Plan tidak bisa dimodifikasi: "+reason)

	f.client.PostJSON(decisions[0].path, map[string]any{"selected_option_index": 1}).AssertOK()
	f.client.AssertDatabaseCount("active_promotions", 2)
}

func TestApproveIgnoresPromotionsThatKeepThePrice(t *testing.T) {
	f := newStagingFixture(t, 65)
	plan := f.stage(t, f.input(f.markdown(), f.bundle()))
	f.addPromotion(t, f.addBatch(t, f.pastry.ID, f.now.Add(24*time.Hour)), models.PromoTypeBundle)
	f.addPromotion(t, f.addBatch(t, f.beverage.ID, f.now.Add(24*time.Hour)), models.PromoTypeMarkdown)

	f.client.PostJSON(f.decisions(plan.ID)[0].path, nil).AssertOK()

	f.client.AssertDatabaseHas("menu_items", db.Values{"id": f.pastry.ID, "active_price": 24000})
}

func TestApproveRechecksGuardrails(t *testing.T) {
	f := newStagingFixture(t, 65)
	plan := f.stage(t, f.input(f.markdown(), f.bundle()))
	f.update(t, &f.pastry, db.Values{"base_price": 50000})

	f.assertRefused(t, f.decisions(plan.ID)[0], http.StatusUnprocessableEntity,
		"Plan gagal melewati guardrail backend.", "Diskon melebihi batas maksimal 50%.")
	f.assertRefused(t, planChange{"approve", f.decisions(plan.ID)[0].path, map[string]any{"selected_option_index": 2}},
		http.StatusUnprocessableEntity, "Opsi yang dipilih tidak ditemukan.")
}

func TestApproveTwiceExecutesOnce(t *testing.T) {
	f := newStagingFixture(t, 65)
	plan := f.stage(t, f.input(f.markdown(), f.bundle()))
	decisions := f.decisions(plan.ID)
	f.client.PostJSON(decisions[0].path, decisions[0].body).AssertOK()
	f.update(t, &f.batch, db.Values{"status": models.StatusCleared, "remaining_qty": 0})

	f.assertRefused(t, decisions[0], http.StatusConflict, "Plan tidak bisa di-approve karena status saat ini adalah executed.")
	f.assertRefused(t, decisions[1], http.StatusConflict, "Plan tidak bisa dimodifikasi karena status saat ini adalah executed.")
	f.client.AssertDatabaseCount("active_promotions", 1)
}

func TestApproveAcceptsPlansStagedWithoutProjections(t *testing.T) {
	for name, tc := range map[string]struct {
		option    func(f stagingFixture) map[string]any
		promoType models.PromoType
		original  float64
	}{
		"no strategy": {func(stagingFixture) map[string]any {
			return map[string]any{"title": "Diskon", "proposed_price": 24000}
		}, models.PromoTypeMarkdown, 32000},
		"old bundle key": {func(f stagingFixture) map[string]any {
			return map[string]any{"strategy_type": "bundle", "title": "Paket", "proposed_price": 45000, "bundle_sku_id": f.beverage.ID}
		}, models.PromoTypeBundle, 57000},
	} {
		t.Run(name, func(t *testing.T) {
			f := newStagingFixture(t, 65)
			plan := f.legacyPlan(t, tc.option(f))

			f.client.PostJSON(f.decisions(plan.ID)[0].path, nil).AssertOK()

			promo, err := model.Query[models.ActivePromotion]().WhereEq("plan_id", plan.ID).First(f.client.Context())
			if err != nil {
				t.Fatal(err)
			}
			if promo.PromoType != tc.promoType || promo.OriginalPrice.Float64() != tc.original {
				t.Errorf("expected a %s from %v, got %+v", tc.promoType, tc.original, promo)
			}
		})
	}

	t.Run("no option", func(t *testing.T) {
		f := newStagingFixture(t, 65)
		plan := f.legacyPlan(t, nil)
		f.assertRefused(t, planChange{"approve", f.decisions(plan.ID)[0].path, map[string]any{}}, http.StatusUnprocessableEntity,
			"Plan gagal melewati guardrail backend.", "proposed_price wajib diisi dan harus lebih dari 0.")
	})
}

func (f stagingFixture) auditLogs(t *testing.T, planID int64, action string) []models.ExecutionAuditLog {
	t.Helper()
	logs, err := model.Query[models.ExecutionAuditLog]().
		WhereEq("plan_id", planID).
		WhereEq("action_name", action).
		Get(f.client.Context())
	if err != nil {
		t.Fatal(err)
	}
	return logs
}

func TestDecisionsAreAudited(t *testing.T) {
	for i, tc := range []struct {
		name   string
		action string
		status string
		input  map[string]any
	}{
		{"approve", "approve_plan", "approved", map[string]any{"selected_option_index": 1.0}},
		{"modify", "modify_and_approve_plan", "modified_and_approved", map[string]any{"strategy_type": "MARKDOWN", "proposed_price": 24000.0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStagingFixture(t, 65)
			plan := f.stage(t, f.input(f.bundle(), f.markdown()))
			decision := f.decisions(plan.ID)[i]
			if tc.name == "approve" {
				decision.body["selected_option_index"] = 1
			}

			f.client.PostJSON(decision.path, with(decision.body, "send_promo_webhook", false)).AssertOK()

			logs := f.auditLogs(t, plan.ID, tc.action)
			if len(logs) != 1 {
				t.Fatalf("expected one %s log, got %+v", tc.action, logs)
			}
			log := logs[0]
			if log.ActorType != models.ActorHuman || log.BeforeState.V["status"] != "pending_approval" || log.AfterState.V["status"] != tc.status {
				t.Errorf("expected a human to move the plan from pending_approval to %s, got %+v", tc.status, log)
			}
			for field, want := range tc.input {
				if got := log.ToolInput.V[field]; got != want {
					t.Errorf("expected %s %v, got %v", field, want, got)
				}
			}
			if sent := f.auditLogs(t, plan.ID, "dispatch_promo_webhook"); len(sent) != 0 {
				t.Errorf("expected no webhook, got %+v", sent)
			}
		})
	}
}

func TestModifyStoresTheNewProjection(t *testing.T) {
	f := newStagingFixture(t, 65)
	plan := f.stage(t, f.input(f.bundle(), f.markdown()))
	if err := weather.SetMode(f.client.Context(), weather.ModeSunny); err != nil {
		t.Fatal(err)
	}
	// Selling this well would force the agent to hold...
	recordSale(t, f.client, f.pastry.ID, 12, f.now.AddDate(0, 0, -7).Add(-time.Hour))
	recordSale(t, f.client, f.pastry.ID, 12, f.now.Add(-time.Hour))

	resp := f.client.PostJSON(f.decisions(plan.ID)[1].path, with(f.bundle(), "proposed_price", 48000.004)).AssertOK()

	var body struct {
		Message string `json:"message"`
		Data    struct {
			Status          string `json:"status"`
			SelectedPayload struct {
				ProposedPrice float64             `json:"proposed_price"`
				PairedSKUID   int64               `json:"paired_sku_id"`
				Projection    *simulationResponse `json:"projection"`
			} `json:"selected_payload"`
			ActivePromotion struct {
				PromoPrice string `json:"promo_price"`
			} `json:"active_promotion"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(resp.Body), &body); err != nil {
		t.Fatal(err)
	}
	payload := body.Data.SelectedPayload
	if body.Message != "Plan dimodifikasi, disetujui, dan dieksekusi ke POS." || body.Data.Status != "executed" ||
		payload.ProposedPrice != 48000 || payload.PairedSKUID != f.beverage.ID || body.Data.ActivePromotion.PromoPrice != "48000.00" {
		t.Errorf("expected the bundle to run at 48000, got %s", resp.Body)
	}
	if projection := payload.Projection; projection == nil || projection.ProposedPriceRp != 48000 || projection.OrganicUnits != 14 || !projection.GuardrailPass {
		t.Errorf("expected a projection from the current demand, got %+v", projection)
	}
}

func TestApproveAndModifyLockInTheSameOrder(t *testing.T) {
	lockedTable := regexp.MustCompile("(?i)from [`\"]?(\\w+)")
	for i, name := range []string{"approve", "modify"} {
		t.Run(name, func(t *testing.T) {
			var locked []string
			f := newStagingFixtureWith(t, 65, laraveltest.OptionFunc(func(_ testing.TB, options *laravel.Options) {
				options.QueryListener = func(_ context.Context, q db.ExecutedQuery) {
					if strings.Contains(strings.ToLower(q.SQL), "for update") {
						locked = append(locked, lockedTable.FindStringSubmatch(q.SQL)[1])
					}
				}
			}))
			plan := f.stage(t, f.input(f.markdown(), f.bundle()))
			locked = nil

			decision := f.decisions(plan.ID)[i]
			f.client.PostJSON(decision.path, decision.body).AssertOK()

			if want := []string{"inventory_batches", "agent_action_plans", "menu_items"}; !reflect.DeepEqual(locked, want) {
				t.Errorf("expected the locks %v, got %v", want, locked)
			}
		})
	}
}

func TestModifiedMarkdownChangesTheMenuPrice(t *testing.T) {
	f := newStagingFixture(t, 65)
	plan := f.stage(t, f.input(f.bundle(), f.markdown()))

	f.client.PostJSON(f.decisions(plan.ID)[1].path, with(f.markdown(), "proposed_price", 23999.996)).AssertOK()

	if price := f.client.Find[models.MenuItem](f.pastry.ID).ActivePrice; price.Float64() != numeric.FromInt(24000).Float64() {
		t.Errorf("expected the menu price 24000, got %v", price)
	}
}
