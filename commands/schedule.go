package commands

import (
	"context"
	"errors"
	"log/slog"

	"go.laravel.com/schedule"

	"app/actions"
	"app/jobs"
)

func Schedule(ctx context.Context, s *schedule.Schedule) {
	s.Command("inspire").Hourly()

	s.Call("rollback-expired-promotions", func(ctx context.Context) error {
		_, err := actions.RollbackPromotions(ctx, false)
		return err
	}).EveryMinute()

	s.Call("close-stale-plans", actions.CloseStalePlans).EveryMinute()

	// 15:00 and 17:00 WIB, because the scheduler uses UTC...
	s.Call("clearance-analysis", RunScheduledClearance).TwiceDaily(8, 10)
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
