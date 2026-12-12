// Package boundary implements the background TIMER boundary-event sweeper.
package boundary

import (
	"context"
	"log/slog"
	"time"
)

// InstanceDispatcher is satisfied by *instance.Service (injected to avoid
// import cycles between the boundary and instance packages).
type InstanceDispatcher interface {
	// FireBoundaryEvent commits timer acknowledgement and its effects together.
	FireBoundaryEvent(ctx context.Context, eventID, instanceID string) error
}

// StartTimerSweeper runs a background goroutine that fires due boundary
// events. It exits when ctx is cancelled.
func StartTimerSweeper(ctx context.Context, store BoundaryStore, svc InstanceDispatcher, interval time.Duration) {
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				sweepTimers(ctx, store, svc)
			}
		}
	}()
}

func sweepTimers(ctx context.Context, store BoundaryStore, svc InstanceDispatcher) {
	due, err := store.ListDueBoundaryEvents(ctx)
	if err != nil {
		slog.Error("timer sweeper: fetch failed", "err", err)
		return
	}

	for _, e := range due {
		dispatchErr := svc.FireBoundaryEvent(ctx, e.ID, e.InstanceID)
		if dispatchErr != nil {
			slog.Error("timer sweeper: dispatch failed",
				"event_id", e.ID,
				"instance_id", e.InstanceID,
				"target_step_id", e.TargetStepID,
				"interrupting", e.Interrupting,
				"err", dispatchErr,
			)
		} else {
			slog.Info("timer sweeper: fired boundary event",
				"event_id", e.ID,
				"instance_id", e.InstanceID,
				"target_step_id", e.TargetStepID,
				"interrupting", e.Interrupting,
			)
		}
	}
}
