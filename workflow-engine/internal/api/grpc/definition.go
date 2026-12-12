package grpc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/types/known/structpb"

	workflowv1 "github.com/batnam/rochallor-engine/workflow-engine/api/gen/workflow/v1"
	"github.com/batnam/rochallor-engine/workflow-engine/internal/definition"
)

// structToSchema converts a protobuf Struct carrying a JSON-Schema-subset
// declaration into the internal Schema type. Returns nil if the input is nil.
// Malformed shapes are surfaced as nil with an error so the caller can decide
// whether to reject the definition upload.
func structToSchema(s *structpb.Struct) (*definition.Schema, error) {
	if s == nil {
		return nil, nil
	}
	b, err := s.MarshalJSON()
	if err != nil {
		return nil, fmt.Errorf("schema marshal: %w", err)
	}
	var sc definition.Schema
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&sc); err != nil {
		return nil, fmt.Errorf("schema unmarshal: %w", err)
	}
	return &sc, nil
}

// schemaToStruct is the inverse of structToSchema. Returns nil if s is nil.
func schemaToStruct(s *definition.Schema) *structpb.Struct {
	if s == nil {
		return nil
	}
	b, err := json.Marshal(s)
	if err != nil {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil
	}
	sv, err := structpb.NewStruct(m)
	if err != nil {
		return nil
	}
	return sv
}

func orderedBranches(step *workflowv1.WorkflowStep) (*definition.ConditionalBranches, error) {
	targets, keys := step.ConditionalNextSteps, step.ConditionalNextStepOrder
	if len(keys) == 0 {
		if len(targets) == 0 {
			return nil, nil
		}
		// Preserve the effective order of legacy map-only JSONB definitions.
		for k := range targets {
			keys = append(keys, k)
		}
		slices.SortFunc(keys, definition.CompareLegacyExpressions)
	} else {
		seen := make(map[string]bool, len(keys))
		for _, k := range keys {
			if _, ok := targets[k]; !ok || seen[k] {
				return nil, fmt.Errorf("step %q: invalid or repeated expression %q in conditional_next_step_order", step.Id, k)
			}
			seen[k] = true
		}
		if len(keys) != len(targets) {
			return nil, fmt.Errorf("step %q: incomplete conditional_next_step_order", step.Id)
		}
	}
	return &definition.ConditionalBranches{Exprs: keys, Targets: targets}, nil
}

func rawValues(values map[string]*structpb.Value) (map[string]json.RawMessage, error) {
	if len(values) == 0 {
		return nil, nil
	}
	out := make(map[string]json.RawMessage, len(values))
	for k, v := range values {
		b, err := json.Marshal(v)
		if err != nil {
			return nil, fmt.Errorf("value %q: %w", k, err)
		}
		out[k] = b
	}
	return out, nil
}

func protoDefToInternal(p *workflowv1.WorkflowDefinition) (*definition.WorkflowDefinition, error) {
	d := &definition.WorkflowDefinition{ID: p.Id, Name: p.Name, Description: p.Description, AutoStartNextWorkflow: p.AutoStartNextWorkflow, NextWorkflowId: p.NextWorkflowId}
	var err error
	if d.InputSchema, err = structToSchema(p.InputSchema); err != nil {
		return nil, fmt.Errorf("input_schema: %w", err)
	}
	if d.Metadata, err = rawValues(p.Metadata.GetFields()); err != nil {
		return nil, err
	}
	for _, ps := range p.Steps {
		if ps == nil {
			return nil, fmt.Errorf("missing step")
		}
		s := definition.WorkflowStep{
			ID: ps.Id, Name: ps.Name, Type: definition.StepType(strings.TrimPrefix(ps.Type.String(), "STEP_TYPE_")), Description: ps.Description,
			NextStep: ps.NextStep, ParallelNextSteps: ps.ParallelNextSteps, JoinStep: ps.JoinStep,
			JobType: ps.JobType, DelegateClass: ps.DelegateClass, RetryCount: int(ps.RetryCount), HitPolicy: ps.HitPolicy,
		}
		if s.ConditionalNextSteps, err = orderedBranches(ps); err != nil {
			return nil, err
		}
		if s.OutputsSchema, err = structToSchema(ps.OutputsSchema); err != nil {
			return nil, fmt.Errorf("step %q outputs_schema: %w", ps.Id, err)
		}
		if s.Transformations, err = rawValues(ps.Transformations); err != nil {
			return nil, err
		}
		for _, event := range ps.BoundaryEvents {
			s.BoundaryEvents = append(s.BoundaryEvents, definition.BoundaryEvent{
				Type:     definition.BoundaryEventType(strings.TrimPrefix(event.GetType().String(), "BOUNDARY_EVENT_TYPE_")),
				Duration: event.GetDuration(), Interrupting: event.GetInterrupting(), TargetStepId: event.GetTargetStepId(),
			})
		}
		if ps.DecisionTable != nil {
			s.DecisionTable = &definition.DecisionTable{}
			for _, r := range ps.DecisionTable.Rules {
				outputs, err := rawValues(r.GetOutputs())
				if err != nil {
					return nil, err
				}
				s.DecisionTable.Rules = append(s.DecisionTable.Rules, definition.DecisionTableRule{When: r.GetWhen(), Outputs: outputs})
			}
		}
		d.Steps = append(d.Steps, s)
	}
	return d, nil
}

