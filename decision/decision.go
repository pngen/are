// Package decision is the ARE layer's decision interface: the ops a gate
// may call over the AGIOS wire protocol, and the layer process's main.
//
// compile turns an authority source into an artifact, load installs a valid
// artifact in the runtime, and authorize, obligations and authority_info
// query it. Until an artifact is loaded every query is refused.
package decision

import (
	"encoding/json"
	"errors"
	"fmt"

	"are/agioswire"
	"are/core"
)

// Layer is the name announced in the hello and in describe.
const Layer = "are"

// CompileResult is the reply to compile: exactly one of the two is set.
type CompileResult struct {
	Success *core.CompilationSuccess `json:"success,omitempty"`
	Failure *core.CompilationFailure `json:"failure,omitempty"`
}

// Query is the request body for the runtime queries.
type Query struct {
	Subject  string                    `json:"subject"`
	Action   string                    `json:"action"`
	Resource string                    `json:"resource"`
	Context  core.AuthorizationContext `json:"context"`
}

var ops = []agioswire.Op{
	{Op: "describe", Request: "null", Response: "description"},
	{Op: "compile", Request: "core.AuthoritySource", Response: "CompileResult"},
	{Op: "load", Request: "core.AuthorityArtifact", Response: "null"},
	{Op: "authorize", Request: "Query", Response: "object {allowed, authority_id, reason, scope}"},
	{Op: "obligations", Request: "Query", Response: "[]object"},
	{Op: "authority_info", Request: "Query", Response: "object"},
}

// State is the layer state the ops act on.
type State struct {
	compiler *core.AuthorityCompiler
	runtime  *core.RuntimeInterface
}

// NewState returns a compiler and an empty runtime.
func NewState() *State {
	return &State{compiler: core.NewAuthorityCompiler()}
}

var errNoArtifact = errors.New("no authority artifact is loaded")

func (s *State) query(op string, request json.RawMessage) (Query, error) {
	var q Query
	if err := agioswire.Decode(op, request, &q); err != nil {
		return q, err
	}
	if s.runtime == nil {
		return q, errNoArtifact
	}
	return q, nil
}

// Handle serves one op.
func (s *State) Handle(op string, request json.RawMessage) (any, error) {
	switch op {
	case "describe":
		if err := agioswire.NoRequest(op, request); err != nil {
			return nil, err
		}
		types := agioswire.Schemas(core.AuthoritySource{}, CompileResult{}, core.AuthorityArtifact{}, Query{})
		return agioswire.Describe(Layer, ops, types), nil
	case "compile":
		var source core.AuthoritySource
		if err := agioswire.Decode(op, request, &source); err != nil {
			return nil, err
		}
		switch result := s.compiler.Process(source).(type) {
		case core.CompilationSuccess:
			return CompileResult{Success: &result}, nil
		case core.CompilationFailure:
			return CompileResult{Failure: &result}, nil
		default:
			return nil, fmt.Errorf("unexpected compiler result %T", result)
		}
	case "load":
		var artifact core.AuthorityArtifact
		if err := agioswire.Decode(op, request, &artifact); err != nil {
			return nil, err
		}
		// The runtime would keep an invalid artifact and fail closed on
		// every query; refusing it here keeps the loaded one in force.
		if err := core.ValidateAirWithErrors(artifact); err != nil {
			return nil, err
		}
		s.runtime = core.NewRuntimeInterface(artifact)
		return nil, nil
	case "authorize":
		q, err := s.query(op, request)
		if err != nil {
			return nil, err
		}
		return s.runtime.IsAuthorizedWithContext(q.Subject, q.Action, q.Resource, q.Context), nil
	case "obligations":
		q, err := s.query(op, request)
		if err != nil {
			return nil, err
		}
		return s.runtime.GetObligationsWithContext(q.Subject, q.Action, q.Resource, q.Context), nil
	case "authority_info":
		q, err := s.query(op, request)
		if err != nil {
			return nil, err
		}
		return s.runtime.GetAuthorityInfoWithContext(q.Subject, q.Action, q.Resource, q.Context), nil
	}
	return nil, fmt.Errorf("unknown op `%s`", op)
}

// Rules is what the protocol enforces for this layer. Each decision op's
// verdict: where it sits in the result, and the one value that approves.
// The layer keeps state between calls, so every request must name the
// epoch it was made for.
var Rules = agioswire.Rules{
	Verdicts: []agioswire.VerdictRule{
		{Op: "authorize", Path: "allowed", Approve: `true`},
	},
	EpochBound: true,
}

// Run is the layer process's main: the startup line, the decision
// interface when AGIOS_GATE_TOKEN is set, then the supervised wait.
func Run() {
	agioswire.RunRules(Layer, Rules, NewState().Handle)
}
