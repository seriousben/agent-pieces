package toolpolicy_test

import (
	"testing"

	"github.com/seriousben/agent-pieces/toolpolicy"
)

func TestResolve(t *testing.T) {
	cfg := toolpolicy.ToolsConfig{
		Direct: []string{"read", "bash"},
		Hidden: []string{"mcp__linear__delete_*"},
	}
	r := toolpolicy.New(cfg, []string{"read", "bash", "mcp__linear__delete_issue"}, nil)

	if r.Resolve("read") != toolpolicy.Direct {
		t.Errorf("read = %q, want direct", r.Resolve("read"))
	}
	if r.Resolve("mcp__linear__delete_issue") != toolpolicy.Hidden {
		t.Errorf("mcp__linear__delete_issue = %q, want hidden", r.Resolve("mcp__linear__delete_issue"))
	}
}
