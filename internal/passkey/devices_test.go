package passkey_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/zackpollard/firstline/internal/passkey/passkeytest"
)

// What real devices answered, as passkeytest/record kept it. A device that Firstline would lock out fails here.
func TestDevices(t *testing.T) {
	files, err := filepath.Glob("testdata/devices/*.json")
	if err != nil || len(files) == 0 {
		t.Fatal("no recordings:", err)
	}
	for _, name := range files {
		t.Run(filepath.Base(name), func(t *testing.T) {
			raw, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			var r passkeytest.Recording
			if err := json.Unmarshal(raw, &r); err != nil {
				t.Fatal(err)
			}
			synced, err := r.Check()
			if err != nil {
				t.Fatalf("%s: %v", r.Device, err)
			}
			if synced != r.Synced {
				t.Errorf("%s: it's synced: %v, and it was: %v", r.Device, synced, r.Synced)
			}

			// Nothing proves who made a key, so of that answer only what Firstline asked for counts.
			domain := r.Created.AuthData[:32]
			for what, part := range map[string][]byte{
				"question for a new key": r.Created.Challenge, "address of a new key": domain, "question": r.Used.Challenge,
				"client data": r.Used.ClientData, "authenticator data": r.Used.AuthData, "signature": r.Used.Signature,
			} {
				for bit := range len(part) * 8 {
					part[bit/8] ^= 1 << (bit % 8)
					if _, err := r.Check(); err == nil {
						t.Errorf("%s: took the %s with bit %d changed", r.Device, what, bit)
					}
					part[bit/8] ^= 1 << (bit % 8)
				}
			}
		})
	}
}
