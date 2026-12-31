package fileshare

import "testing"

func TestMintAndVerify(t *testing.T) {
	iss, err := NewRandomIssuer(0)
	if err != nil {
		t.Fatalf("NewRandomIssuer: %v", err)
	}
	tok, err := iss.Mint(Claims{Dir: DirGet, SessionID: "s1", Path: "/work/a.txt", Name: "a.txt"})
	if err != nil {
		t.Fatalf("Mint: %v", err)
	}
	got, err := iss.Verify(tok)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if got.Path != "/work/a.txt" || got.Dir != DirGet {
		t.Fatalf("Verify returned %+v", got)
	}
}
