package job

import (
	"context"
	"log/slog"
	"time"

	"github.com/batnam/rochallor-engine/workflow-engine/internal/db"
	"github.com/batnam/rochallor-engine/workflow-engine/internal/dispatch"
	"github.com/batnam/rochallor-engine/workflow-engine/internal/obs"
)

// StartLeaseSweeper runs a background goroutine that periodically replaces
// jobs whose lock_expires_at has passed with new delivery attempts. It
// exits when ctx is cancelled.
func StartLeaseSweeper(ctx context.Context, dbConn db.DB, store JobStore, d dispatch.Dispatcher, interval time.Duration) {
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				sweepExpiredLeases(ctx, dbConn, store, d)
			}
		}
	}()
}

func sweepExpiredLeases(ctx context.Context, dbConn db.DB, store JobStore, d dispatch.Dispatcher) {
	expired, err := store.GetExpiredLeases(ctx)
	if err != nil {
		slog.Error("lease sweeper: find expired jobs", "err", err)
		return
	}
	for _, jobID := range expired {
		replaced, err := retryJob(ctx, dbConn, store, d, jobID, true)
		if err != nil {
			slog.Error("lease sweeper: reclaim job", "job_id", jobID, "err", err)
			continue
		}
		if replaced {
			obs.JobTimeoutTotal.Inc()
		}
	}
}
