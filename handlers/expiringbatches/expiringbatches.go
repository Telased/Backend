package expiringbatches

import (
	"time"

	"go.laravel.com/web"

	"app/actions"
	"app/services"
)

type Query struct {
	HoursAhead int `json:"hours_ahead"`
}

type Response struct {
	CheckedAt  string                  `json:"checked_at"`
	HoursAhead int                     `json:"hours_ahead"`
	Count      int                     `json:"count"`
	Data       []actions.ExpiringBatch `json:"data"`
}

func Index(r *web.Request) *web.Response {
	query := Query{HoursAhead: services.From(r).Store.ClearanceWindowHours}
	if err := r.QueryInto(&query); err != nil {
		return web.Fail(err)
	}

	now, _, err := actions.JakartaNow(r)
	if err != nil {
		return web.Fail(err)
	}

	batches, err := actions.ExpiringBatches(r, query.HoursAhead)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(Response{
		CheckedAt:  now.Format(time.RFC3339),
		HoursAhead: query.HoursAhead,
		Count:      len(batches),
		Data:       batches,
	})
}
