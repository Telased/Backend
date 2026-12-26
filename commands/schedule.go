package commands

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"go.laravel.com/schedule"

	"app/actions"
	"app/jobs"
	"app/services"
)

func Schedule(ctx context.Context, s *schedule.Schedule) {
	s.Command("inspire").Hourly()

	s.Call("rollback-expired-promotions", func(ctx context.Context) error {
		_, err := actions.RollbackPromotions(ctx, false)
		return err
	}).EveryMinute()

	s.Call("close-stale-plans", actions.CloseStalePlans).EveryMinute()

	s.Call("clearance-analysis", RunScheduledClearance).Cron(clearanceCron(services.From(ctx).Store.ClearanceHours))
}

// clearanceCron converts hours in WIB to the scheduler's UTC.
func clearanceCron(hours []int) string {
	utc := make([]string, len(hours))
	for i, hour := range hours {
		utc[i] = strconv.Itoa((hour + 24 - 7) % 24)
	}
	return fmt.Sprintf("0 %s * * *", strings.Join(utc, ","))
}

func RunScheduledClearance(ctx context.Context) error {
	planIDs, err := jobs.DispatchClearance(ctx)
	if errors.Is(err, actions.ErrStoreClosed) {
		slog.InfoContext(ctx, "The clearance analysis was skipped because the store is closed.")
		return nil
	}
	if err != nil {
		return err
	}
	slog.InfoContext(ctx, "The clearance analysis was queued.", "plan_ids", planIDs)
	return nil
}
