// Package secretbox seals small secrets for storage with AES-256-GCM.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const version = "v1."

// ErrOpen means the key is wrong or the value was damaged.
var ErrOpen = errors.New("can't open a stored secret: was FIRSTLINE_SECRET_KEY changed?")

type Box struct {
	aead cipher.AEAD
	root []byte
}

// New derives the sealing key from any secret of at least 32 characters.
func New(secret string) (*Box, error) {
	if len(secret) < 32 {
		return nil, errors.New("the secret key must be at least 32 characters")
	}
	key, err := hkdf.Key(sha256.New, []byte(secret), nil, "firstline secretbox v1", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead, root: []byte(secret)}, nil
}

// Load reads the key in path.
func Load(path string) (*Box, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read secret key: %w", err)
	}
	return New(strings.TrimSpace(string(data)))
}

// LoadOrCreate reads the key in path, creating it on first use.
func LoadOrCreate(path string) (*Box, error) {
	box, err := Load(path)
	if !errors.Is(err, os.ErrNotExist) {
		return box, err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	key := base64.RawStdEncoding.EncodeToString(raw)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, []byte(key), 0o600); err != nil {
		return nil, fmt.Errorf("save secret key: %w", err)
	}
	return New(key)
}

// Derive returns a separate 32-byte key for another purpose.
func (b *Box) Derive(purpose string) []byte {
	key, err := hkdf.Key(sha256.New, b.root, nil, "firstline "+purpose, 32)
	if err != nil {
		panic(err)
	}
	return key
}

// Seal encrypts plain. Context ties the result to where it's stored, so a sealed
// value can't be moved to another row or column.
func (b *Box) Seal(context, plain string) string {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic(err)
	}
	return version + base64.RawStdEncoding.EncodeToString(b.aead.Seal(nonce, nonce, []byte(plain), []byte(context)))
}

func (b *Box) Open(context, sealed string) (string, error) {
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(sealed, version))
	if err != nil || !strings.HasPrefix(sealed, version) || len(raw) < b.aead.NonceSize() {
		return "", ErrOpen
	}
	n := b.aead.NonceSize()
	plain, err := b.aead.Open(nil, raw[:n], raw[n:], []byte(context))
	if err != nil {
		return "", ErrOpen
	}
	return string(plain), nil
}

func (b *Box) SealJSON(context string, v any) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return b.Seal(context, string(data)), nil
}

func (b *Box) OpenJSON(context, sealed string, v any) error {
	plain, err := b.Open(context, sealed)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(plain), v)
}
