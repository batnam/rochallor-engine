//go:build integration

package invariants_test

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/batnam/rochallor-engine/workflow-engine/internal/api/rest"
	"github.com/batnam/rochallor-engine/workflow-engine/internal/definition"
	"github.com/batnam/rochallor-engine/workflow-engine/internal/dispatch/polling"
	"github.com/batnam/rochallor-engine/workflow-engine/internal/id"
	"github.com/batnam/rochallor-engine/workflow-engine/internal/job"
)

func TestOptionalRequestBodies(t *testing.T) {
	ctx := t.Context()
	rt := polling.New().Dispatcher()
	router := rest.NewRouter(gDbConn, gJobStore, gDefRepo, gInstSvc, rt, "polling", nil)
	for _, typ := range []definition.StepType{definition.StepTypeWait, definition.StepTypeUserTask, definition.StepTypeServiceTask} {
		for _, chunked := range []bool{false, true} {
			uid := id.New()
			def := timerDefinition(uid, false)
			step := &def.Steps[0]
			step.Type = typ
			step.BoundaryEvents = nil
			step.NextStep = "timeout"
			if typ != definition.StepTypeServiceTask {
				step.JobType = ""
			}
			if _, err := gDefRepo.Upload(ctx, def); err != nil {
				t.Fatal(err)
			}
			inst, err := gInstSvc.Start(ctx, def.ID, 0, nil, "")
			if err != nil {
				t.Fatal(err)
			}
			path, body, want := "/user-tasks/work/complete", `{"variables":{"value":42}}`, 204
			switch typ {
			case definition.StepTypeWait:
				path, body = "/signals/work", `{"value":42}`
			case definition.StepTypeServiceTask:
				path, want = "/steps/work/retry", 200
				js, err := job.Poll(ctx, gJobStore, "worker", []string{step.JobType}, 1)
				if err != nil || len(js) != 1 {
					t.Fatal(err)
				}
				if err := job.Fail(ctx, gDbConn, gJobStore, rt, js[0].ID, "worker", "failed", false); err != nil {
					t.Fatal(err)
				}
			}
			post := func(data string) int {
				req := httptest.NewRequest("POST", "/v1/instances/"+inst.ID+path, strings.NewReader(data))
				req.Header.Set("Content-Type", "application/json")
				if chunked {
					req.ContentLength = -1
					req.TransferEncoding = []string{"chunked"}
				}
				resp := httptest.NewRecorder()
				router.ServeHTTP(resp, req)
				return resp.Code
			}
			if got := post("{"); got != 400 {
				t.Errorf("%s malformed: %d", typ, got)
				continue
			}
			if got := post(body); got != want {
				t.Fatalf("%s: got %d want %d", typ, got, want)
			}
			var payload []byte
			if err := gPool.QueryRow(ctx, "SELECT payload FROM job WHERE instance_id=$1 AND status='UNLOCKED'", inst.ID).Scan(&payload); err != nil {
				t.Fatal(err)
			}
			var vars map[string]int
			if json.Unmarshal(payload, &vars) != nil || vars["value"] != 42 {
				t.Errorf("%s: payload=%s", typ, payload)
			}
		}
	}
}
