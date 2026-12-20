package secretbox

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestSealOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "secret.key")
	b, err := LoadOrCreate(path)
	if err != nil {
		t.Fatal(err)
	}
	sealed := b.Seal("channel/1", "hunter2")
	if strings.Contains(sealed, "hunter2") || sealed == b.Seal("channel/1", "hunter2") {
		t.Fatal("sealing must hide the value and use a fresh nonce")
	}
	again, err := LoadOrCreate(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := again.Open("channel/1", sealed); err != nil || got != "hunter2" {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := again.Open("channel/2", sealed); !errors.Is(err, ErrOpen) {
		t.Fatalf("a value opened in another context: %v", err)
	}
	other, _ := New(strings.Repeat("x", 32))
	if _, err := other.Open("channel/1", sealed); !errors.Is(err, ErrOpen) {
		t.Fatalf("another key opened it: %v", err)
	}
	for _, bad := range []string{"", "v1.", "v1.AAAA", "plain"} {
		if _, err := b.Open("channel/1", bad); !errors.Is(err, ErrOpen) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if bytes.Equal(b.Derive("a"), b.Derive("b")) {
		t.Fatal("derived keys must differ")
	}
}

func TestShortKeyRefused(t *testing.T) {
	if _, err := New("short"); err == nil {
		t.Fatal("a short key was accepted")
	}
}
