package actions

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.laravel.com/cache"
	"go.laravel.com/date"
)

const (
	clockOffsetKey = "demo:clock_offset"
	// A forgotten demo clock must not keep deciding real opening hours the next day...
	clockOffsetLifetime = 12 * time.Hour
)

// JakartaNow is the store's time, which a demo can move with SetStoreClock. Opening hours, expiry, sales, and promos
// follow it. Use date.Now for what really elapses, such as how long an analysis has been running.
func JakartaNow(ctx context.Context) (time.Time, *time.Location, error) {
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		return time.Time{}, nil, fmt.Errorf("load Asia/Jakarta location: %w", err)
	}

	offset, _, err := cache.Get[int64](ctx, clockOffsetKey)
	if err != nil {
		slog.WarnContext(ctx, "The demo clock couldn't be read.", "error", err)
		offset = 0
	}
	return date.Now(ctx).Add(time.Duration(offset)).In(loc), loc, nil
}

// SetStoreClock moves the store's time to now, from where it keeps running.
func SetStoreClock(ctx context.Context, now time.Time) error {
	return cache.Put(ctx, clockOffsetKey, int64(now.Sub(date.Now(ctx))), clockOffsetLifetime)
}

func ResetStoreClock(ctx context.Context) error {
	return cache.Forget(ctx, clockOffsetKey)
}
