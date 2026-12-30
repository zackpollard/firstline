package passkey_test

import (
	"net/url"
	"testing"

	"github.com/zackpollard/firstline/internal/passkey"
	"github.com/zackpollard/firstline/internal/passkey/passkeytest"
)

func TestWhereTheSiteIs(t *testing.T) {
	for address, want := range map[string]passkey.Site{
		"https://firstline.example.com":      {Domain: "firstline.example.com", Origin: "https://firstline.example.com"},
		"https://Firstline.Example.COM":      {Domain: "firstline.example.com", Origin: "https://firstline.example.com"},
		"https://firstline.example.com:443":  {Domain: "firstline.example.com", Origin: "https://firstline.example.com"},
		"https://firstline.example.com:8443": {Domain: "firstline.example.com", Origin: "https://firstline.example.com:8443"},
		"https://xn--bcher-kva.example":      {Domain: "xn--bcher-kva.example", Origin: "https://xn--bcher-kva.example"},
		"https://firstline.lan":              {Domain: "firstline.lan", Origin: "https://firstline.lan"},
		"https://firstline.home.arpa":        {Domain: "firstline.home.arpa", Origin: "https://firstline.home.arpa"},
		"https://firstline":                  {Domain: "firstline", Origin: "https://firstline"},
		"http://localhost:8080":              {Domain: "localhost", Origin: "http://localhost:8080"},
		"http://localhost:80":                {Domain: "localhost", Origin: "http://localhost"},
		"http://firstline.localhost:8080":    {Domain: "firstline.localhost", Origin: "http://firstline.localhost:8080"},
		// Nothing works at these.
		"http://firstline.lan":         {},
		"http://firstline.example.com": {},
		"http://notlocalhost":          {},
		"https://192.0.2.10":           {},
		"https://10.1":                 {},
		"http://127.0.0.1:8080":        {},
		"https://[2001:db8::1]:8443":   {},
		"http://[::1]:8080":            {},
	} {
		public, err := url.Parse(address)
		must(t, err)
		if got := passkey.At(public); got != want {
			t.Errorf("%s: %+v, want %+v", address, got, want)
		}
	}
	if got := passkey.At(nil); got != (passkey.Site{}) {
		t.Errorf("no address: %+v", got)
	}
}

func TestNothingWorksWithoutASite(t *testing.T) {
	var none passkey.Site
	d := passkeytest.New(none)
	client, auth, public := d.Create(challenge)
	if _, err := none.Created(challenge, client, auth, public); err == nil {
		t.Error("made one")
	}
}
