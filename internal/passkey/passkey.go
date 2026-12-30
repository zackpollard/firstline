// Package passkey checks what a browser answers when it's asked for a passkey, by the steps in
// Web Authentication Level 3, sections 7.1 and 7.2 (https://www.w3.org/TR/webauthn-3/). It asks for
// no attestation, so it never knows who made a device, and the browser hands over a new key in a
// form that Go reads (section 5.2.1.1). Whoever calls it keeps the keys, and looks one up by its ID.
package passkey

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
)

// Site is where passkeys are made for and used. It comes from the settings. A request can claim
// any address.
type Site struct {
	Domain string // the relying party ID
	Origin string
}

// Key is what the server keeps of a passkey. None of it is a secret.
type Key struct {
	ID     []byte
	Public []byte // SubjectPublicKeyInfo
	Synced bool   // there's a copy of it somewhere else, for example with a password manager
}

// The flags in what an authenticator signs (section 6.1).
const (
	present  = 1 << 0 // somebody touched it
	verified = 1 << 2 // and it knows them, by a face, a finger or a PIN
	canSync  = 1 << 3
	synced   = 1 << 4
	hasKey   = 1 << 6
)

const (
	flagsAt   = sha256.Size       // after the hash of the domain
	usedSize  = flagsAt + 1 + 4   // and a counter
	madeSize  = usedSize + 16 + 2 // the model, and how long the ID is
	longestID = 1023              // section 7.1
	shortest  = 16                // for a challenge, section 13.4.3
	smallRSA  = 2048
	largeRSA  = 4096
)

var (
	ErrStale     = errors.New("the browser answered something else than it was asked")
	ErrAddress   = errors.New("the passkey was used at another address")
	ErrNobody    = errors.New("the passkey didn't check who you are; set a PIN for it, or use another one")
	ErrBackup    = errors.New("the passkey says that it has a copy and can't have one")
	ErrSignature = errors.New("the passkey's signature is wrong")
	ErrKind      = errors.New("this kind of passkey isn't supported")
)

// Created checks the answer to navigator.credentials.create() and returns the new key. Nothing proves
// yet that the key belongs to a passkey, only its first use does.
func (s Site) Created(challenge, clientData, authData, public []byte) (Key, error) {
	if err := s.asked("webauthn.create", challenge, clientData); err != nil {
		return Key{}, err
	}
	flags, err := s.answered(authData)
	if err != nil {
		return Key{}, err
	}
	if flags&hasKey == 0 || len(authData) < madeSize {
		return Key{}, ErrStale
	}
	size, rest := int(binary.BigEndian.Uint16(authData[madeSize-2:])), authData[madeSize:]
	if size == 0 || size > longestID || size > len(rest) {
		return Key{}, ErrStale
	}
	if _, err := parse(public); err != nil {
		return Key{}, err
	}
	return Key{ID: bytes.Clone(rest[:size]), Public: bytes.Clone(public), Synced: flags&synced != 0}, nil
}

// Used checks the answer to navigator.credentials.get(), and says whether the key is synced by now.
// The caller has made sure that the key belongs to the person who should have used it.
func (s Site) Used(k Key, challenge, clientData, authData, signature []byte) (isSynced bool, err error) {
	if err := s.asked("webauthn.get", challenge, clientData); err != nil {
		return false, err
	}
	flags, err := s.answered(authData)
	if err != nil {
		return false, err
	}
	return flags&synced != 0, k.signed(clientData, authData, signature)
}

// asked checks what the browser says that it was asked, by whom and where. The passkey signs the
// hash of it. Fields that nobody knows are fine: Chromium adds one now and then, so that everybody
// gets used to it.
func (s Site) asked(kind string, challenge, clientData []byte) error {
	var c map[string]any // and no struct, which would also take "Origin" for "origin"
	if json.Unmarshal(clientData, &c) != nil || c["type"] != kind {
		return ErrStale
	}
	if len(challenge) < shortest || c["challenge"] != base64.RawURLEncoding.EncodeToString(challenge) {
		return ErrStale
	}
	if s.Origin == "" || c["origin"] != s.Origin {
		return ErrAddress
	}
	// Inside a page of somebody else, people can't tell what they agree to.
	if across, there := c["crossOrigin"]; there && across != false {
		return ErrAddress
	}
	if _, there := c["topOrigin"]; there {
		return ErrAddress
	}
	return nil
}

// answered checks what the passkey itself says, and returns its flags.
func (s Site) answered(authData []byte) (flags byte, err error) {
	if len(authData) < usedSize {
		return 0, ErrStale
	}
	if domain := sha256.Sum256([]byte(s.Domain)); !bytes.Equal(authData[:flagsAt], domain[:]) {
		return 0, ErrAddress
	}
	flags = authData[flagsAt]
	switch {
	case flags&present == 0 || flags&verified == 0:
		return 0, ErrNobody
	case flags&synced != 0 && flags&canSync == 0:
		return 0, ErrBackup
	}
	return flags, nil
}

func (k Key) signed(clientData, authData, signature []byte) error {
	public, err := parse(k.Public)
	if err != nil {
		return err
	}
	client := sha256.Sum256(clientData)
	digest := sha256.Sum256(append(bytes.Clone(authData), client[:]...))
	ok := false
	switch p := public.(type) {
	case *ecdsa.PublicKey:
		ok = ecdsa.VerifyASN1(p, digest[:], signature)
	case *rsa.PublicKey:
		ok = rsa.VerifyPKCS1v15(p, crypto.SHA256, digest[:], signature) == nil
	}
	if !ok {
		return ErrSignature
	}
	return nil
}

// parse takes the two kinds that a page asks for: ES256, which nearly every passkey can do, and
// RS256, which is all that Windows Hello can do on some computers.
func parse(der []byte) (crypto.PublicKey, error) {
	public, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, ErrKind
	}
	switch p := public.(type) {
	case *ecdsa.PublicKey:
		if p.Curve == elliptic.P256() {
			return p, nil
		}
	case *rsa.PublicKey:
		if n := p.N.BitLen(); n >= smallRSA && n <= largeRSA {
			return p, nil
		}
	}
	return nil, ErrKind
}
