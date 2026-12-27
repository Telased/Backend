package feature_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/numeric"

	"app/actions"
	"app/models"
	"app/tests"
)

type velocityResponse struct {
	SKUID             int64   `json:"sku_id"`
	LookbackHours     int     `json:"lookback_hours"`
	TodayUnitsSold    int64   `json:"today_units_sold"`
	CurrentHourlyRate float64 `json:"current_hourly_rate"`
	HistoricalAvgRate float64 `json:"historical_avg_rate"`
	VelocityRatio     float64 `json:"velocity_ratio"`
	SampleDays        int     `json:"sample_days"`
}

func travelToAfternoon(t *testing.T, client *laraveltest.Client) time.Time {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, time.December, 25, 15, 0, 0, 0, loc)
	client.TravelTo(now)
	return now
}

func recordSale(t *testing.T, client *laraveltest.Client, skuID, qty int64, soldAt time.Time) {
	t.Helper()
	sale := models.PosTransaction{
		SKUID:         skuID,
		QTY:           qty,
		UnitPriceSold: numeric.FromInt(32000),
		SoldAt:        soldAt,
	}
	if err := model.Create(client.Context(), &sale); err != nil {
		t.Fatal(err)
	}
}

func getVelocity(t *testing.T, client *laraveltest.Client, skuID int64) velocityResponse {
	t.Helper()
	resp := client.GetJSON(fmt.Sprintf("/api/tools/sales-velocity?sku_id=%d&lookback_hours=3", skuID)).AssertOK()

	var velocity velocityResponse
	if err := json.Unmarshal([]byte(resp.Body), &velocity); err != nil {
		t.Fatal(err)
	}
	return velocity
}

func TestSalesVelocityUsesSameLocalWindow(t *testing.T) {
	client := tests.New(t)
	now := travelToAfternoon(t, client)
	pastry, beverage, _ := seedTestMenuAndBatch(t, client.Context())

	for _, days := range []int{7, 14} {
		day := now.AddDate(0, 0, -days)
		recordSale(t, client, pastry.ID, 6, day.Add(-time.Hour))
		recordSale(t, client, pastry.ID, 100, day.Add(5*time.Hour))
	}
	recordSale(t, client, pastry.ID, 3, now.Add(-time.Hour))

	recordSale(t, client, pastry.ID, 100, now.AddDate(0, 0, -7))
	recordSale(t, client, beverage.ID, 50, now.Add(-time.Hour))
	recordSale(t, client, beverage.ID, 50, now.AddDate(0, 0, -7).Add(-time.Hour))

	want := velocityResponse{
		SKUID:             pastry.ID,
		LookbackHours:     3,
		TodayUnitsSold:    3,
		CurrentHourlyRate: 1,
		HistoricalAvgRate: 2,
		VelocityRatio:     0.5,
		SampleDays:        2,
	}
	if got := getVelocity(t, client, pastry.ID); got != want {
		t.Fatalf("expected %+v, got %+v", want, got)
	}
}

func TestSalesVelocityCountsWeeksWithoutSales(t *testing.T) {
	client := tests.New(t)
	now := travelToAfternoon(t, client)
	pastry, beverage, _ := seedTestMenuAndBatch(t, client.Context())

	recordSale(t, client, beverage.ID, 1, now.AddDate(0, 0, -14).Add(-6*time.Hour))
	recordSale(t, client, pastry.ID, 6, now.AddDate(0, 0, -7).Add(-time.Hour))

	got := getVelocity(t, client, pastry.ID)
	if got.SampleDays != 2 || got.HistoricalAvgRate != 1 || got.VelocityRatio != 0 {
		t.Fatalf("expected the empty week to count as zero, got %+v", got)
	}
}

func TestSalesVelocityWithoutHistory(t *testing.T) {
	client := tests.New(t)
	travelToAfternoon(t, client)
	pastry, _, _ := seedTestMenuAndBatch(t, client.Context())

	got := getVelocity(t, client, pastry.ID)
	if got.VelocityRatio != 1 || got.SampleDays != 0 {
		t.Fatalf("expected ratio 1 without samples, got %+v", got)
	}
}

func TestSalesVelocityIgnoresSalesOlderThanEightWeeks(t *testing.T) {
	client := tests.New(t)
	now := travelToAfternoon(t, client)
	pastry, _, _ := seedTestMenuAndBatch(t, client.Context())

	recordSale(t, client, pastry.ID, 24, now.AddDate(0, 0, -7).Add(-time.Hour))
	recordSale(t, client, pastry.ID, 240, now.AddDate(0, 0, -7*9).Add(-time.Hour))

	got := getVelocity(t, client, pastry.ID)
	if got.SampleDays != 8 || got.HistoricalAvgRate != 1 {
		t.Fatalf("expected 8 samples averaging 1 per hour, got %+v", got)
	}
}

func TestSalesVelocityRejectsLookbackOutOfRange(t *testing.T) {
	client := tests.New(t)

	for _, hours := range []int{0, 13} {
		if _, err := actions.SalesVelocity(client.Context(), 1, hours); err == nil {
			t.Errorf("expected lookback of %d hours to be rejected", hours)
		}
	}
	if _, err := actions.SalesVelocity(client.Context(), 1, 12); err != nil {
		t.Errorf("expected lookback of 12 hours to be accepted, got %v", err)
	}
}
