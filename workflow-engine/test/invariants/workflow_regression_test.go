//go:build integration

package invariants_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/batnam/rochallor-engine/workflow-engine/internal/boundary"
	"github.com/batnam/rochallor-engine/workflow-engine/internal/definition"
	"github.com/batnam/rochallor-engine/workflow-engine/internal/dispatch/polling"
	"github.com/batnam/rochallor-engine/workflow-engine/internal/instance"

	"github.com/batnam/rochallor-engine/workflow-engine/internal/id"
	"github.com/batnam/rochallor-engine/workflow-engine/internal/job"
	pgstore "github.com/batnam/rochallor-engine/workflow-engine/internal/storage/postgres"
)

func TestMultiStepJoin(t *testing.T) {
	for _, order := range [][]string{{"a1", "b", "a2"}, {"b", "a1", "a2"}, {"a1", "a2", "b"}, {"a1", "concurrent"}} {
		t.Run(fmt.Sprint(order), func(t *testing.T) {
			ctx := t.Context()
			uid := id.New()
			task := func(name, next string) definition.WorkflowStep {
				return definition.WorkflowStep{ID: name, Name: name, Type: definition.StepTypeServiceTask, JobType: uid + name, NextStep: next}
			}
			def := &definition.WorkflowDefinition{ID: uid, Name: uid, Steps: []definition.WorkflowStep{
				{ID: "split", Name: "split", Type: definition.StepTypeParallelGateway, ParallelNextSteps: []string{"a1", "b"}, JoinStep: "join"},
				task("a1", "a2"), task("a2", "join"), task("b", "join"),
				{ID: "join", Name: "join", Type: definition.StepTypeJoinGateway, NextStep: "after"}, task("after", "split"),
			}}
			if _, err := gDefRepo.Upload(ctx, def); err != nil {
				t.Fatal(err)
			}
			inst, err := gInstSvc.Start(ctx, uid, 0, nil, "")
			if err != nil {
				t.Fatal(err)
			}
			poll := func(name string) string {
				js, err := job.Poll(ctx, gJobStore, "worker", []string{uid + name}, 1)
				if err != nil || len(js) != 1 {
					t.Fatalf("poll %s: %v %v", name, js, err)
				}
				return js[0].ID
			}
			complete := func(j string) error { return gInstSvc.CompleteJobAndAdvance(ctx, j, "worker", nil) }
			for round := 0; round < 2; round++ {
				if round > 0 {
					if err := complete(poll("after")); err != nil {
						t.Fatal(err)
					}
				}
				for i, name := range order {
					if name == "concurrent" {
						a, b := poll("a2"), poll("b")
						result := make(chan error, 2)
						go func() { result <- complete(a) }()
						go func() { result <- complete(b) }()
						for range 2 {
							if err := <-result; err != nil {
								t.Fatal(err)
							}
						}
					} else {
						j := poll(name)
						for range 2 {
							if err := complete(j); err != nil {
								t.Fatal(err)
							}
						}
					}
					want := round
					if i == len(order)-1 {
						want++
					}
					var n int
					if err := gPool.QueryRow(ctx, "SELECT count(*) FROM job WHERE instance_id=$1 AND job_type=$2", inst.ID, uid+"after").Scan(&n); err != nil || n != want {
						t.Fatalf("after %s: got %d jobs want %d (%v)", name, n, want, err)
					}
				}
			}
		})
	}
}

func TestDefinitionOrderAndConcurrentUpload(t *testing.T) {
	ctx := t.Context()
	uid := id.New()
	exprs := []string{"#amount >= 1000", "#amount > 0"}
	branches := &definition.ConditionalBranches{Exprs: exprs, Targets: map[string]string{exprs[0]: "specific", exprs[1]: "fallback"}}
	def := &definition.WorkflowDefinition{ID: uid, Name: uid, Steps: []definition.WorkflowStep{
		{ID: "choice", Name: "choice", Type: definition.StepTypeDecision, ConditionalNextSteps: branches},
		{ID: "specific", Name: "specific", Type: definition.StepTypeEnd}, {ID: "fallback", Name: "fallback", Type: definition.StepTypeEnd},
	}}
	for version := 1; version <= 2; version++ {
		done := make(chan error, 8)
		for range cap(done) {
			go func() {
				summary, err := gDefRepo.Upload(ctx, def)
				if err == nil && summary.Version != version {
					err = fmt.Errorf("version %d want %d", summary.Version, version)
				}
				done <- err
			}()
		}
		for range cap(done) {
			if err := <-done; err != nil {
				t.Error(err)
			}
		}
		stored, err := pgstore.NewDefinitionStore(gPool, true).GetLatest(ctx, uid)
		if err != nil {
			t.Fatal(err)
		}
		if got := stored.Steps[0].ConditionalNextSteps.Exprs; !slices.Equal(got, exprs) {
			t.Errorf("order %v want %v", got, exprs)
		}
		slices.Reverse(exprs)
	}
	for i, want := range []string{"specific", "fallback"} {
		inst, err := gInstSvc.Start(ctx, uid, i+1, map[string]any{"amount": 5000}, "")
		if err != nil {
			t.Fatal(err)
		}
		var got string
		if err := gPool.QueryRow(ctx, "SELECT step_id FROM step_execution WHERE instance_id=$1 AND step_type='END'", inst.ID).Scan(&got); err != nil || got != want {
			t.Fatalf("got %q want %q: %v", got, want, err)
		}
	}
}