func protoValues(values map[string]json.RawMessage) (map[string]*structpb.Value, error) {
	if len(values) == 0 {
		return nil, nil
	}
	out := make(map[string]*structpb.Value, len(values))
	for key, raw := range values {
		v := new(structpb.Value)
		if err := v.UnmarshalJSON(raw); err != nil {
			return nil, fmt.Errorf("value %q: %w", key, err)
		}
		out[key] = v
	}
	return out, nil
}

func internalDefToProto(d *definition.WorkflowDefinition) (*workflowv1.WorkflowDefinition, error) {
	p := &workflowv1.WorkflowDefinition{Id: d.ID, Version: int32(d.Version), Name: d.Name, Description: d.Description, AutoStartNextWorkflow: d.AutoStartNextWorkflow, NextWorkflowId: d.NextWorkflowId, InputSchema: schemaToStruct(d.InputSchema)}
	if len(d.Metadata) > 0 {
		fields, err := protoValues(d.Metadata)
		if err != nil {
			return nil, err
		}
		p.Metadata = &structpb.Struct{Fields: fields}
	}
	for _, s := range d.Steps {
		values, err := protoValues(s.Transformations)
		if err != nil {
			return nil, err
		}
		step := &workflowv1.WorkflowStep{
			Id: s.ID, Name: s.Name, Type: workflowv1.StepType(workflowv1.StepType_value["STEP_TYPE_"+string(s.Type)]), Description: s.Description,
			NextStep: s.NextStep, ParallelNextSteps: s.ParallelNextSteps, JoinStep: s.JoinStep,
			JobType: s.JobType, DelegateClass: s.DelegateClass, RetryCount: int32(s.RetryCount), HitPolicy: s.HitPolicy,
			OutputsSchema: schemaToStruct(s.OutputsSchema), Transformations: values,
		}
		if branches := s.ConditionalNextSteps; branches != nil {
			step.ConditionalNextSteps = branches.Targets
			step.ConditionalNextStepOrder = branches.Exprs
		}
		for _, event := range s.BoundaryEvents {
			step.BoundaryEvents = append(step.BoundaryEvents, &workflowv1.BoundaryEvent{
				Type: workflowv1.BoundaryEventType(workflowv1.BoundaryEventType_value["BOUNDARY_EVENT_TYPE_"+string(event.Type)]), Duration: event.Duration, Interrupting: event.Interrupting, TargetStepId: event.TargetStepId,
			})
		}
		if s.DecisionTable != nil {
			step.DecisionTable = &workflowv1.DecisionTable{}
			for _, r := range s.DecisionTable.Rules {
				outputs, err := protoValues(r.Outputs)
				if err != nil {
					return nil, err
				}
				step.DecisionTable.Rules = append(step.DecisionTable.Rules, &workflowv1.DecisionTableRule{When: r.When, Outputs: outputs})
			}
		}
		p.Steps = append(p.Steps, step)
	}
	return p, nil
}
