package decision

import (
	"encoding/json"
	"net"
	"strings"
	"testing"

	"are/agioswire"
)

const testToken = "pilot-token-0123456789abcdefghijkl"

// The policy from tests/compiler_test.go, as a gate would send it.
const source = `{"ID":"policy","Type":"organizational","Name":"Test Policy","Description":"Test policy","Version":"1.0",
	"Metadata":{"claims":[
		{"id":"allow_read","type":"permission","subject":"engineer","action":"read","resource":"/code/*",
		 "scope":{"jurisdictions":["US"],"operations":["read"]}},
		{"id":"no_interns","type":"prohibition","subject":"intern","action":"read","resource":"/code/*",
		 "scope":{"jurisdictions":["US"],"operations":["read"]}}]}}`

func query(subject string) string {
	return `{"subject":"` + subject + `","action":"read","resource":"/code/main.py",
		"context":{"jurisdiction":"US","at":"0001-01-01T00:00:00Z","attributes":{}}}`
}

func must(t *testing.T, s *State, op, request string) any {
	t.Helper()
	out, err := s.Handle(op, json.RawMessage(request))
	if err != nil {
		t.Fatalf("%s: %v", op, err)
	}
	return out
}

func compileAndLoad(t *testing.T, s *State) {
	t.Helper()
	result := must(t, s, "compile", source).(CompileResult)
	if result.Success == nil || result.Failure != nil {
		t.Fatalf("compile: %+v", result.Failure)
	}
	// The artifact goes back to the gate and returns over the wire.
	artifact, err := json.Marshal(result.Success.Artifact)
	if err != nil {
		t.Fatal(err)
	}
	must(t, s, "load", string(artifact))
}

func allowed(t *testing.T, s *State, subject string) bool {
	t.Helper()
	return must(t, s, "authorize", query(subject)).(map[string]interface{})["allowed"].(bool)
}

func TestCompileLoadAndAuthorizeFollowTheRuntime(t *testing.T) {
	s := NewState()
	if _, err := s.Handle("authorize", json.RawMessage(query("engineer"))); err == nil || !strings.Contains(err.Error(), "no authority artifact") {
		t.Fatalf("query before load: %v", err)
	}
	compileAndLoad(t, s)
	if !allowed(t, s, "engineer") {
		t.Fatal("engineer denied")
	}
	if allowed(t, s, "intern") || allowed(t, s, "visitor") {
		t.Fatal("prohibited or unknown subject allowed")
	}
	info, _ := json.Marshal(must(t, s, "authority_info", query("engineer")))
	if !strings.Contains(string(info), "allow_read") {
		t.Fatalf("authority_info: %s", info)
	}
	must(t, s, "obligations", query("engineer"))
}

func TestFailuresAreReportedAndInvalidArtifactsRefused(t *testing.T) {
	s := NewState()
	bad := strings.Replace(source, `"type":"permission"`, `"type":"suggestion"`, 1)
	result := must(t, s, "compile", bad).(CompileResult)
	if result.Failure == nil || !result.Failure.FailClosed || result.Success != nil {
		t.Fatalf("invalid claim type compiled: %+v", result)
	}
	compileAndLoad(t, s)
	invalid := `{"id":"","source_id":"","claims":[],"graph":{"Nodes":{},"Edges":[]},"generated_at":"2026-11-28T00:00:00Z"}`
	if _, err := s.Handle("load", json.RawMessage(invalid)); err == nil {
		t.Fatal("invalid artifact loaded")
	}
	if !allowed(t, s, "engineer") {
		t.Fatal("a refused load replaced the loaded artifact")
	}
	if _, err := s.Handle("authorize", json.RawMessage(`{"subject":"engineer","action":"read","resource":"/x","context":{"jurisdiction":"US","at":"0001-01-01T00:00:00Z","attributes":{}},"root":true}`)); err == nil ||
		!strings.Contains(err.Error(), "unknown field `root`") {
		t.Fatalf("unknown field: %v", err)
	}
	if _, err := s.Handle("grant", json.RawMessage(`null`)); err == nil || !strings.Contains(err.Error(), "unknown op") {
		t.Fatalf("unknown op: %v", err)
	}
}

func TestDescribeListsOpsAndTypes(t *testing.T) {
	out, _ := json.Marshal(must(t, NewState(), "describe", `null`))
	for _, want := range []string{`"layer":"are"`, `"op":"authorize"`, "struct core.AuthorityArtifact {", "struct decision.Query {"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("describe missing %q", want)
		}
	}
}

func TestNetworkRoundTripThroughTheDecisionInterface(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() { _ = agioswire.ServeOn(ln, Layer, []byte(testToken), "test", NewState().Handle) }()
	addr := ln.Addr().String()
	reply, err := agioswire.Call(addr, Layer, []byte(testToken), "compile", json.RawMessage(source))
	if err != nil {
		t.Fatal(err)
	}
	var compiled struct {
		Success struct {
			Artifact json.RawMessage
		} `json:"success"`
	}
	if err := json.Unmarshal(reply.Result, &compiled); err != nil {
		t.Fatal(err)
	}
	if _, err := agioswire.Call(addr, Layer, []byte(testToken), "load", compiled.Success.Artifact); err != nil {
		t.Fatal(err)
	}
	reply, err = agioswire.Call(addr, Layer, []byte(testToken), "authorize", json.RawMessage(query("engineer")))
	if err != nil || !strings.Contains(string(reply.Result), `"allowed":true`) {
		t.Fatalf("authorize: %s, %v", reply.Result, err)
	}
	if _, err := agioswire.Call(addr, Layer, []byte("wrong-token-wrong-token-wrong-token!"), "authorize", json.RawMessage(query("engineer"))); err == nil ||
		!strings.Contains(err.Error(), "unauthenticated") {
		t.Fatalf("forged: %v", err)
	}
}
