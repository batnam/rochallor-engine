package definition

import "fmt"

type stepGraph map[string][]string

// Match the actual dispatcher. In particular, joinStep is a pairing, not
// an edge, and a task's conditional routing takes precedence over nextStep.
func workflowGraph(def *WorkflowDefinition) stepGraph {
	graph := make(stepGraph, len(def.Steps))
	for _, s := range def.Steps {
		switch {
		case s.Type == StepTypeParallelGateway:
			graph[s.ID] = append(graph[s.ID], s.ParallelNextSteps...)
		case s.Type == StepTypeDecision || ((s.Type == StepTypeServiceTask || s.Type == StepTypeUserTask || s.Type == StepTypeWait) && s.ConditionalNextSteps.Len() > 0):
			for _, target := range s.ConditionalNextSteps.Targets {
				graph[s.ID] = append(graph[s.ID], target)
			}
		case s.Type != StepTypeEnd && s.NextStep != "":
			graph[s.ID] = append(graph[s.ID], s.NextStep)
		}
		for _, timer := range s.BoundaryEvents {
			graph[s.ID] = append(graph[s.ID], timer.TargetStepId)
		}
	}
	return graph
}

func (g stepGraph) walk(start, stop string) map[string]bool {
	seen := map[string]bool{}
	pending := []string{start}
	for len(pending) > 0 {
		last := len(pending) - 1
		id := pending[last]
		pending = pending[:last]
		if id == stop || seen[id] {
			continue
		}
		seen[id] = true
		pending = append(pending, g[id]...)
	}
	return seen
}

// One split owns each JOIN. Within a round only disjoint, single-token
// branches can enter it. After the JOIN the workflow may revisit the split.
func validateGateways(def *WorkflowDefinition, steps map[string]*WorkflowStep, graph stepGraph, errs *ValidationErrors) {
	incoming := stepGraph{}
	for from, targets := range graph {
		for _, target := range targets {
			incoming[target] = append(incoming[target], from)
		}
	}
	owners := map[string]string{}
	for _, split := range def.Steps {
		if split.Type != StepTypeParallelGateway {
			continue
		}
		join := split.JoinStep
		if steps[join] == nil || steps[join].Type != StepTypeJoinGateway || owners[join] != "" {
			*errs = append(*errs, fmt.Sprintf("step %q requires its own JOIN_GATEWAY", split.ID))
			continue
		}
		owners[join] = split.ID
		// Reverse reachability catches dead ends and closed cycles even when
		// another alternative of the same decision can reach JOIN.
		reaches := incoming.walk(join, split.ID)
		inside := map[string]bool{join: true}
		for _, root := range split.ParallelNextSteps {
			if root == join {
				*errs = append(*errs, fmt.Sprintf("step %q: branch cannot start at JOIN %q", split.ID, join))
			}
			for id := range graph.walk(root, join) {
				step := steps[id]
				if step == nil || inside[id] || step.Type == StepTypeParallelGateway || step.Type == StepTypeJoinGateway || step.Type == StepTypeEnd {
					*errs = append(*errs, fmt.Sprintf("step %q: parallel branches must be disjoint and reach %q without nesting", id, join))
					return
				}
				if !reaches[id] || len(graph[id]) == len(step.BoundaryEvents) {
					*errs = append(*errs, fmt.Sprintf("step %q: no continuation to JOIN %q", id, join))
				}
				inside[id] = true
			}
		}
		if inside[def.Steps[0].ID] {
			*errs = append(*errs, fmt.Sprintf("entry bypasses split %q", split.ID))
		}
		for id := range inside {
			for _, from := range incoming[id] {
				if !inside[from] && from != split.ID {
					*errs = append(*errs, fmt.Sprintf("step %q enters %q outside split %q", from, id, split.ID))
				}
			}
		}
		// A parallel timer cannot start another round before this one closes.
		toSplit := incoming.walk(split.ID, join)
		for _, step := range def.Steps {
			for _, event := range step.BoundaryEvents {
				if !event.Interrupting && (inside[step.ID] || inside[event.TargetStepId] || toSplit[event.TargetStepId]) {
					*errs = append(*errs, fmt.Sprintf("step %q: non-interrupting timer can duplicate arrivals at %q", step.ID, join))
				}
			}
		}
	}
	for _, step := range def.Steps {
		if step.Type == StepTypeJoinGateway && owners[step.ID] == "" {
			*errs = append(*errs, fmt.Sprintf("step %q: JOIN_GATEWAY requires a matching PARALLEL_GATEWAY", step.ID))
		}
	}
}
