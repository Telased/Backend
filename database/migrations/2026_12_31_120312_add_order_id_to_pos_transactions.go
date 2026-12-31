package migrations

import (
	"context"

	"go.laravel.com/schema"
)

func addOrderIDToPosTransactions(ctx context.Context) error {
	return schema.Alter(ctx, "pos_transactions", func(table *schema.Blueprint) {
		table.ForeignID("order_id").Nullable().References("pos_orders").NullOnDelete()
	})
}
