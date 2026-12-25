package actions

import (
	"context"
	"fmt"
	"math"
	"time"

	"go.laravel.com/db"
)

const (
	velocityHistoryWeeks = 8
	maxLookbackHours     = 12
)

type Velocity struct {
	SKUID             int64   `json:"sku_id"`
	LookbackHours     int     `json:"lookback_hours"`
	TodayUnitsSold    int64   `json:"today_units_sold"`
	CurrentHourlyRate float64 `json:"current_hourly_rate"`
	HistoricalAvgRate float64 `json:"historical_avg_rate"`
	VelocityRatio     float64 `json:"velocity_ratio"`
	SampleDays        int     `json:"sample_days"`

	UnroundedHistoricalRate float64 `json:"-"`
}

func SalesVelocity(ctx context.Context, skuID int64, lookbackHours int) (Velocity, error) {
	if lookbackHours < 1 || lookbackHours > maxLookbackHours {
		return Velocity{}, fmt.Errorf("lookback hours must be between 1 and %d, got %d", maxLookbackHours, lookbackHours)
	}

	now, _, err := JakartaNow(ctx)
	if err != nil {
		return Velocity{}, err
	}
	windowStart := now.Add(-time.Duration(lookbackHours) * time.Hour)

	todayQty, err := db.Table("pos_transactions").
		WhereEq("sku_id", skuID).
		WhereBetween("sold_at", windowStart, now).
		Sum[int64](ctx, "qty")
	if err != nil {
		return Velocity{}, fmt.Errorf("sum current sales: %w", err)
	}

	historicalQty, sampleDays, err := historicalSales(ctx, skuID, windowStart, now)
	if err != nil {
		return Velocity{}, err
	}

	currentRate := float64(todayQty) / float64(lookbackHours)
	historicalRate := 0.0
	if sampleDays > 0 {
		historicalRate = float64(historicalQty) / float64(sampleDays) / float64(lookbackHours)
	}

	ratio := 1.0
	if historicalRate > 0 {
		ratio = round2(currentRate / historicalRate)
	}

	return Velocity{
		SKUID:             skuID,
		LookbackHours:     lookbackHours,
		TodayUnitsSold:    todayQty,
		CurrentHourlyRate: round2(currentRate),
		HistoricalAvgRate: round2(historicalRate),
		VelocityRatio:     ratio,
		SampleDays:        sampleDays,

		UnroundedHistoricalRate: historicalRate,
	}, nil
}

func historicalSales(ctx context.Context, skuID int64, windowStart, windowEnd time.Time) (int64, int, error) {
	firstSale, err := db.Table("pos_transactions").Min[*time.Time](ctx, "sold_at")
	if err != nil {
		return 0, 0, fmt.Errorf("find first sale: %w", err)
	}
	if firstSale == nil {
		return 0, 0, nil
	}

	var totalQty int64
	samples := 0
	for week := 1; week <= velocityHistoryWeeks; week++ {
		start := windowStart.AddDate(0, 0, -7*week)
		end := windowEnd.AddDate(0, 0, -7*week)
		if !end.After(*firstSale) {
			break
		}

		qty, err := db.Table("pos_transactions").
			WhereEq("sku_id", skuID).
			WhereGe("sold_at", start).
			WhereLt("sold_at", end).
			Sum[int64](ctx, "qty")
		if err != nil {
			return 0, 0, fmt.Errorf("sum sales %d weeks ago: %w", week, err)
		}

		totalQty += qty
		samples++
	}

	return totalQty, samples, nil
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
