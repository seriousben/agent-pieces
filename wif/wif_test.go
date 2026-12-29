package wif

import "testing"

func TestAudience(t *testing.T) {
	got, err := Audience("123", "pool", "provider")
	if err != nil {
		t.Fatal(err)
	}
	want := "//iam.googleapis.com/projects/123/locations/global/workloadIdentityPools/pool/providers/provider"
	if got != want {
		t.Fatalf("Audience() = %q, want %q", got, want)
	}
}
