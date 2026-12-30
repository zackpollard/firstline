// Package passkeytest has a passkey made of software, for tests.
package passkeytest

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"

	"github.com/zackpollard/firstline/internal/passkey"
)

// The flags that a device sets. Synced ones have both of the last two.
const (
	Present  byte = 1 << 0
	Verified byte = 1 << 2
	CanSync  byte = 1 << 3
	IsSynced byte = 1 << 4
)

// Device answers like a browser with a passkey. Change its fields to make it lie.
type Device struct {
	Site   passkey.Site
	ID     []byte
	Signer crypto.Signer
	Flags  byte
	// Client changes what the browser says that it was asked. It can be nil.
	Client func(map[string]any)
}

// New makes a passkey for a site, not synced.
func New(site passkey.Site) *Device {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	id := make([]byte, 32)
	_, _ = rand.Read(id) // it never fails
	return &Device{Site: site, ID: id, Signer: key, Flags: Present | Verified}
}

// Create answers navigator.credentials.create().
func (d *Device) Create(challenge []byte) (clientData, authData, public []byte) {
	public, err := x509.MarshalPKIXPublicKey(d.Signer.Public())
	if err != nil {
		panic(err)
	}
	authData = d.authData(1 << 6)
	authData = append(authData, make([]byte, 16)...)
	authData = binary.BigEndian.AppendUint16(authData, uint16(len(d.ID)))
	authData = append(authData, d.ID...)
	// Here a device has the key once more, in another format. Nobody reads that.
	return d.clientData("webauthn.create", challenge), authData, public
}

// Use answers navigator.credentials.get().
func (d *Device) Use(challenge []byte) (clientData, authData, signature []byte) {
	clientData, authData = d.clientData("webauthn.get", challenge), d.authData(0)
	client := sha256.Sum256(clientData)
	digest := sha256.Sum256(append(bytes.Clone(authData), client[:]...))
	signature, err := d.Signer.Sign(rand.Reader, digest[:], crypto.SHA256)
	if err != nil {
		panic(err)
	}
	return clientData, authData, signature
}

func (d *Device) clientData(kind string, challenge []byte) []byte {
	says := map[string]any{"type": kind, "challenge": base64.RawURLEncoding.EncodeToString(challenge), "origin": d.Site.Origin, "crossOrigin": false}
	if d.Client != nil {
		d.Client(says)
	}
	raw, err := json.Marshal(says)
	if err != nil {
		panic(err)
	}
	return raw
}

func (d *Device) authData(more byte) []byte {
	domain := sha256.Sum256([]byte(d.Site.Domain))
	return append(append(domain[:], d.Flags|more), 0, 0, 0, 0) // synced ones always count to 0
}
