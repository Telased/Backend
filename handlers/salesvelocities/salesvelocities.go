package salesvelocities

import (
	"math"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"
)

type Query struct {
	SKUID         int64 `json:"sku_id"`
	LookbackHours int   `json:"lookback_hours"`
}

func (q *Query) Rules() validation.Rules {
	return validation.For(q,
		rule.Field(&q.SKUID, rule.Required, rule.Exists("menu_items", "id")),
		rule.Field(&q.LookbackHours, rule.Min(1), rule.Max(12)),
	)
}

type dailySale struct {
	SaleDate string `db:"sale_date"`
	TotalQty int64  `db:"total_qty"`
}

type Response struct {
	SKUID             int64   `json:"sku_id"`
	LookbackHours     int     `json:"lookback_hours"`
	TodayUnitsSold    int64   `json:"today_units_sold"`
	CurrentHourlyRate float64 `json:"current_hourly_rate"`
	HistoricalAvgRate float64 `json:"historical_avg_rate"`
	VelocityRatio     float64 `json:"velocity_ratio"`
	SampleDays        int     `json:"sample_days"`
}

func Index(r *web.Request) *web.Response {
	query := Query{LookbackHours: 3}
	if err := r.QueryInto(&query); err != nil {
		return web.Fail(err)
	}

	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		return web.Fail(err)
	}

	now := date.Now(r).In(loc)
	windowStart := now.Add(-time.Duration(query.LookbackHours) * time.Hour)
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)

	todayQty, err := db.Table("pos_transactions").
		WhereEq("sku_id", query.SKUID).
		WhereBetween("sold_at", windowStart, now).
		Sum[int64](r, "qty")
	if err != nil {
		return web.Fail(err)
	}

	currentHourlyRate := float64(todayQty) / float64(query.LookbackHours)

	// MySQL DAYOFWEEK() returns 1=Sunday..7=Saturday, while Go Weekday() is 0=Sunday..6=Saturday...
	mysqlDOW := int(now.Weekday()) + 1
	startHour := windowStart.Hour()
	endHour := now.Hour()

	historical, err := db.Table("pos_transactions").
		WhereEq("sku_id", query.SKUID).
		WhereLt("sold_at", startOfDay).
		WhereRaw("DAYOFWEEK(sold_at) = ?", mysqlDOW).
		WhereRaw("HOUR(sold_at) BETWEEN ? AND ?", startHour, endHour).
		SelectRaw("DATE(sold_at) as sale_date, SUM(qty) as total_qty").
		GroupBy("sale_date").
		Get[dailySale](r)
	if err != nil {
		return web.Fail(err)
	}

	var totalHistoricalQty int64
	for _, row := range historical {
		totalHistoricalQty += row.TotalQty
	}

	sampleDays := len(historical)
	denom := sampleDays
	if denom == 0 {
		denom = 1
	}

	avgWindowQty := float64(totalHistoricalQty) / float64(denom)
	historicalAvgRate := avgWindowQty / float64(query.LookbackHours)

	velocityRatio := 1.0
	if historicalAvgRate > 0 {
		velocityRatio = round2(currentHourlyRate / historicalAvgRate)
	}

	return web.JSON(Response{
		SKUID:             query.SKUID,
		LookbackHours:     query.LookbackHours,
		TodayUnitsSold:    int64(todayQty),
		CurrentHourlyRate: round2(currentHourlyRate),
		HistoricalAvgRate: round2(historicalAvgRate),
		VelocityRatio:     velocityRatio,
		SampleDays:        sampleDays,
	})
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
