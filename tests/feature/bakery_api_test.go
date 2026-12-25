package feature_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/numeric"

	"app/actions"
	"app/models"
	"app/tests"
)

func seedTestMenuAndBatch(t *testing.T, ctx context.Context) (models.MenuItem, models.MenuItem, models.InventoryBatch) {
	t.Helper()
	now, loc, err := actions.JakartaNow(ctx)
	if err != nil {
		t.Fatal(err)
	}

	pastry := models.MenuItem{
		SKUCode:       "PST-TEST",
		Name:          "Almond Croissant",
		Category:      models.CategoryPastry,
		BasePrice:     numeric.FromInt(32000),
		ActivePrice:   numeric.FromInt(32000),
		UnitCOGS:      numeric.FromInt(14000),
		PackagingCost: numeric.FromInt(3000),
		IsPerishable:  true,
	}
	if err := model.Create(ctx, &pastry); err != nil {
		t.Fatal(err)
	}

	beverage := models.MenuItem{
		SKUCode:       "BEV-TEST",
		Name:          "Iced Americano",
		Category:      models.CategoryBeverages,
		BasePrice:     numeric.FromInt(25000),
		ActivePrice:   numeric.FromInt(25000),
		UnitCOGS:      numeric.FromInt(6000),
		PackagingCost: numeric.FromInt(2500),
		IsPerishable:  false,
	}
	if err := model.Create(ctx, &beverage); err != nil {
		t.Fatal(err)
	}

	batch := models.InventoryBatch{
		SKUID:        pastry.ID,
		InitialQty:   24,
		RemainingQty: 14,
		UnitCogs:     numeric.FromInt(14000),
		BakedAt:      time.Date(now.Year(), now.Month(), now.Day(), 7, 0, 0, 0, loc),
		ExpiresAt:    now.Add(4 * time.Hour),
		Status:       models.StatusActive,
	}
	if err := model.Create(ctx, &batch); err != nil {
		t.Fatal(err)
	}

	return pastry, beverage, batch
}

