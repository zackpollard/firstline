package passkey

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rsa"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"slices"
	"testing"
)

type hexed []byte

func (h *hexed) UnmarshalText(text []byte) (err error) {
	*h, err = hex.DecodeString(string(text))
	return err
}

// The examples that the standard itself gives in section 16, those with a kind of key that Firstline
// takes. In some of them the passkey didn't check who used it, and two were made inside another site.
func TestStandard(t *testing.T) {
	raw, err := os.ReadFile("testdata/standard.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Examples []struct {
			Section, Name string
			Create        struct {
				Challenge, ClientDataJSON, AttestationObject hexed
				ID                                           hexed `json:"credential_id"`
			}
			Get struct{ Challenge, ClientDataJSON, AuthenticatorData, Signature hexed }
		}
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	site := Site{"example.org", "https://example.org"}
	made, used, framed := 0, 0, 0
	for _, e := range doc.Examples {
		authData, public := parts(t, e.Create.AttestationObject)
		want := func(clientData, authData []byte) error {
			switch {
			case bytes.Contains(clientData, []byte(`"crossOrigin":true`)):
				framed++
				return ErrAddress
			case authData[flagsAt]&verified == 0:
				return ErrNobody
			}
			return nil
		}
		k, err := site.Created(e.Create.Challenge, e.Create.ClientDataJSON, authData, public)
		if expected := want(e.Create.ClientDataJSON, authData); !errors.Is(err, expected) {
			t.Errorf("%s %s, making it: %v, want %v", e.Section, e.Name, err, expected)
		} else if err == nil {
			made++
			if !bytes.Equal(k.ID, e.Create.ID) || k.Synced != (authData[flagsAt]&0x10 != 0) {
				t.Errorf("%s %s: %+v", e.Section, e.Name, k)
			}
		}

		k = Key{ID: e.Create.ID, Public: public}
		g := e.Get
		_, err = site.Used(k, g.Challenge, g.ClientDataJSON, g.AuthenticatorData, g.Signature)
		if expected := want(g.ClientDataJSON, g.AuthenticatorData); !errors.Is(err, expected) {
			t.Errorf("%s %s, using it: %v, want %v", e.Section, e.Name, err, expected)
		} else if err == nil {
			used++
		}

		// The signature is right in all of them, and wrong once any bit of anything is another one.
		if err := k.signed(g.ClientDataJSON, g.AuthenticatorData, g.Signature); err != nil {
			t.Errorf("%s %s: %v", e.Section, e.Name, err)
		}
		for name, part := range map[string][]byte{"client data": g.ClientDataJSON, "authenticator data": g.AuthenticatorData, "signature": g.Signature} {
			for bit := range len(part) * 8 {
				part[bit/8] ^= 1 << (bit % 8)
				if k.signed(g.ClientDataJSON, g.AuthenticatorData, g.Signature) == nil {
					t.Errorf("%s %s: took the %s with bit %d changed", e.Section, e.Name, name, bit)
				}
				part[bit/8] ^= 1 << (bit % 8)
			}
		}
		for bit := range len(g.Challenge) * 8 {
			g.Challenge[bit/8] ^= 1 << (bit % 8)
			if _, err := site.Used(k, g.Challenge, g.ClientDataJSON, g.AuthenticatorData, g.Signature); !errors.Is(err, ErrStale) {
				t.Errorf("%s %s: took another challenge: %v", e.Section, e.Name, err)
			}
			g.Challenge[bit/8] ^= 1 << (bit % 8)
		}
	}
	if len(doc.Examples) != 11 || made == 0 || used == 0 || framed != 4 {
		t.Errorf("%d examples, of which %d made a key, %d used one and %d were in a frame", len(doc.Examples), made, used, framed)
	}
}

// parts does what the browser does with getAuthenticatorData() and getPublicKey(). It only knows the
// two forms of a key that the examples have.
func parts(t *testing.T, attestation []byte) (authData, public []byte) {
	t.Helper()
	_, rest, ok := bytes.Cut(attestation, []byte("\x68authData"))
	if !ok {
		t.Fatal("no authenticator data")
	}
	switch rest[0] {
	case 0x58:
		authData = rest[2 : 2+int(rest[1])]
	case 0x59:
		authData = rest[3 : 3+int(binary.BigEndian.Uint16(rest[1:]))]
	default:
		t.Fatalf("authenticator data starts with %x", rest[0])
	}
	key := authData[madeSize+int(binary.BigEndian.Uint16(authData[madeSize-2:])):]
	var err error
	if x, y, ok := bytes.Cut(key, []byte("\x22\x58\x20")); ok && bytes.HasPrefix(x, []byte("\xa5\x01\x02\x03\x26\x20\x01\x21\x58\x20")) {
		point, e := ecdh.P256().NewPublicKey(slices.Concat([]byte{4}, x[10:], y))
		if e != nil {
			t.Fatal(e)
		}
		public, err = x509.MarshalPKIXPublicKey(point)
	} else if n, ok := bytes.CutPrefix(key, []byte("\xa4\x01\x03\x03\x39\x01\x00\x20\x59")); ok {
		size := int(binary.BigEndian.Uint16(n))
		public, err = x509.MarshalPKIXPublicKey(&rsa.PublicKey{N: new(big.Int).SetBytes(n[2 : 2+size]), E: 65537})
		if !bytes.Equal(n[2+size:], []byte("\x21\x43\x01\x00\x01")) {
			t.Fatal("another exponent")
		}
	} else {
		t.Fatalf("a key of another form: %x", key)
	}
	if err != nil {
		t.Fatal(err)
	}
	return authData, public
}
