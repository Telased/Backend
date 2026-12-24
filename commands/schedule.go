package commands

import (
	"context"

	"go.laravel.com/schedule"

	"app/actions"
)

func Schedule(ctx context.Context, s *schedule.Schedule) {
	s.Command("inspire").Hourly()

	s.Call("rollback-expired-promotions", func(ctx context.Context) error {
		_, err := actions.RollbackPromotions(ctx, false)
		return err
	}).EveryMinute()
}
