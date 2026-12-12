package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/batnam/rochallor-engine/workflow-engine/internal/db"
	"github.com/batnam/rochallor-engine/workflow-engine/internal/dispatch"
	"github.com/batnam/rochallor-engine/workflow-engine/internal/instance"
	"github.com/batnam/rochallor-engine/workflow-engine/internal/job"
	"github.com/batnam/rochallor-engine/workflow-engine/internal/obs"
)

// JobStore implements job.JobStore.
type JobStore struct {
	pool *pgxpool.Pool
}

// NewJobStore returns a job.JobStore backed by pool.
func NewJobStore(pool *pgxpool.Pool) job.JobStore {
	return &JobStore{pool: pool}
}

func (s *JobStore) GetJobForComplete(ctx context.Context, tx db.Tx, jobID string) (string, string, int, error) {
	var instanceID, stepExecID string
	var retriesRemaining int
	err := Unwrap(tx).QueryRow(ctx,
		`SELECT instance_id, step_execution_id, retries_remaining
		   FROM job WHERE id = $1 FOR UPDATE`,
		jobID,
	).Scan(&instanceID, &stepExecID, &retriesRemaining)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", "", 0, fmt.Errorf("job %q not found", jobID)
		}
		return "", "", 0, fmt.Errorf("load job for complete: %w", err)
	}
	return instanceID, stepExecID, retriesRemaining, nil
}

func (s *JobStore) GetStepExecutionStepID(ctx context.Context, tx db.Tx, stepExecID string) (string, error) {
	var stepID string
	if err := Unwrap(tx).QueryRow(ctx,
		`SELECT step_id FROM step_execution WHERE id = $1`,
		stepExecID,
	).Scan(&stepID); err != nil {
		return "", fmt.Errorf("load step_execution for complete: %w", err)
	}
	return stepID, nil
}

func (s *JobStore) MarkJobCompleted(ctx context.Context, tx db.Tx, jobID, workerID string) error {
	_, err := Unwrap(tx).Exec(ctx,
		`UPDATE job SET status = 'COMPLETED', worker_id = $1 WHERE id = $2`,
		workerID, jobID,
	)
	if err != nil {
		return fmt.Errorf("mark job completed: %w", err)
	}
	return nil
}

func (s *JobStore) MarkStepExecutionCompleted(ctx context.Context, tx db.Tx, stepExecID string, outputSnapshot []byte) error {
	_, err := Unwrap(tx).Exec(ctx,
		`UPDATE step_execution SET status = 'COMPLETED', ended_at = now(), output_snapshot = $1 WHERE id = $2`,
		outputSnapshot, stepExecID,
	)
	if err != nil {
		return fmt.Errorf("mark step_execution completed: %w", err)
	}
	return nil
}

func (s *JobStore) GetJobForFail(ctx context.Context, tx db.Tx, jobID string) (dispatch.DispatchJob, error) {
	var j dispatch.DispatchJob
	err := Unwrap(tx).QueryRow(ctx,
		`SELECT id, instance_id, step_execution_id, job_type, retries_remaining, payload, created_at
		   FROM job WHERE id = $1 FOR UPDATE`,
		jobID,
	).Scan(&j.ID, &j.InstanceID, &j.StepExecutionID, &j.JobType, &j.RetriesRemaining, &j.Payload, &j.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return dispatch.DispatchJob{}, fmt.Errorf("job %q not found", jobID)
		}
		return dispatch.DispatchJob{}, fmt.Errorf("load job for fail: %w", err)
	}
	return j, nil
}

func (s *JobStore) MarkJobFailed(ctx context.Context, tx db.Tx, jobID, workerID string) error {
	_, err := Unwrap(tx).Exec(ctx,
		`UPDATE job SET status = 'FAILED', worker_id = $1 WHERE id = $2`,
		workerID, jobID,
	)
	if err != nil {
		return fmt.Errorf("mark job failed: %w", err)
	}
	return nil
}

func (s *JobStore) MarkStepExecutionFailed(ctx context.Context, tx db.Tx, stepExecID, reason string) error {
	_, err := Unwrap(tx).Exec(ctx,
		`UPDATE step_execution SET status = 'FAILED', ended_at = now(), failure_reason = $1 WHERE id = $2`,
		reason, stepExecID,
	)
	if err != nil {
		return fmt.Errorf("mark step_execution failed: %w", err)
	}
	return nil
}

