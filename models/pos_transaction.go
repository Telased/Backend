package models

import (
	"time"

	"go.laravel.com/model"
	"go.laravel.com/numeric"
)

type PosTransaction struct {
	model.Model

	ID               int64           `json:"id"`
	OrderID          *int64          `json:"order_id"`
	SKUID            int64           `json:"sku_id" db:"sku_id"`
	QTY              int64           `json:"qty"`
	UnitPriceSold    numeric.Decimal `json:"unit_price_sold"`
	PromoID          *int64          `json:"promo_id"`
	WeatherCondition *string         `json:"weather_condition"`
	SoldAt           time.Time       `json:"sold_at"`

	Order           *PosOrder        `json:"order,omitzero" model:"belongs_to,foreign_key=order_id"`
	MenuItem        *MenuItem        `json:"menu_item,omitzero" model:"belongs_to,foreign_key=sku_id"`
	ActivePromotion *ActivePromotion `json:"active_promotion,omitzero" model:"belongs_to,foreign_key=promo_id"`
}