func TestCancelStopsDispatch(t *testing.T) {
	for _, mode := range []string{"polling", "kafka_outbox"} {
		for _, claimed := range []bool{false, true} {
			f := newCallbackFixture(t, mode, 0)
			if claimed {
				f.delivery(t, "worker")
			}
			if _, err := f.svc.Cancel(f.ctx, f.inst.ID, "cancel"); err != nil {
				t.Fatal(err)
			}
			if js, err := job.Poll(f.ctx, gJobStore, "late", []string{f.jobType}, 1); err != nil || len(js) > 0 {
				t.Errorf("poll after cancel %v: %v", js, err)
			}
			var n int
			if err := gPool.QueryRow(f.ctx, `SELECT
 (SELECT count(*) FROM job WHERE instance_id=$1 AND status IN ('UNLOCKED','LOCKED'))+
 (SELECT count(*) FROM step_execution WHERE instance_id=$1 AND status='RUNNING')+
 (SELECT count(*) FROM dispatch_outbox WHERE instance_id=$1)`, f.inst.ID).Scan(&n); err != nil || n != 0 {
				t.Errorf("%s: %d stale records: %v", mode, n, err)
			}
		}
	}
}

func TestSmallPool(t *testing.T) {
	for _, size := range []int32{1, 2} {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		cfg := gPool.Config()
		cfg.MaxConns = size
		pool, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer pool.Close()
		for _, q := range []string{"", "join"} {
			if _, err := pgstore.NewDefinitionStore(pool, true).List(ctx, q, 0, 1); err != nil {
				t.Error(err)
			}
		}
		if err := pool.Ping(ctx); err != nil {
			t.Error(err)
		}
		store := pgstore.NewBoundaryStore(pool)
		if _, err := store.ListDueBoundaryEvents(ctx); err != nil {
			t.Error(err)
		}
		if _, err := store.DeleteObsoleteBoundaryEvents(ctx, 24*time.Hour); err != nil {
			t.Error(err)
		}
		if _, err := pgstore.NewJobStore(pool).GetExpiredLeases(ctx); err != nil {
			t.Error(err)
		}
	}
}

func TestLegacyOrderUpload(t *testing.T) {
	ctx := t.Context()
	uid := id.New()
	b := definition.NewConditionalBranches("#amount > 0", "fallback", "#amount >= 1000", "specific")
	d := &definition.WorkflowDefinition{ID: uid, Name: uid, Steps: []definition.WorkflowStep{
		{ID: "choose", Name: "Choose", Type: definition.StepTypeDecision, ConditionalNextSteps: b},
		{ID: "specific", Name: "Specific", Type: definition.StepTypeEnd}, {ID: "fallback", Name: "Fallback", Type: definition.StepTypeEnd},
	}}
	if _, err := gDefRepo.Upload(ctx, d); err != nil {
		t.Fatal(err)
	}
	if _, err := gPool.Exec(ctx, "UPDATE workflow_definition SET branch_order='{}' WHERE id=$1", uid); err != nil {
		t.Fatal(err)
	}
	if sum, err := gDefRepo.Upload(ctx, d); err != nil || sum.Version != 1 {
		t.Errorf("legacy duplicate: version=%d err=%v", sum.Version, err)
	}
	slices.Reverse(b.Exprs)
	compat := pgstore.NewDefinitionStore(gPool, false)
	if _, err := compat.Upload(ctx, d); err == nil {
		t.Error("ordered writes enabled during a mixed rollout")
	}
	if sum, err := gDefRepo.Upload(ctx, d); err != nil || sum.Version != 2 {
		t.Errorf("changed priority: version=%d err=%v", sum.Version, err)
	}
	stored, err := compat.GetLatest(ctx, uid)
	if err != nil || !slices.Equal(stored.Steps[0].ConditionalNextSteps.Exprs, b.Exprs) {
		t.Fatalf("reader failed: %v %v", stored, err)
	}
}

// A sweeper must not require a spare PostgreSQL session beyond the pool.
func TestSweeperConnectionBudget(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := gPool.Exec(ctx, `CREATE ROLE sweep_test LOGIN CONNECTION LIMIT 2 PASSWORD 'fixture';
 GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO sweep_test`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = gPool.Exec(context.Background(), "DROP OWNED BY sweep_test; DROP ROLE sweep_test") }()
	cfg := gPool.Config()
	cfg.ConnConfig.User = "sweep_test"
	cfg.ConnConfig.Password = "fixture"
	cfg.MinConns, cfg.MaxConns = 2, 2
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	first, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	err = pool.Ping(ctx)
	first.Release()
	if err != nil {
		t.Fatal(err)
	}
	d := timerDefinition(id.New(), true)
	if _, err := gDefRepo.Upload(ctx, d); err != nil {
		t.Fatal(err)
	}
	inst, err := gInstSvc.Start(ctx, d.ID, 0, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gPool.Exec(ctx, "UPDATE boundary_event_schedule SET fire_at=now() WHERE instance_id=$1", inst.ID); err != nil {
		t.Fatal(err)
	}
	db := pgstore.NewDB(pool)
	svc := instance.NewService(ctx, db, pgstore.NewInstanceStore(pool), pgstore.NewDefinitionStore(pool, true), polling.New().Dispatcher())
	sweepCtx, stop := context.WithCancel(ctx)
	defer stop()
	boundary.StartTimerSweeper(sweepCtx, pgstore.NewBoundaryStore(pool), svc, 50*time.Millisecond)
	for range 30 {
		var fired bool
		if err := pool.QueryRow(ctx, "SELECT fired FROM boundary_event_schedule WHERE instance_id=$1", inst.ID).Scan(&fired); err != nil {
			t.Fatal(err)
		}
		if fired {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("timer did not fire with a full two-connection budget")
}
