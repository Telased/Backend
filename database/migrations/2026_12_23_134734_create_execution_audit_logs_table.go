package migrations

import (
	"context"

	"go.laravel.com/schema"
)

func createExecutionAuditLogsTable(ctx context.Context) error {
	return schema.Create(ctx, "execution_audit_logs", func(table *schema.Blueprint) {
		table.ID()
		table.ForeignID("plan_id").Nullable().References("agent_action_plans").NullOnDelete()
		table.Enum("actor_type", "agent", "human", "system_scheduler")
		table.String("action_name").Length(100)
		table.JSON("tool_input").Nullable()
		table.JSON("tool_output").Nullable()
		table.JSON("before_state").Nullable()
		table.JSON("after_state").Nullable()
		table.TimestampTZ("created_at").UseCurrent()

		table.Index("plan_id", "created_at").Name("idx_audit_plan_created")
	})
}
