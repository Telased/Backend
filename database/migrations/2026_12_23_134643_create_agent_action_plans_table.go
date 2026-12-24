package migrations

import (
	"context"

	"go.laravel.com/schema"
)

func createAgentActionPlansTable(ctx context.Context) error {
	return schema.Create(ctx, "agent_action_plans", func(table *schema.Blueprint) {
		table.ID()
		table.ForeignID("batch_id").References("inventory_batches").RestrictOnDelete()
		table.Enum("status", "analyzing", "pending_approval", "approved", "modified_and_approved", "rejected", "executed", "rolled_back").Default("analyzing")
		table.JSON("weather_snapshot").Default("{}")
		table.JSON("velocity_snapshot").Default("{}")
		table.Text("reasoning_summary").Nullable()
		table.JSON("proposed_options").Default("[]")
		table.JSON("selected_payload").Nullable()
		table.Text("rejection_reason").Nullable()
		table.TimestampTZ("revert_at").Nullable()
		table.TimestampTZ("decided_at").Nullable()
		table.TimestampsTZ()

		table.Index("status", "created_at").Name("idx_plans_status_created")
	})
}
