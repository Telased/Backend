package migrations

import (
	"context"

	"go.laravel.com/schema"
)

func createMenuItemsTable(ctx context.Context) error {
	return schema.Create(ctx, "menu_items", func(table *schema.Blueprint) {
		table.ID()
		table.String("sku_code").Length(50).Unique()
		table.String("name").Length(120)
		table.Enum("category", "pastry", "beverages")
		table.Decimal("base_price", 12, 2)
		table.Decimal("active_price", 12, 2)
		table.Decimal("unit_cogs", 12, 2)
		table.Decimal("packaging_cost", 12, 2).Default(3000)
		table.Boolean("is_perishable").Default(false)
		table.Timestamps()
	})
}
