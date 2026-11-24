package secrets

import (
	"bytes"
	"encoding/base64"
	"testing"
)

func TestSealOpen(t *testing.T) {
	box, err := New(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	sealed := box.Seal([]byte("private key"), "connection/1/private_key")
	if bytes.Contains(sealed, []byte("private key")) {
		t.Fatal("sealed value contains the plaintext")
	}
	got, err := box.Open(sealed, "connection/1/private_key")
	if err != nil || string(got) != "private key" {
		t.Fatalf("Open = %q, %v", got, err)
	}
	// A value moved to another row or column must not open.
	if _, err := box.Open(sealed, "connection/2/private_key"); err == nil {
		t.Error("opened under a different label")
	}
	other, _ := New(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{8}, 32)))
	if _, err := other.Open(sealed, "connection/1/private_key"); err == nil {
		t.Error("opened with a different key")
	}
	sealed[len(sealed)-1] ^= 1
	if _, err := box.Open(sealed, "connection/1/private_key"); err == nil {
		t.Error("opened a tampered value")
	}
	if _, err := box.Open(nil, "x"); err == nil {
		t.Error("opened an empty value")
	}
}

func TestNewRejectsBadKeys(t *testing.T) {
	for _, key := range []string{"", "not base64!", base64.StdEncoding.EncodeToString([]byte("too short"))} {
		if _, err := New(key); err == nil {
			t.Errorf("New(%q) succeeded", key)
		}
	}
}
