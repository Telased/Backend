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

func TestMultipleActivePromosPosSummaryAndRollback(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()
	pastry, beverage, batch1 := seedTestMenuAndBatch(t, ctx)

	now, loc, err := actions.JakartaNow(ctx)
	if err != nil {
		t.Fatal(err)
	}

	pastry2 := models.MenuItem{
		SKUCode:       "PST-PAC-TEST",
		Name:          "Pain au Chocolat",
		Category:      models.CategoryPastry,
		BasePrice:     numeric.FromInt(28000),
		ActivePrice:   numeric.FromInt(28000),
		UnitCOGS:      numeric.FromInt(12000),
		PackagingCost: numeric.FromInt(3000),
		IsPerishable:  true,
	}
	if err := model.Create(ctx, &pastry2); err != nil {
		t.Fatal(err)
	}
	batch2 := models.InventoryBatch{
		SKUID:        pastry2.ID,
		InitialQty:   20,
		RemainingQty: 8,
		UnitCogs:     numeric.FromInt(12000),
		BakedAt:      time.Date(now.Year(), now.Month(), now.Day(), 7, 30, 0, 0, loc),
		ExpiresAt:    now.Add(5 * time.Hour),
		Status:       models.StatusActive,
	}
	if err := model.Create(ctx, &batch2); err != nil {
		t.Fatal(err)
	}

	pastry3 := models.MenuItem{
		SKUCode:       "PST-CIN-TEST",
		Name:          "Cinnamon Roll",
		Category:      models.CategoryPastry,
		BasePrice:     numeric.FromInt(26000),
		ActivePrice:   numeric.FromInt(26000),
		UnitCOGS:      numeric.FromInt(10500),
		PackagingCost: numeric.FromInt(3000),
		IsPerishable:  true,
	}
	if err := model.Create(ctx, &pastry3); err != nil {
		t.Fatal(err)
	}
	batch3 := models.InventoryBatch{
		SKUID:        pastry3.ID,
		InitialQty:   18,
		RemainingQty: 5,
		UnitCogs:     numeric.FromInt(10500),
		BakedAt:      time.Date(now.Year(), now.Month(), now.Day(), 8, 0, 0, 0, loc),
		ExpiresAt:    now.Add(6 * time.Hour),
		Status:       models.StatusActive,
	}
	if err := model.Create(ctx, &batch3); err != nil {
		t.Fatal(err)
	}

	stageAndApprove := func(batchID int64, primaryOption map[string]any, fallbackOption map[string]any) int64 {
		t.Helper()
		stageResp := client.PostJSON("/api/plans/stage", map[string]any{
			"batch_id":          batchID,
			"weather_snapshot":  map[string]any{"condition": "HEAVY_RAIN"},
			"velocity_snapshot": map[string]any{"ratio": 0.5},
			"reasoning_summary": "Batch berisiko tidak habis terjual.",
			"proposed_options":  []map[string]any{primaryOption, fallbackOption},
		}).AssertStatus(http.StatusCreated)

		var staged struct {
			Data struct {
				ID int64 `json:"id"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(stageResp.Body), &staged); err != nil {
			t.Fatal(err)
		}

		client.PostJSON(fmt.Sprintf("/api/plans/%d/approve", staged.Data.ID), map[string]any{
			"selected_option_index": 0,
			"send_promo_webhook":    false,
		}).AssertOK()

		return staged.Data.ID
	}

	plan1ID := stageAndApprove(batch1.ID,
		map[string]any{
			"strategy_type":  "MARKDOWN",
			"title":          "Markdown Almond Croissant",
			"proposed_price": 24000,
		},
		map[string]any{
			"strategy_type":  "BUNDLE",
			"title":          "Bundle Almond Croissant + Americano",
			"paired_sku_id":  beverage.ID,
			"proposed_price": 45000,
		},
	)
	stageAndApprove(batch2.ID,
		map[string]any{
			"strategy_type":  "BUNDLE",
			"title":          "Bundle Pain au Chocolat + Americano",
			"paired_sku_id":  beverage.ID,
			"proposed_price": 40000,
		},
		map[string]any{
			"strategy_type":  "MARKDOWN",
			"title":          "Markdown Pain au Chocolat",
			"proposed_price": 20000,
		},
	)
	stageAndApprove(batch3.ID,
		map[string]any{
			"strategy_type":  "MARKDOWN",
			"title":          "Markdown Cinnamon Roll",
			"proposed_price": 18000,
		},
		map[string]any{
			"strategy_type":  "BUNDLE",
			"title":          "Bundle Cinnamon Roll + Americano",
			"paired_sku_id":  beverage.ID,
			"proposed_price": 40000,
		},
	)

	promo1, err := model.Query[models.ActivePromotion]().WhereEq("plan_id", plan1ID).First(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// Simulasi penjualan promo 2 unit @ 24.000 = 48.000
	client.PostJSON("/api/pos/simulate-sale", map[string]any{
		"sku_id":   pastry.ID,
		"qty":      2,
		"promo_id": promo1.ID,
	}).AssertStatus(http.StatusCreated)

	menuResp := client.GetJSON("/api/pos/menu").AssertOK()
	var menuBody struct {
		ActivePromotions   []json.RawMessage `json:"active_promotions"`
		RecoveredRevenueRp float64           `json:"recovered_revenue_rp"`
		PromoSoldCount     int64             `json:"promo_sold_count"`
	}
	if err := json.Unmarshal([]byte(menuResp.Body), &menuBody); err != nil {
		t.Fatal(err)
	}
	if len(menuBody.ActivePromotions) != 3 {
		t.Fatalf("expected 3 active promotions, got %d", len(menuBody.ActivePromotions))
	}
	if menuBody.PromoSoldCount != 2 || menuBody.RecoveredRevenueRp != 48000 {
		t.Fatalf("expected promo summary count=2 revenue=48000, got count=%d revenue=%v", menuBody.PromoSoldCount, menuBody.RecoveredRevenueRp)
	}

	// Rollback semua promo sekaligus
	rollbackResp := client.PostJSON("/api/demo/trigger-rollback", map[string]any{
		"force_all": true,
	}).AssertOK()
	var rbBody struct {
		RolledBackPromoIDs []int64 `json:"rolled_back_promo_ids"`
	}
	if err := json.Unmarshal([]byte(rollbackResp.Body), &rbBody); err != nil {
		t.Fatal(err)
	}
	if len(rbBody.RolledBackPromoIDs) != 3 {
		t.Fatalf("expected 3 rolled back promos, got %d", len(rbBody.RolledBackPromoIDs))
	}

	restoredPastry, err := model.Find[models.MenuItem](ctx, pastry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if restoredPastry.ActivePrice.Float64() != 32000 {
		t.Fatalf("expected pastry active_price restored to 32000, got %v", restoredPastry.ActivePrice.Float64())
	}

	restoredPastry3, err := model.Find[models.MenuItem](ctx, pastry3.ID)
	if err != nil {
		t.Fatal(err)
	}
	if restoredPastry3.ActivePrice.Float64() != 26000 {
		t.Fatalf("expected pastry3 active_price restored to 26000, got %v", restoredPastry3.ActivePrice.Float64())
	}
}

func TestLateNightStageRollsRevertAtToNextDay(t *testing.T) {
	client := tests.New(t)
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatal(err)
	}
	lateNight := time.Date(2026, 12, 30, 22, 30, 0, 0, loc)
	client.TravelTo(lateNight)

	_, beverage, batch := seedTestMenuAndBatch(t, client.Context())

	stageResp := client.PostJSON("/api/plans/stage", map[string]any{
		"batch_id":          batch.ID,
		"weather_snapshot":  map[string]any{"condition": "CLEAR"},
		"velocity_snapshot": map[string]any{"ratio": 0.4},
		"reasoning_summary": "Uji demo malam lewat 21:00 WIB.",
		"proposed_options": []map[string]any{
			{"strategy_type": "MARKDOWN", "title": "Late Night Sale", "proposed_price": 24000},
			{"strategy_type": "BUNDLE", "title": "Late Night Bundle", "paired_sku_id": beverage.ID, "proposed_price": 45000},
		},
	}).AssertStatus(http.StatusCreated)

	var staged struct {
		Data struct {
			RevertAt time.Time `json:"revert_at"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stageResp.Body), &staged); err != nil {
		t.Fatal(err)
	}

	wantRevertAt := time.Date(2026, 12, 31, 21, 0, 0, 0, loc)
	if !staged.Data.RevertAt.Equal(wantRevertAt) {
		t.Fatalf("expected revert_at %s, got %s", wantRevertAt.Format(time.RFC3339), staged.Data.RevertAt.Format(time.RFC3339))
	}
}

func TestExpiringBatchesDefaultsToEightHours(t *testing.T) {
	client := tests.New(t)
	pastry, _, _ := seedTestMenuAndBatch(t, client.Context())

	now, loc, err := actions.JakartaNow(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	sevenHourBatch := models.InventoryBatch{
		SKUID:        pastry.ID,
		InitialQty:   10,
		RemainingQty: 5,
		UnitCogs:     numeric.FromInt(14000),
		BakedAt:      time.Date(now.Year(), now.Month(), now.Day(), 8, 0, 0, 0, loc),
		ExpiresAt:    now.Add(7 * time.Hour),
		Status:       models.StatusActive,
	}
	if err := model.Create(client.Context(), &sevenHourBatch); err != nil {
		t.Fatal(err)
	}

	resp := client.GetJSON("/api/tools/expiring-batches").AssertOK()
	var body struct {
		HoursAhead int `json:"hours_ahead"`
		Count      int `json:"count"`
	}
	if err := json.Unmarshal([]byte(resp.Body), &body); err != nil {
		t.Fatal(err)
	}
	if body.HoursAhead != 8 || body.Count != 2 {
		t.Fatalf("expected default hours_ahead=8 with 2 batches, got hours_ahead=%d count=%d", body.HoursAhead, body.Count)
	}
}

func TestSimulatePricingAcceptsPairedSKUIDAlias(t *testing.T) {
	client := tests.New(t)
	_, beverage, batch := seedTestMenuAndBatch(t, client.Context())

	resp := client.PostJSON("/api/tools/simulate-pricing", map[string]any{
		"batch_id":       batch.ID,
		"strategy_type":  "BUNDLE",
		"paired_sku_id":  beverage.ID,
		"proposed_price": 45000,
	}).AssertOK()

	var body struct {
		BaseTotalPriceRp float64 `json:"base_total_price_rp"`
		GuardrailPass    bool    `json:"guardrail_pass"`
	}
	if err := json.Unmarshal([]byte(resp.Body), &body); err != nil {
		t.Fatal(err)
	}
	if body.BaseTotalPriceRp != 57000 || !body.GuardrailPass {
		t.Fatalf("expected base_total=57000 guardrail_pass=true, got %+v", body)
	}
}

func TestPosMultiItemCheckoutCreatesOneOrderAndRollsBackOnShortage(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()
	pastry, beverage, batch := seedTestMenuAndBatch(t, ctx)

	// 2 Almond Croissant (32.000 x 2) + 1 Iced Americano (25.000 x 1) = 89.000 dalam 1 nota
	resp := client.PostJSON("/api/pos/checkout", map[string]any{
		"items": []map[string]any{
			{"sku_id": pastry.ID, "qty": 2},
			{"sku_id": beverage.ID, "qty": 1},
		},
	}).AssertStatus(http.StatusCreated)

	var created struct {
		Order struct {
			ID          int64  `json:"id"`
			ReceiptNo   string `json:"receipt_no"`
			TotalAmount string `json:"total_amount"`
			Items       []struct {
				SKUID   int64  `json:"sku_id"`
				QTY     int64  `json:"qty"`
				OrderID *int64 `json:"order_id"`
			} `json:"items"`
		} `json:"order"`
	}
	if err := json.Unmarshal([]byte(resp.Body), &created); err != nil {
		t.Fatal(err)
	}
	if created.Order.ReceiptNo == "" {
		t.Fatal("expected non-empty receipt_no")
	}
	if created.Order.TotalAmount != "89000.00" && created.Order.TotalAmount != "89000" {
		t.Fatalf("expected total_amount 89000, got %q", created.Order.TotalAmount)
	}
	if len(created.Order.Items) != 2 {
		t.Fatalf("expected 2 items in receipt, got %d", len(created.Order.Items))
	}

	// Stok batch berkurang 2 (14 -> 12)
	client.AssertDatabaseHas("inventory_batches", db.Values{"id": batch.ID, "remaining_qty": 12})

	// Detail nota bisa diakses lewat GET /api/pos/orders/{order}
	client.GetJSON(fmt.Sprintf("/api/pos/orders/%d", created.Order.ID)).AssertOK()

	// Jika 1 item di keranjang melebihi stok (sisa 12, minta 20), seluruh nota batal (atomic rollback)
	client.PostJSON("/api/pos/checkout", map[string]any{
		"items": []map[string]any{
			{"sku_id": beverage.ID, "qty": 1},
			{"sku_id": pastry.ID, "qty": 20},
		},
	}).AssertStatus(http.StatusUnprocessableEntity)

	// Stok pastry tetap 12 dan jumlah order tetap 1
	client.AssertDatabaseHas("inventory_batches", db.Values{"id": batch.ID, "remaining_qty": 12})
	client.AssertDatabaseCount("pos_orders", 1)
}
