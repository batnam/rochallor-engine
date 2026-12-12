package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// CheckDispatchMode runs before starting any writers. Pending outbox rows and
// the relay's publication audit are exchanged in one transaction, so one
// snapshot identifies Kafka work on either side of a successful publish.
// Include suspended branches of failed instances that a retry may resume.
func CheckDispatchMode(ctx context.Context, pool *pgxpool.Pool, kafka bool) error {
	var incompatible bool
	err := pool.QueryRow(ctx, `
 SELECT EXISTS (
   SELECT 1 FROM job j
   JOIN workflow_instance i ON i.id=j.instance_id
   JOIN step_execution s ON s.id=j.step_execution_id
   WHERE j.status IN ('UNLOCKED','LOCKED') AND s.status='RUNNING'
     AND i.status NOT IN ('COMPLETED','CANCELLED')
     AND $1::boolean IS DISTINCT FROM (
       j.status='UNLOCKED' AND (
         EXISTS (SELECT 1 FROM dispatch_outbox o WHERE o.job_id=j.id)
         OR EXISTS (SELECT 1 FROM audit_log a WHERE a.instance_id=j.instance_id
                    AND a.kind='DISPATCHED_VIA_BROKER' AND a.detail->>'job_id'=j.id)
       )
     )
 )`, kafka).Scan(&incompatible)
	if err != nil {
		return fmt.Errorf("check dispatch backlog: %w", err)
	}
	if incompatible {
		return fmt.Errorf("cannot switch WE_DISPATCH_MODE with outstanding jobs from the other mode: stop new work and drain pending jobs and leases in the original mode first")
	}
	return nil
}
