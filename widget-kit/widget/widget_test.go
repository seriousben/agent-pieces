package widget

import "testing"

func TestParseAndAnswerConfirm(t *testing.T) {
	spec, err := ParseSpec([]byte("kind: confirm\ntitle: Deploy\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidatePayload(spec, map[string]any{"choice": "confirm"}); err != nil {
		t.Fatal(err)
	}
	if !NativeRenderable(spec) {
		t.Fatal("NativeRenderable() = false, want true")
	}
}
