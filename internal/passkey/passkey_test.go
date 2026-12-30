package passkey_test

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"errors"
	"testing"

	"github.com/zackpollard/firstline/internal/passkey"
	"github.com/zackpollard/firstline/internal/passkey/passkeytest"
)

var (
	home      = passkey.Site{Domain: "firstline.example.com", Origin: "https://firstline.example.com"}
	challenge = []byte("0123456789abcdef0123456789abcdef")
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestMakingAndUsingOne(t *testing.T) {
	d := passkeytest.New(home)
	client, auth, public := d.Create(challenge)
	k, err := home.Created(challenge, client, auth, public)
	must(t, err)
	if !bytes.Equal(k.ID, d.ID) || !bytes.Equal(k.Public, public) {
		t.Fatalf("%+v", k)
	}
	next := []byte("another challenge, for the login")
	client, auth, signature := d.Use(next)
	_, err = home.Used(k, next, client, auth, signature)
	must(t, err)

	other := passkeytest.New(home)
	client, auth, signature = other.Use(next)
	if _, err = home.Used(k, next, client, auth, signature); !errors.Is(err, passkey.ErrSignature) {
		t.Error("took another passkey's signature:", err)
	}
}

// Each of these is signed properly, so nothing but the check itself can refuse it.
func TestEachCheck(t *testing.T) {
	says := func(field string, value any) func(*passkeytest.Device) {
		return func(d *passkeytest.Device) { d.Client = func(c map[string]any) { c[field] = value } }
	}
	at := func(domain, origin string) func(*passkeytest.Device) {
		return func(d *passkeytest.Device) { d.Site = passkey.Site{Domain: domain, Origin: origin} }
	}
	flags := func(f byte) func(*passkeytest.Device) { return func(d *passkeytest.Device) { d.Flags = f } }
	for _, tc := range []struct {
		name string
		lie  func(*passkeytest.Device)
		want error
	}{
		{"nothing wrong", func(*passkeytest.Device) {}, nil},
		{"a field that nobody knows", says("other_keys_can_be_added_here", "do not compare clientDataJSON against a template"), nil},
		{"an older browser that doesn't say whether it's a frame", func(d *passkeytest.Device) {
			d.Client = func(c map[string]any) { delete(c, "crossOrigin") }
		}, nil},
		{"another type", says("type", "payment.get"), passkey.ErrStale},
		{"no type", says("type", nil), passkey.ErrStale},
		{"another challenge", says("challenge", "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWc"), passkey.ErrStale},
		{"no challenge", says("challenge", ""), passkey.ErrStale},
		{"another origin", says("origin", "https://evil.example"), passkey.ErrAddress},
		{"another service on the same domain", says("origin", "https://photos.example.com"), passkey.ErrAddress},
		{"a name that only ends like ours", says("origin", "https://evilfirstline.example.com"), passkey.ErrAddress},
		{"a name that only begins like ours", says("origin", "https://firstline.example.com.evil.example"), passkey.ErrAddress},
		{"another port", says("origin", "https://firstline.example.com:8443"), passkey.ErrAddress},
		{"without encryption", says("origin", "http://firstline.example.com"), passkey.ErrAddress},
		{"no origin, only one that's spelled differently", func(d *passkeytest.Device) {
			d.Client = func(c map[string]any) { delete(c, "origin"); c["Origin"] = home.Origin }
		}, passkey.ErrAddress},
		{"inside another site", says("crossOrigin", true), passkey.ErrAddress},
		{"inside another site, in other words", says("crossOrigin", "true"), passkey.ErrAddress},
		{"inside another site that it names", says("topOrigin", "https://evil.example"), passkey.ErrAddress},
		{"a passkey for the parent domain", at("example.com", home.Origin), passkey.ErrAddress},
		{"not touched", flags(passkeytest.Verified), passkey.ErrNobody},
		{"touched by anybody", flags(passkeytest.Present), passkey.ErrNobody},
		{"a copy that can't be", flags(passkeytest.Present | passkeytest.Verified | passkeytest.IsSynced), passkey.ErrBackup},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := passkeytest.New(home)
			client, auth, public := d.Create(challenge)
			k, err := home.Created(challenge, client, auth, public)
			must(t, err)
			tc.lie(d)
			client, auth, public = d.Create(challenge)
			if _, err := home.Created(challenge, client, auth, public); !errors.Is(err, tc.want) {
				t.Errorf("a new one: %v, want %v", err, tc.want)
			}
			client, auth, signature := d.Use(challenge)
			if _, err := home.Used(k, challenge, client, auth, signature); !errors.Is(err, tc.want) {
				t.Errorf("using it: %v, want %v", err, tc.want)
			}
		})
	}
}

