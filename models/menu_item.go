package models

import (
	"math"
	"time"

	"go.laravel.com/model"

	"go.laravel.com/numeric"
)

type MenuCategory string

const (
	CategoryPastry    MenuCategory = "pastry"
	CategoryBeverages MenuCategory = "beverages"
)

type MenuItem struct {
	model.Model

	ID            int64           `json:"id"`
	SKUCode       string          `json:"sku_code"`
	Name          string          `json:"name"`
	Category      MenuCategory    `json:"category"`
	BasePrice     numeric.Decimal `json:"base_price"`
	ActivePrice   numeric.Decimal `json:"active_price"`
	UnitCOGS      numeric.Decimal `json:"unit_cogs"`
	PackagingCost numeric.Decimal `json:"packaging_cost" db:",default"`
	IsPerishable  bool            `json:"is_perishable" db:",default"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`

	InventoryBatches []InventoryBatch  `json:"inventory_batches,omitzero" model:"has_many,foreign_key=sku_id"`
	PosTransactions  []PosTransaction  `json:"pos_transactions,omitzero" model:"has_many,foreign_key=sku_id"`
	PrimaryPromotion []ActivePromotion `json:"primary_promotions,omitzero" model:"has_many,foreign_key=primary_sku_id"`
	PairedPromotions []ActivePromotion `json:"paired_promotions,omitzero" model:"has_many,foreign_key=paired_sku_id"`
}

func (m MenuItem) GrossMarginPct() float64 {
	active := m.ActivePrice.Float64()
	if active <= 0 {
		return 0.0
	}

	cogs := m.UnitCOGS.Float64()
	return math.Round(((active-cogs)/active)*10000) / 100
}