func (s *JobStore) MarkInstanceFailed(ctx context.Context, tx db.Tx, instanceID, reason string) error {
	_, err := Unwrap(tx).Exec(ctx,
		`UPDATE workflow_instance SET status = 'FAILED', failure_reason = $1, completed_at = now() WHERE id = $2`,
		reason, instanceID,
	)
	if err != nil {
		return fmt.Errorf("mark instance failed: %w", err)
	}
	return nil
}

func (s *JobStore) InsertJob(ctx context.Context, tx db.Tx, j dispatch.DispatchJob) error {
	_, err := Unwrap(tx).Exec(ctx,
		`INSERT INTO job (id, instance_id, step_execution_id, job_type, retries_remaining, payload)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		j.ID, j.InstanceID, j.StepExecutionID, j.JobType, j.RetriesRemaining, j.Payload)
	if err != nil {
		return fmt.Errorf("insert replacement job: %w", err)
	}
	return nil
}

func (s *JobStore) CancelLockedJob(ctx context.Context, tx db.Tx, jobID string) error {
	_, err := Unwrap(tx).Exec(ctx, `UPDATE job SET status = 'CANCELLED' WHERE id = $1 AND status = 'LOCKED'`, jobID)
	if err != nil {
		return fmt.Errorf("retire job: %w", err)
	}
	return nil
}

func (s *JobStore) GetExpiredLeases(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT j.id FROM job j
 JOIN workflow_instance i ON i.id=j.instance_id
 JOIN step_execution s ON s.id=j.step_execution_id
 WHERE j.status='LOCKED' AND j.lock_expires_at < now()
 AND i.status IN ('ACTIVE','WAITING') AND s.status='RUNNING'
 AND (SELECT pg_try_advisory_xact_lock($1))`, leaseSweeperLockKey)
	if err != nil {
		return nil, fmt.Errorf("get expired leases: %w", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *JobStore) PollJobs(ctx context.Context, workerID string, jobTypes []string, max int, lockDurationSeconds int) ([]instance.Job, error) {
	if len(jobTypes) == 0 || max <= 0 {
		return nil, nil
	}

	var jobs []instance.Job
	var rowsErr error
	err := ObserveLockWait("job.poll_skip_locked", func() error {
		rows, qerr := s.pool.Query(ctx, `
			UPDATE job
			SET    status = 'LOCKED',
			       worker_id = $1,
			       locked_at = clock_timestamp(),
			       lock_expires_at = clock_timestamp() + $2 * interval '1 second'
			WHERE  id IN (
			    SELECT j.id FROM job j
			    JOIN workflow_instance i ON i.id=j.instance_id
			    JOIN step_execution s ON s.id=j.step_execution_id
			    WHERE j.status='UNLOCKED' AND j.job_type = ANY($3)
			      AND i.status IN ('ACTIVE','WAITING') AND s.status='RUNNING'
			    ORDER BY j.created_at
			    FOR UPDATE OF j SKIP LOCKED
			    LIMIT  $4
			)
			RETURNING id, instance_id, step_execution_id, job_type, status,
			          worker_id, locked_at, lock_expires_at,
			          retries_remaining, payload, created_at`,
			workerID, lockDurationSeconds, jobTypes, max,
		)
		if qerr != nil {
			return fmt.Errorf("poll jobs: %w", qerr)
		}
		defer rows.Close()
		for rows.Next() {
			var j instance.Job
			if serr := rows.Scan(
				&j.ID, &j.InstanceID, &j.StepExecutionID, &j.JobType, &j.Status,
				&j.WorkerID, &j.LockedAt, &j.LockExpiresAt,
				&j.RetriesRemaining, &j.Payload, &j.CreatedAt,
			); serr != nil {
				return fmt.Errorf("scan job: %w", serr)
			}
			obs.JobPickupLatency.Observe(time.Since(j.CreatedAt).Seconds())
			jobs = append(jobs, j)
		}
		rowsErr = rows.Err()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return jobs, rowsErr
}

// Compile-time interface assertion.
var _ job.JobStore = (*JobStore)(nil)
