package models

import (
	"time"

	"go.laravel.com/model"
	"go.laravel.com/numeric"
)

type StatusInventory string

const (
	StatusActive  StatusInventory = "active"
	StatusCleared StatusInventory = "cleared"
	StatusExpired StatusInventory = "expired"
)

type InventoryBatch struct {
	model.Model

	ID           int64           `json:"id"`
	SKUID        int64           `json:"sku_id" db:"sku_id"`
	InitialQty   int64           `json:"initial_qty"`
	RemainingQty int64           `json:"remaining_qty"`
	UnitCogs     numeric.Decimal `json:"unit_cogs"`
	BakedAt      time.Time       `json:"baked_at"`
	ExpiresAt    time.Time       `json:"expires_at"`
	Status       StatusInventory `json:"status" db:",default"`

	MenuItem *MenuItem `json:"menu_item,omitzero" model:"belongs_to,foreign_key=sku_id"`
}
