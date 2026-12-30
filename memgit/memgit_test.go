package memgit

import (
	"bytes"
	"strings"
	"testing"

	"github.com/seriousben/agent-pieces/memgit/memstore"
)

func TestReadReceivePackRequest(t *testing.T) {
	update := RefUpdate{Old: strings.Repeat("0", 40), New: strings.Repeat("a", 40), Ref: memstore.MainRef}
	req, err := ReadReceivePackRequest(bytes.NewReader(EncodeUpdates([]RefUpdate{update}, []string{"report-status"})))
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Updates) != 1 || req.Updates[0].Ref != memstore.MainRef {
		t.Fatalf("updates = %+v, want one update on %s", req.Updates, memstore.MainRef)
	}
	if !req.WantsReport() {
		t.Fatal("WantsReport() = false, want true")
	}
}
