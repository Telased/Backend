package migrations

import (
	"context"

	"go.laravel.com/schema"
)

func createPosOrdersTable(ctx context.Context) error {
	return schema.Create(ctx, "pos_orders", func(table *schema.Blueprint) {
		table.ID()
		table.String("receipt_no").Length(64).Unique()
		table.Decimal("total_amount", 12, 2)
		table.TimestampTZ("sold_at").UseCurrent()
		table.TimestampsTZ()

		table.Index("sold_at").Name("idx_pos_orders_sold_at")
	})
}
