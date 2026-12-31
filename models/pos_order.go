package models

import (
	"time"

	"go.laravel.com/model"
	"go.laravel.com/numeric"
)

type PosOrder struct {
	model.Model

	ID               int64           `json:"id"`
	ReceiptNo        string          `json:"receipt_no"`
	TotalAmount numeric.Decimal `json:"total_amount"`
	SoldAt      time.Time       `json:"sold_at" db:",default"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`

	Items []PosTransaction `json:"items,omitzero" model:"has_many,foreign_key=order_id"`
}