// A page that makes a passkey can't be answered with the use of one, and the other way round.
func TestOneAnswerIsNotTheOther(t *testing.T) {
	d := passkeytest.New(home)
	made, madeAuth, public := d.Create(challenge)
	used, usedAuth, signature := d.Use(challenge)
	k, err := home.Created(challenge, made, madeAuth, public)
	must(t, err)
	if _, err := home.Created(challenge, used, madeAuth, public); !errors.Is(err, passkey.ErrStale) {
		t.Error(err)
	}
	if _, err := home.Created(challenge, made, usedAuth, public); !errors.Is(err, passkey.ErrStale) {
		t.Error(err)
	}
	unsaid := bytes.Clone(madeAuth)
	unsaid[32] &^= 1 << 6 // it no longer says that a key follows
	if _, err := home.Created(challenge, made, unsaid, public); !errors.Is(err, passkey.ErrStale) {
		t.Error(err)
	}
	if _, err := home.Used(k, challenge, made, usedAuth, signature); !errors.Is(err, passkey.ErrStale) {
		t.Error(err)
	}
	// Whoever forgot to set a challenge or an address must not let everybody in.
	for _, c := range [][]byte{nil, {}, []byte("fifteen letters")} {
		client, auth, signature := d.Use(c)
		if _, err := home.Used(k, c, client, auth, signature); !errors.Is(err, passkey.ErrStale) {
			t.Errorf("took the challenge %q: %v", c, err)
		}
	}
	d.Site = passkey.Site{}
	client, auth, signature := d.Use(challenge)
	if _, err := (passkey.Site{}).Used(k, challenge, client, auth, signature); !errors.Is(err, passkey.ErrAddress) {
		t.Error("took an answer without an address:", err)
	}
}

// Whether it can be synced isn't whether it is. It can also change later.
func TestSynced(t *testing.T) {
	d := passkeytest.New(home)
	for _, tc := range []struct {
		flags byte
		want  bool
	}{{0, false}, {passkeytest.CanSync, false}, {passkeytest.CanSync | passkeytest.IsSynced, true}} {
		d.Flags = passkeytest.Present | passkeytest.Verified | tc.flags
		client, auth, public := d.Create(challenge)
		k, err := home.Created(challenge, client, auth, public)
		must(t, err)
		client, auth, signature := d.Use(challenge)
		later, err := home.Used(k, challenge, client, auth, signature)
		must(t, err)
		if k.Synced != tc.want || later != tc.want {
			t.Errorf("flags %08b: %v when it was made and %v later, want %v", d.Flags, k.Synced, later, tc.want)
		}
	}
}

func TestKindsOfKeys(t *testing.T) {
	generated := func(k crypto.Signer, err error) crypto.Signer {
		t.Helper()
		must(t, err)
		return k
	}
	_, edwards, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	p256, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(t, err)
	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	must(t, err)
	small, err := rsa.GenerateKey(rand.Reader, 1024)
	must(t, err)
	usual, err := rsa.GenerateKey(rand.Reader, 2048)
	must(t, err)
	for name, tc := range map[string]struct {
		key crypto.Signer
		ok  bool
	}{
		"ES256": {generated(p256, nil), true}, "RS256": {generated(usual, nil), true},
		"ES384": {generated(p384, nil), false}, "Ed25519": {edwards, false}, "RSA with 1024 bits": {generated(small, nil), false},
	} {
		d := passkeytest.New(home)
		d.Signer = tc.key
		client, auth, public := d.Create(challenge)
		k, err := home.Created(challenge, client, auth, public)
		if !tc.ok {
			if !errors.Is(err, passkey.ErrKind) {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		must(t, err)
		client, auth, signature := d.Use(challenge)
		_, err = home.Used(k, challenge, client, auth, signature)
		must(t, err)
	}
	d := passkeytest.New(home)
	client, auth, public := d.Create(challenge)
	for name, der := range map[string][]byte{"nothing": nil, "half a key": public[:40], "more than a key": append(bytes.Clone(public), 0), "a point that isn't on the curve": off(public)} {
		if _, err := home.Created(challenge, client, auth, der); !errors.Is(err, passkey.ErrKind) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := x509.ParsePKIXPublicKey(der); err == nil {
			t.Errorf("%s is a key after all", name)
		}
	}
}

func off(public []byte) []byte {
	wrong := bytes.Clone(public)
	wrong[len(wrong)-1] ^= 1
	return wrong
}

func TestTheIDOfANewKey(t *testing.T) {
	d := passkeytest.New(home)
	for size, ok := range map[int]bool{0: false, 1: true, 1023: true, 1024: false} {
		d.ID = make([]byte, size)
		client, auth, public := d.Create(challenge)
		if _, err := home.Created(challenge, client, auth, public); (err == nil) != ok {
			t.Errorf("an ID of %d bytes: %v", size, err)
		}
	}
}

// Whatever is cut off, it's refused and nothing falls over.
func TestCutShort(t *testing.T) {
	d := passkeytest.New(home)
	made, madeAuth, public := d.Create(challenge)
	k, err := home.Created(challenge, made, madeAuth, public)
	must(t, err)
	used, usedAuth, signature := d.Use(challenge)
	for n := range madeAuth {
		if _, err := home.Created(challenge, made, madeAuth[:n], public); err == nil {
			t.Error("took a new key after", n, "bytes")
		}
	}
	for n := range made {
		if _, err := home.Created(challenge, made[:n], madeAuth, public); err == nil {
			t.Error("took what the browser said about a new key after", n, "bytes")
		}
	}
	for name, whole := range map[string][]byte{"client": used, "auth": usedAuth, "signature": signature} {
		for n := range whole {
			parts := map[string][]byte{"client": used, "auth": usedAuth, "signature": signature}
			parts[name] = whole[:n]
			if _, err := home.Used(k, challenge, parts["client"], parts["auth"], parts["signature"]); err == nil {
				t.Error("took the", name, "after", n, "bytes")
			}
		}
	}
}
