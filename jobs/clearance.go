package jobs

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"go.laravel.com/queue"

	"app/actions"
	"app/agents"
)

// AnalyzeBatch runs the clearance agent for one analyzing plan.
type AnalyzeBatch struct {
	PlanID int64
}

func (AnalyzeBatch) JobOptions() queue.Options {
	return queue.Options{
		// A second attempt would pay for the same analysis again...
		Tries: 1,
		// The agent stops itself after 45 seconds, and then still has to save the outcome...
		Timeout:   75 * time.Second,
		UniqueFor: time.Hour,
	}
}

func (j AnalyzeBatch) UniqueID() string {
	return strconv.FormatInt(j.PlanID, 10)
}

func (j AnalyzeBatch) Handle(ctx context.Context) error {
	return agents.RunClearance(ctx, j.PlanID)
}

// Failed closes the plan when its worker died or couldn't save the outcome.
func (j AnalyzeBatch) Failed(ctx context.Context, _ error) error {
	err := actions.FailPlan(ctx, j.PlanID, "Analisis AI gagal karena masalah internal.")
	if errors.Is(err, actions.ErrPlanNotAnalyzing) {
		return nil
	}
	return err
}

// DispatchClearance queues an analysis for every batch that needs one. Plans whose job couldn't be queued stay
// analyzing until a later call fails them as stale.
func DispatchClearance(ctx context.Context) (planIDs []int64, err error) {
	planIDs, err = actions.OpenAnalyses(ctx)
	if err != nil {
		return nil, err
	}

	// Jobs dispatched inside the transaction would wait for the commit too, but their errors would only be logged...
	var failures []error
	for _, planID := range planIDs {
		if _, err := queue.Dispatch(ctx, AnalyzeBatch{PlanID: planID}); err != nil {
			failures = append(failures, fmt.Errorf("queue the analysis of plan %d: %w", planID, err))
		}
	}
	return planIDs, errors.Join(failures...)
}
