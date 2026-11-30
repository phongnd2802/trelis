package secrets

import (
	"bytes"
	"errors"
	"testing"
)

func testKey(fill byte) []byte { return bytes.Repeat([]byte{fill}, KeySize) }

func newTestBox(t *testing.T) *Box {
	t.Helper()
	box, err := New(testKey(7))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return box
}

func TestSealRoundTripsAndBindsTheAAD(t *testing.T) {
	box := newTestBox(t)
	plaintext := []byte("Bearer sk-test-123")
	const aad = "mcp_servers:0190d2a8-0000-7000-8000-0000000000f1:header_value"

	sealed, err := box.Seal(plaintext, aad)
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if bytes.Contains(sealed, plaintext) {
		t.Fatal("the ciphertext carries the plaintext")
	}
	opened, err := box.Open(sealed, aad)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !bytes.Equal(opened, plaintext) {
		t.Errorf("Open = %q, want %q", opened, plaintext)
	}

	if _, err := box.Open(sealed, "mcp_servers:other:header_value"); err == nil {
		t.Error("Open with another AAD = nil error, want a failure")
	}
	tampered := bytes.Clone(sealed)
	tampered[len(tampered)-1] ^= 0xff
	if _, err := box.Open(tampered, aad); err == nil {
		t.Error("Open of a tampered ciphertext = nil error, want a failure")
	}
	if _, err := box.Open([]byte("short"), aad); err == nil {
		t.Error("Open of a short ciphertext = nil error, want a failure")
	}
}

func TestTwoSealsOfTheSamePlaintextDiffer(t *testing.T) {
	box := newTestBox(t)
	first, err := box.Seal([]byte("same"), "aad")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	second, err := box.Seal([]byte("same"), "aad")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if bytes.Equal(first, second) {
		t.Error("two seals are equal, want a fresh nonce for each")
	}
}

func TestNoKeyFailsClosed(t *testing.T) {
	box, err := New(nil)
	if err != nil {
		t.Fatalf("New(nil): %v", err)
	}
	if box != nil {
		t.Fatal("New(nil) = a Box, want nil so secret storage is unconfigured")
	}
	if _, err := box.Seal([]byte("secret"), "aad"); !errors.Is(err, ErrNoSecretKey) {
		t.Errorf("nil Box Seal = %v, want ErrNoSecretKey", err)
	}
	if _, err := box.Open([]byte("ciphertext"), "aad"); !errors.Is(err, ErrNoSecretKey) {
		t.Errorf("nil Box Open = %v, want ErrNoSecretKey", err)
	}
}

func TestNewRejectsAKeyOfTheWrongLength(t *testing.T) {
	if _, err := New(testKey(1)[:16]); err == nil {
		t.Fatal("New(16 bytes) = nil error, want a length error")
	}
	if _, err := New(testKey(1)[:31]); err == nil {
		t.Fatal("New(31 bytes) = nil error, want a length error")
	}
}
