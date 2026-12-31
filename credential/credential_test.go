package credential

import "testing"

func TestEncryptDecrypt(t *testing.T) {
	id, err := GenerateIdentity()
	if err != nil {
		t.Fatalf("GenerateIdentity: %v", err)
	}
	ct, err := Encrypt([]byte("s3cret"), id.Recipient())
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	got, err := Decrypt(ct, id)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if string(got) != "s3cret" {
		t.Fatalf("got %q", got)
	}
}
