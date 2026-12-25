package migrations

import (
	"context"

	"go.laravel.com/schema"
)

func addAgentOutcomesToActionPlans(ctx context.Context) error {
	return schema.Alter(ctx, "agent_action_plans", func(table *schema.Blueprint) {
		table.Enum(
			"status",
			"analyzing", "pending_approval", "approved", "modified_and_approved", "rejected", "executed", "rolled_back",
			"no_action", "failed",
		).Default("analyzing").Change()
	})
}