func TestExpiringBatchesReturnsActiveExpiringRows(t *testing.T) {
	client := tests.New(t)
	pastry, _, batch := seedTestMenuAndBatch(t, client.Context())

	resp := client.GetJSON("/api/tools/expiring-batches?hours_ahead=6").AssertOK()

	var body struct {
		Count int `json:"count"`
		Data  []struct {
			BatchID int64  `json:"batch_id"`
			SKUCode string `json:"sku_code"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(resp.Body), &body); err != nil {
		t.Fatal(err)
	}
	if body.Count != 1 || len(body.Data) != 1 {
		t.Fatalf("expected 1 expiring batch, got count=%d len=%d", body.Count, len(body.Data))
	}
	if body.Data[0].BatchID != batch.ID || body.Data[0].SKUCode != pastry.SKUCode {
		t.Fatalf("unexpected batch item: %+v", body.Data[0])
	}
}

func TestHighMarginPairingsFiltersByMargin(t *testing.T) {
	client := tests.New(t)
	_, beverage, _ := seedTestMenuAndBatch(t, client.Context())

	resp := client.GetJSON("/api/tools/high-margin-pairings?category=beverages&min_margin_pct=60").AssertOK()

	var body struct {
		Data []struct {
			SKUID          int64   `json:"sku_id"`
			GrossMarginPct float64 `json:"gross_margin_pct"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(resp.Body), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Data) != 1 || body.Data[0].SKUID != beverage.ID {
		t.Fatalf("expected beverage %d in pairings, got %+v", beverage.ID, body.Data)
	}
	if body.Data[0].GrossMarginPct <= 60 {
		t.Fatalf("expected gross_margin_pct > 60, got %v", body.Data[0].GrossMarginPct)
	}
}

func TestSimulatePricingGuardrails(t *testing.T) {
	client := newWeatherClient(t, nil)
	travelToAfternoon(t, client)
	fakeForecast(client, forecast(0))
	_, _, batch := seedTestMenuAndBatch(t, client.Context())

	// Diskon 25% (Rp 32.000 -> Rp 24.000) harus lolos guardrail
	okResp := client.PostJSON("/api/tools/simulate-pricing", map[string]any{
		"batch_id":       batch.ID,
		"strategy_type":  "MARKDOWN",
		"proposed_price": 24000,
	}).AssertOK()

	var okBody struct {
		GuardrailPass bool `json:"guardrail_pass"`
	}
	if err := json.Unmarshal([]byte(okResp.Body), &okBody); err != nil {
		t.Fatal(err)
	}
	if !okBody.GuardrailPass {
		t.Fatal("expected 25% markdown to pass guardrails")
	}

	// Diskon >50% (Rp 32.000 -> Rp 10.000) harus gagal guardrail
	failResp := client.PostJSON("/api/tools/simulate-pricing", map[string]any{
		"batch_id":       batch.ID,
		"strategy_type":  "MARKDOWN",
		"proposed_price": 10000,
	}).AssertOK()

	var failBody struct {
		GuardrailPass   bool     `json:"guardrail_pass"`
		GuardrailErrors []string `json:"guardrail_errors"`
	}
	if err := json.Unmarshal([]byte(failResp.Body), &failBody); err != nil {
		t.Fatal(err)
	}
	if failBody.GuardrailPass || len(failBody.GuardrailErrors) == 0 {
		t.Fatalf("expected >50%% discount to fail guardrails, got %+v", failBody)
	}
}

func TestPlanLifecycleStageApproveAndRollback(t *testing.T) {
	client := newWeatherClient(t, nil)
	travelToAfternoon(t, client)
	fakeForecast(client, forecast(65))
	pastry, beverage, batch := seedTestMenuAndBatch(t, client.Context())

	// 1. Stage plan
	stageResp := client.PostJSON("/api/plans/stage", map[string]any{
		"batch_id":          batch.ID,
		"weather_snapshot":  map[string]any{"condition": "HEAVY_RAIN"},
		"velocity_snapshot": map[string]any{"ratio": 0.45},
		"reasoning_summary": "Penjualan melambat saat hujan sore.",
		"proposed_options": []map[string]any{
			{
				"strategy_type":  "MARKDOWN",
				"title":          "Flash Sale Almond Croissant",
				"proposed_price": 24000,
			},
			{
				"strategy_type":  "BUNDLE",
				"title":          "Paket Hujan",
				"proposed_price": 45000,
				"paired_sku_id":  beverage.ID,
			},
		},
	}).AssertStatus(http.StatusCreated)

	var staged struct {
		Data struct {
			ID     int64  `json:"id"`
			Status string `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stageResp.Body), &staged); err != nil {
		t.Fatal(err)
	}
	if staged.Data.Status != string(models.PlanStatusPendingApproval) {
		t.Fatalf("expected pending_approval, got %s", staged.Data.Status)
	}

	// 2. Approve plan -> langsung eksekusi promo & ubah active_price
	approveURL := fmt.Sprintf("/api/plans/%d/approve", staged.Data.ID)
	client.PostJSON(approveURL, map[string]any{
		"selected_option_index": 0,
		"send_promo_webhook":    true,
	}).AssertOK()

	updatedPastry, err := model.Find[models.MenuItem](client.Context(), pastry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updatedPastry.ActivePrice.Float64() != 24000 {
		t.Fatalf("expected active_price 24000 after approve, got %v", updatedPastry.ActivePrice.Float64())
	}

	// 3. Approve ulang harus ditolak 409 Conflict
	client.PostJSON(approveURL, map[string]any{}).AssertStatus(http.StatusConflict)

	// 4. Rollback langsung lewat action (sama seperti yang dipanggil scheduler)
	rolledBack, err := actions.RollbackPromotions(client.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(rolledBack) != 1 {
		t.Fatalf("expected 1 rolled back promo, got %v", rolledBack)
	}

	restoredPastry, err := model.Find[models.MenuItem](client.Context(), pastry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if restoredPastry.ActivePrice.Float64() != 32000 {
		t.Fatalf("expected active_price restored to 32000, got %v", restoredPastry.ActivePrice.Float64())
	}

	plan, err := model.Find[models.AgentActionPlan](client.Context(), staged.Data.ID)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Status != models.PlanStatusRolledBack {
		t.Fatalf("expected plan status rolled_back, got %s", plan.Status)
	}
}

func TestPosSimulateSaleDeductsStockFIFO(t *testing.T) {
	client := tests.New(t)
	pastry, _, batch := seedTestMenuAndBatch(t, client.Context())

	// Jual 14 unit -> menghabiskan seluruh batch & mengubah status jadi cleared
	client.PostJSON("/api/pos/simulate-sale", map[string]any{
		"sku_id": pastry.ID,
		"qty":    14,
	}).AssertStatus(http.StatusCreated)

	updatedBatch, err := model.Find[models.InventoryBatch](client.Context(), batch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updatedBatch.RemainingQty != 0 || updatedBatch.Status != models.StatusCleared {
		t.Fatalf("expected batch cleared with 0 remaining, got remaining=%d status=%s", updatedBatch.RemainingQty, updatedBatch.Status)
	}

	// Jual lagi 1 unit saat stok habis -> harus 422
	client.PostJSON("/api/pos/simulate-sale", map[string]any{
		"sku_id": pastry.ID,
		"qty":    1,
	}).AssertStatus(http.StatusUnprocessableEntity)
}

func TestPosSimulateSaleTakesOlderBatchOnSameExpiry(t *testing.T) {
	client := tests.New(t)
	pastry, _, older := seedTestMenuAndBatch(t, client.Context())
	newer := models.InventoryBatch{
		SKUID:        pastry.ID,
		InitialQty:   14,
		RemainingQty: 14,
		UnitCogs:     older.UnitCogs,
		BakedAt:      older.BakedAt,
		ExpiresAt:    older.ExpiresAt,
		Status:       models.StatusActive,
	}
	if err := model.Create(client.Context(), &newer); err != nil {
		t.Fatal(err)
	}

	client.PostJSON("/api/pos/simulate-sale", map[string]any{"sku_id": pastry.ID, "qty": 3}).AssertStatus(http.StatusCreated)

	client.AssertDatabaseHas("inventory_batches", db.Values{"id": older.ID, "remaining_qty": 11})
	client.AssertDatabaseHas("inventory_batches", db.Values{"id": newer.ID, "remaining_qty": 14})
}

func TestExecutionAuditLogIsImmutable(t *testing.T) {
	client := tests.New(t)
	log := models.ExecutionAuditLog{
		ActorType:  models.ActorAgent,
		ActionName: "test_immutable",
	}
	if err := model.Create(client.Context(), &log); err != nil {
		t.Fatal(err)
	}

	err := model.Update(client.Context(), &log, db.Values{"action_name": "tampered"})
	if !errors.Is(err, models.ErrAuditLogImmutableUpdate) {
		t.Fatalf("expected ErrAuditLogImmutableUpdate, got %v", err)
	}

	err = model.Delete(client.Context(), &log)
	if !errors.Is(err, models.ErrAuditLogImmutableDelete) {
		t.Fatalf("expected ErrAuditLogImmutableDelete, got %v", err)
	}
}
