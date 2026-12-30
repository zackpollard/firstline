package passkeytest

import (
	"bytes"
	"fmt"

	"github.com/zackpollard/firstline/internal/passkey"
)

// Recording is what a real device answered when it made a passkey and when it used it. The record command
// makes one, and the tests go through those in internal/passkey/testdata/devices.
type Recording struct {
	Device  string  `json:"device"` // in the words of whoever has it
	Browser string  `json:"browser"`
	Site    Address `json:"site"`
	Synced  bool    `json:"synced"` // as Firstline read it when it was recorded
	Created struct {
		Challenge  []byte `json:"challenge"`
		ClientData []byte `json:"clientData"`
		AuthData   []byte `json:"authData"`
		PublicKey  []byte `json:"publicKey"`
	} `json:"created"`
	Used struct {
		Challenge  []byte `json:"challenge"`
		ID         []byte `json:"id"`
		User       []byte `json:"user"`
		ClientData []byte `json:"clientData"`
		AuthData   []byte `json:"authData"`
		Signature  []byte `json:"signature"`
	} `json:"used"`
}

// Address is a passkey.Site.
type Address struct {
	Domain string `json:"domain"`
	Origin string `json:"origin"`
}

// User is the account that every recording is for.
const User = "usr_recording"

// Check goes through both answers like the sign-in does.
func (r *Recording) Check() (synced bool, err error) {
	site := passkey.Site(r.Site)
	key, err := site.Created(r.Created.Challenge, r.Created.ClientData, r.Created.AuthData, r.Created.PublicKey)
	if err != nil {
		return false, fmt.Errorf("making it: %w", err)
	}
	if !bytes.Equal(r.Used.ID, key.ID) || string(r.Used.User) != User {
		return false, fmt.Errorf("another passkey was used than the one that was made: %x of %q", r.Used.ID, r.Used.User)
	}
	synced, err = site.Used(key, r.Used.Challenge, r.Used.ClientData, r.Used.AuthData, r.Used.Signature)
	if err != nil {
		return false, fmt.Errorf("using it: %w", err)
	}
	return synced, nil
}
