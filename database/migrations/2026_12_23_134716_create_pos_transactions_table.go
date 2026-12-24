package migrations

import (
	"context"

	"go.laravel.com/schema"
)

func createPosTransactionsTable(ctx context.Context) error {
	return schema.Create(ctx, "pos_transactions", func(table *schema.Blueprint) {
		table.ID()
		table.ForeignID("sku_id").References("menu_items").RestrictOnDelete()
		table.Integer("qty")
		table.Decimal("unit_price_sold", 12, 2)
		table.ForeignID("promo_id").Nullable().References("active_promotions").NullOnDelete()
		table.String("weather_condition").Length(50).Nullable()
		table.TimestampTZ("sold_at").UseCurrent()
		
		table.Index("sku_id", "sold_at").Name("idx_pos_sku_sold_at")
	})
}
