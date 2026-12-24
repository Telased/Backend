package migrations

import (
	"context"

	"go.laravel.com/schema"
)

func createInventoryBatchesTable(ctx context.Context) error {
	return schema.Create(ctx, "inventory_batches", func(table *schema.Blueprint) {
		table.ID()
		table.ForeignID("sku_id").References("menu_items").CascadeOnDelete()
		table.Integer("initial_qty")
		table.Integer("remaining_qty")
		table.Decimal("unit_cogs", 12, 2)
		table.TimestampTZ("baked_at")
		table.TimestampTZ("expires_at")
		table.Enum("status", "active", "cleared", "expired").Default("active")

		table.Index("status", "expires_at").Name("idx_batches_active_expiry")
	})
}
