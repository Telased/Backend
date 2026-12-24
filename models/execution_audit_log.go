package models

import (
	"context"
	"errors"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/model"
)

var (
	ErrAuditLogImmutableUpdate = errors.New("ExecutionAuditLog bersifat immutable dan tidak boleh diubah.")
	ErrAuditLogImmutableDelete = errors.New("ExecutionAuditLog bersifat immutable dan tidak boleh dihapus.")
)

type ActorType string

const (
	ActorAgent           ActorType = "agent"
	ActorHuman           ActorType = "human"
	ActorSystemScheduler ActorType = "system_scheduler"
)

type ExecutionAuditLog struct {
	model.Model

	ID          int64                    `json:"id"`
	PlanID      *int64                   `json:"plan_id"`
	ActorType   ActorType                `json:"actor_type"`
	ActionName  string                   `json:"action_name"`
	ToolInput   *db.JSON[map[string]any] `json:"tool_input"`
	ToolOutput  *db.JSON[map[string]any] `json:"tool_output"`
	BeforeState *db.JSON[map[string]any] `json:"before_state"`
	AfterState  *db.JSON[map[string]any] `json:"after_state"`
	CreatedAt   time.Time                `json:"created_at" db:",default"`

	Plan *AgentActionPlan `json:"plan,omitzero" model:"belongs_to,foreign_key=plan_id"`
}

func (e *ExecutionAuditLog) Updating(ctx context.Context, values db.Values) error {
	return ErrAuditLogImmutableUpdate
}

func (e *ExecutionAuditLog) Deleting(ctx context.Context) error {
	return ErrAuditLogImmutableDelete
}
