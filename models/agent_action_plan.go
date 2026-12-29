package models

import (
	"time"

	"go.laravel.com/db"
	"go.laravel.com/model"
)

type StatusAction string

const (
	PlanStatusAnalyzing       StatusAction = "analyzing"
	PlanStatusPendingApproval StatusAction = "pending_approval"
	PlanStatusApproved        StatusAction = "approved"
	PlanStatusModified        StatusAction = "modified_and_approved"
	PlanStatusRejected        StatusAction = "rejected"
	PlanStatusExecuted        StatusAction = "executed"
	PlanStatusRolledBack      StatusAction = "rolled_back"
	PlanStatusNoAction        StatusAction = "no_action"
	PlanStatusFailed          StatusAction = "failed"
)

type AgentActionPlan struct {
	model.Model

	ID               int64                     `json:"id"`
	BatchID          int64                     `json:"batch_id"`
	VelocitySnapshot db.JSON[map[string]any]   `json:"velocity_snapshot" db:",default"`
	ReasoningSummary *string                   `json:"reasoning_summary"`
	ProposedOptions  db.JSON[[]map[string]any] `json:"proposed_options" db:",default"`
	SelectedPayload  *db.JSON[map[string]any]  `json:"selected_payload"`
	WeatherSnapshot  db.JSON[map[string]any]   `json:"weather_snapshot" db:",default"`
	RejectionReason  *string                   `json:"rejection_reason"`
	Status           StatusAction              `json:"status" db:",default"`
	RevertAt         *time.Time                `json:"revert_at"`
	DecidedAt        *time.Time                `json:"decided_at"`
	CreatedAt        time.Time                 `json:"created_at"`
	UpdatedAt        time.Time                 `json:"updated_at"`

	InventoryBatch  *InventoryBatch     `json:"inventory_batch,omitzero" model:"belongs_to,foreign_key=batch_id"`
	ActivePromotion *ActivePromotion    `json:"active_promotion,omitzero" model:"has_one,foreign_key=plan_id"`
	AuditLogs       []ExecutionAuditLog `json:"execution_audit_logs,omitzero" model:"has_many,foreign_key=plan_id"`
}
