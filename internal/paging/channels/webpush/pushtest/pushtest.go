// Package pushtest is the phone's end of Web Push, for tests: it makes a subscription and opens what
// was sealed for it, the way docs/apps.md describes.
package pushtest

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
)

type Phone struct {
	Private *ecdh.PrivateKey
	Auth    []byte
}

func New() Phone {
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	auth := make([]byte, 16)
	_, _ = rand.Read(auth) // never fails
	return Phone{key, auth}
}

// Subscription is what the phone gives to Firstline.
func (p Phone) Subscription(endpoint string) json.RawMessage {
	encode := base64.RawURLEncoding.EncodeToString
	raw, err := json.Marshal(map[string]any{"endpoint": endpoint, "keys": map[string]string{"p256dh": encode(p.Private.PublicKey().Bytes()), "auth": encode(p.Auth)}})
	if err != nil {
		panic(err)
	}
	return raw
}

var errSealed = errors.New("it isn't sealed for this phone")

// Open unseals one message, by RFC 8291 and RFC 8188.
func (p Phone) Open(body []byte) ([]byte, error) {
	if len(body) < 21 || len(body) < 21+int(body[20]) {
		return nil, errSealed
	}
	salt, size, sender, sealed := body[:16], binary.BigEndian.Uint32(body[16:20]), body[21:21+int(body[20])], body[21+int(body[20]):]
	if len(sealed) > int(size) { // there's only ever one record
		return nil, errSealed
	}
	public, err := ecdh.P256().NewPublicKey(sender)
	if err != nil {
		return nil, errSealed
	}
	shared, err := p.Private.ECDH(public)
	if err != nil {
		return nil, errSealed
	}
	info := "WebPush: info\x00" + string(p.Private.PublicKey().Bytes()) + string(sender)
	secret := derive(shared, p.Auth, info, 32)
	block, err := aes.NewCipher(derive(secret, salt, "Content-Encoding: aes128gcm\x00", 16))
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	padded, err := aead.Open(nil, derive(secret, salt, "Content-Encoding: nonce\x00", 12), sealed, nil)
	if err != nil {
		return nil, errSealed
	}
	// A 2 ends the message, and zeros fill up the rest.
	for end := len(padded) - 1; end >= 0; end-- {
		switch padded[end] {
		case 0:
		case 2:
			return padded[:end], nil
		default:
			return nil, errSealed
		}
	}
	return nil, errSealed
}

func derive(secret, salt []byte, info string, size int) []byte {
	key, err := hkdf.Key(sha256.New, secret, salt, info, size)
	if err != nil {
		panic(err)
	}
	return key
}

// With is a phone with these keys, in the base64 that a subscription uses.
func With(private, auth string) (Phone, error) {
	raw, err := base64.RawURLEncoding.DecodeString(private)
	if err != nil {
		return Phone{}, err
	}
	key, err := ecdh.P256().NewPrivateKey(raw)
	if err != nil {
		return Phone{}, err
	}
	secret, err := base64.RawURLEncoding.DecodeString(auth)
	return Phone{key, secret}, err
}
