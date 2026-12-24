package migrations

import (
	"context"

	"go.laravel.com/schema"
)

func createActivePromotionsTable(ctx context.Context) error {
	return schema.Create(ctx, "active_promotions", func(table *schema.Blueprint) {
		table.ID()
		table.ForeignID("plan_id").Unique().References("agent_action_plans").RestrictOnDelete()
		table.Enum("promo_type", "bundle", "markdown")
		table.String("title").Length(150)
		table.ForeignID("primary_sku_id").References("menu_items").RestrictOnDelete()
		table.ForeignID("paired_sku_id").Nullable().References("menu_items").RestrictOnDelete()
		table.Decimal("original_price", 12, 2)
		table.Decimal("promo_price", 12, 2)
		table.Boolean("is_active").Default(true)
		table.TimestampTZ("starts_at").UseCurrent()
		table.TimestampTZ("revert_at")

		table.Index("is_active", "revert_at").Name("idx_promos_rollback")
	})
}
