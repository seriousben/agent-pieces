package event

import "testing"

func TestSanitizeApprovalValue(t *testing.T) {
	if got := SanitizeApprovalValue("ok\nTarget: x", 0); got != "ok Target: x" {
		t.Fatalf("got %q", got)
	}
}
