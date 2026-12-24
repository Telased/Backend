package models

import (
	"time"

	"go.laravel.com/model"
	"go.laravel.com/numeric"
)

type PromoType string

const (
	PromoTypeBundle   PromoType = "bundle"
	PromoTypeMarkdown PromoType = "markdown"
)

type ActivePromotion struct {
	model.Model

	ID            int64           `json:"id"`
	PlanID        int64           `json:"plan_id"`
	PromoType     PromoType       `json:"promo_type"`
	Title         string          `json:"title"`
	PrimarySKUID  int64           `json:"primary_sku_id" db:"primary_sku_id"`
	PairedSKUID   *int64          `json:"paired_sku_id" db:"paired_sku_id"`
	OriginalPrice numeric.Decimal `json:"original_price"`
	PromoPrice    numeric.Decimal `json:"promo_price"`
	IsActive      bool            `json:"is_active" db:",default"`
	StartsAt      time.Time       `json:"starts_at" db:",default"`
	RevertAt      time.Time       `json:"revert_at"`

	AgentActionPlan *AgentActionPlan `json:"agent_action_plan,omitzero" model:"belongs_to,foreign_key=plan_id"`
	PrimarySKU      *MenuItem        `json:"primary_sku,omitzero" model:"belongs_to,foreign_key=primary_sku_id"`
	PairedSKU       *MenuItem        `json:"paired_sku,omitzero" model:"belongs_to,foreign_key=paired_sku_id"`
}
