package boundary

import (
	"context"
	"log/slog"
	"time"
)

// StartBoundaryHousekeeper runs a background goroutine that periodically
// deletes fired boundary_event_schedule rows older than retention. It exits
// when ctx is cancelled.
func StartBoundaryHousekeeper(ctx context.Context, store BoundaryStore, interval, retention time.Duration) {
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				sweepHousekeeper(ctx, store, retention)
			}
		}
	}()
}

func sweepHousekeeper(ctx context.Context, store BoundaryStore, retention time.Duration) {
	deleted, err := store.DeleteObsoleteBoundaryEvents(ctx, retention)
	if err != nil {
		slog.Error("boundary housekeeper: delete failed", "err", err)
		return
	}
	if deleted > 0 {
		slog.Info("boundary housekeeper: deleted obsolete rows",
			"deleted", deleted,
			"retention", retention.String(),
		)
	}
}
