package script

import (
	"bytes"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1" //nolint:gosec // some services still sign with HMAC-SHA1
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"hash"
)

func hasher(name string) func() hash.Hash {
	switch name {
	case "sha256":
		return sha256.New
	case "sha512":
		return sha512.New
	}
	return sha1.New // which some services still sign with
}

func sum(name string, data []byte) []byte {
	h := hasher(name)()
	h.Write(data)
	return h.Sum(nil)
}

func mac(name string, key, data []byte) []byte {
	h := hmac.New(hasher(name), key)
	h.Write(data)
	return h.Sum(nil)
}

var errFit = errors.New("decrypt: the key, the iv and the data don't belong together")

// block returns the cipher for a key, and for aes-gcm what seals with it.
func block(name string, key, iv []byte) (cipher.Block, cipher.AEAD, error) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, errors.New("an AES key has 16, 24 or 32 bytes")
	}
	if name == "aes-cbc" {
		if len(iv) != aes.BlockSize {
			return nil, nil, errors.New("the iv of aes-cbc has 16 bytes")
		}
		return b, nil, nil
	}
	if len(iv) != 12 {
		return nil, nil, errors.New("the iv of aes-gcm has 12 bytes")
	}
	g, err := cipher.NewGCM(b)
	return b, g, err
}

func encrypt(name string, key, iv, data []byte) ([]byte, error) {
	b, g, err := block(name, key, iv)
	if err != nil {
		return nil, err
	}
	if g != nil {
		return g.Seal(nil, iv, data, nil), nil
	}
	pad := aes.BlockSize - len(data)%aes.BlockSize
	out := append(bytes.Clone(data), bytes.Repeat([]byte{byte(pad)}, pad)...)
	cipher.NewCBCEncrypter(b, iv).CryptBlocks(out, out)
	return out, nil
}

func decrypt(name string, key, iv, data []byte) ([]byte, error) {
	b, g, err := block(name, key, iv)
	if err != nil {
		return nil, err
	}
	if g != nil {
		out, err := g.Open(nil, iv, data, nil)
		if err != nil {
			return nil, errFit
		}
		return out, nil
	}
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, errFit
	}
	out := make([]byte, len(data))
	cipher.NewCBCDecrypter(b, iv).CryptBlocks(out, data)
	pad := int(out[len(out)-1])
	if pad == 0 || pad > aes.BlockSize || !bytes.Equal(out[len(out)-pad:], bytes.Repeat([]byte{byte(pad)}, pad)) {
		return nil, errFit
	}
	return out[:len(out)-pad], nil
}

// sign makes a signature as a JWT has it: for ES256 that's r and s, with 32 bytes each.
func sign(name string, key, data []byte) ([]byte, error) {
	b, _ := pem.Decode(key)
	if b == nil {
		return nil, errors.New("sign: the key has to be PEM")
	}
	k, err := x509.ParsePKCS8PrivateKey(b.Bytes)
	if err != nil {
		if k, err = x509.ParsePKCS1PrivateKey(b.Bytes); err != nil {
			if k, err = x509.ParseECPrivateKey(b.Bytes); err != nil {
				return nil, errors.New("sign: this key can't be read")
			}
		}
	}
	digest := sha256.Sum256(data)
	switch k := k.(type) {
	case *rsa.PrivateKey:
		if name == "RS256" {
			return rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, digest[:])
		}
	case *ecdsa.PrivateKey:
		if name == "ES256" && k.Curve.Params().BitSize == 256 {
			r, s, err := ecdsa.Sign(rand.Reader, k, digest[:])
			if err != nil {
				return nil, err
			}
			out := make([]byte, 64)
			r.FillBytes(out[:32])
			s.FillBytes(out[32:])
			return out, nil
		}
	}
	return nil, errors.New("sign: this isn't a key for " + name)
}
