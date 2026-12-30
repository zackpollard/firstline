package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/passkey"
	"github.com/zackpollard/firstline/internal/passkey/passkeytest"
)

func answers(d *passkeytest.Device, name string) string {
	r := passkeytest.Recording{Device: name}
	r.Created.Challenge, r.Used.Challenge = []byte("0123456789abcdef"), []byte("fedcba9876543210")
	r.Created.ClientData, r.Created.AuthData, r.Created.PublicKey = d.Create(r.Created.Challenge)
	r.Used.ID, r.Used.User = d.ID, []byte(passkeytest.User)
	r.Used.ClientData, r.Used.AuthData, r.Used.Signature = d.Use(r.Used.Challenge)
	raw, err := json.Marshal(r)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func TestRecording(t *testing.T) {
	folder, site := t.TempDir(), passkey.Site{Domain: "localhost", Origin: "http://localhost:8099"}
	send := func(body string) (int, string) {
		t.Helper()
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		r.Header.Set("User-Agent", "a browser")
		w := httptest.NewRecorder()
		handler(site, folder).ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	d := passkeytest.New(site)
	d.Flags |= passkeytest.CanSync | passkeytest.IsSynced
	if code, says := send(answers(d, " ../iPhone 15, iOS 26.1 ")); code != http.StatusOK || !strings.Contains(says, "Firstline takes it (synced). It's in iphone-15-ios-26-1.json") {
		t.Error(code, says)
	}
	raw, err := os.ReadFile(filepath.Join(folder, "iphone-15-ios-26-1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var r passkeytest.Recording
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatal(err)
	}
	if synced, err := r.Check(); err != nil || !synced || !r.Synced || r.Browser != "a browser" || r.Site.Origin != site.Origin {
		t.Errorf("%v %v %s", synced, err, raw)
	}
	if code, says := send(answers(d, "iPhone 15 iOS 26.1")); code != http.StatusUnprocessableEntity || !strings.Contains(says, "already") {
		t.Error("written over:", code, says)
	}

	// What Firstline refuses is what somebody wants to look at.
	d.Flags = passkeytest.Present
	if code, says := send(answers(d, "Odd key")); code != http.StatusOK || !strings.Contains(says, "Firstline refuses this: making it: the passkey didn't check who you are") {
		t.Error(code, says)
	}
	if _, err := os.Stat(filepath.Join(folder, "odd-key.json")); err != nil {
		t.Error(err)
	}
	for _, body := range []string{"", "[]", answers(d, " / "), answers(d, strings.Repeat("a", 81))} {
		if code, says := send(body); code != http.StatusUnprocessableEntity {
			t.Error(code, says)
		}
	}
	if files, err := os.ReadDir(folder); err != nil || len(files) != 2 {
		t.Error(files, err)
	}
}
