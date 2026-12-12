package grpc

import (
	"encoding/json"
	"strings"
	"testing"

	workflowv1 "github.com/batnam/rochallor-engine/workflow-engine/api/gen/workflow/v1"
	"github.com/batnam/rochallor-engine/workflow-engine/internal/definition"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestDefinitionRead(t *testing.T) {
	const doc = `{"id":"loan","name":"Loan","version":3,"autoStartNextWorkflow":true,"nextWorkflowId":"other","metadata":{"k":[1,true]},"input_schema":{"properties":{"n":{"type":"integer"}}},"steps":[{"id":"work","name":"work","type":"SERVICE_TASK","nextStep":"choose","jobType":"foo","retryCount":1,"outputs_schema":{"properties":{"ok":{"type":"boolean"}}},"boundaryEvents":[{"type":"TIMER","duration":"PT1S","targetStepId":"end","interrupting":true}]},{"id":"choose","name":"choose","type":"DECISION","conditionalNextSteps":{"#n >= 1000":"end","#n > 0":"copy"}},{"id":"copy","name":"copy","type":"TRANSFORMATION","transformations":{"foo":"bar"},"nextStep":"table"},{"id":"table","name":"Table","type":"DECISION_TABLE","hitPolicy":"F","decisionTable":{"rules":[{"when":{"n":"#n > 0"},"outputs":{"ok":true}}]},"nextStep":"end"},{"id":"end","name":"end","type":"END"}]}`
	var def definition.WorkflowDefinition
	if err := json.Unmarshal([]byte(doc), &def); err != nil {
		t.Fatal(err)
	}
	p, err := internalDefToProto(&def)
	if err != nil {
		t.Fatal(err)
	}
	got, err := protoDefToInternal(p)
	if err != nil {
		t.Fatal(err)
	}
	got.Version = int(p.Version)
	wantJSON, _ := json.Marshal(def)
	gotJSON, _ := json.Marshal(got)
	if string(wantJSON) != string(gotJSON) {
		t.Fatalf("round trip: %s want %s", gotJSON, wantJSON)
	}
	decision := p.Steps[1]
	for _, keys := range [][]string{{"#n > 0"}, {"#n > 0", "#n > 0"}, {"bad", "#n > 0"}} {
		decision.ConditionalNextStepOrder = keys
		if _, err := protoDefToInternal(p); err == nil {
			t.Fatalf("accepted %v", keys)
		}
	}
	decision.ConditionalNextStepOrder = nil
	legacy, err := orderedBranches(decision)
	if err != nil || legacy.Exprs[0] != "#n > 0" {
		t.Fatalf("legacy order: %v, %v", legacy, err)
	}
	if len(p.Steps) != len(def.Steps) || p.Metadata == nil || !p.AutoStartNextWorkflow {
		t.Fatalf("lost definition fields: %v", p)
	}
}

func TestRejectInvalidSchema(t *testing.T) {
	schema, _ := structpb.NewStruct(map[string]any{"required": "n"})
	server := NewEngineServer(nil, nil, nil, nil, nil, "polling")
	d := &workflowv1.WorkflowDefinition{Id: "foo", Name: "foo", InputSchema: schema}
	_, err := server.UploadDefinition(t.Context(), &workflowv1.UploadDefinitionRequest{Definition: d})
	if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "schema") {
		t.Errorf("error: %v", err)
	}
}

func TestUploadRejectsMissingParallelTaskTarget(t *testing.T) {
	d := &workflowv1.WorkflowDefinition{Id: "fork", Name: "Fork", Steps: []*workflowv1.WorkflowStep{
		{Id: "split", Name: "Split", Type: workflowv1.StepType_STEP_TYPE_PARALLEL_GATEWAY, ParallelNextSteps: []string{"a", "b"}, JoinStep: "join"},
		{Id: "a", Name: "A", Type: workflowv1.StepType_STEP_TYPE_SERVICE_TASK, JobType: "a", NextStep: "join", ConditionalNextSteps: map[string]string{"true": "missing"}},
		{Id: "b", Name: "B", Type: workflowv1.StepType_STEP_TYPE_WAIT, NextStep: "join"},
		{Id: "join", Name: "Join", Type: workflowv1.StepType_STEP_TYPE_JOIN_GATEWAY, NextStep: "end"},
		{Id: "end", Name: "End", Type: workflowv1.StepType_STEP_TYPE_END},
	}}
	server := NewEngineServer(nil, nil, nil, nil, nil, "polling")
	_, err := server.UploadDefinition(t.Context(), &workflowv1.UploadDefinitionRequest{Definition: d})
	if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("upload error: %v", err)
	}
}
