package mcpauth_test

import (
	"testing"

	"github.com/seriousben/agent-pieces/mcpauth"
)

func TestCanonicalResourceURI(t *testing.T) {
	got, err := mcpauth.CanonicalResourceURI("HTTPS://Example.com/mcp/")
	if err != nil {
		t.Fatalf("CanonicalResourceURI: %v", err)
	}
	if got != "https://example.com/mcp" {
		t.Errorf("CanonicalResourceURI = %q, want https://example.com/mcp", got)
	}
}
