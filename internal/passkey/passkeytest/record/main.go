// Command record keeps what a real device answers when it makes and uses a passkey, for the test that goes
// through internal/passkey/testdata/devices. Only that shows what a phone, Windows Hello or a USB key really
// sends. In the repository:
//
//	go run ./internal/passkey/passkeytest/record
//
// Then open http://localhost:8099 in a browser on the same computer. A phone needs an https address with a name
// that leads here, and any will do, for example one that lasts as long as the command that makes it:
//
//	cloudflared tunnel --url http://localhost:8099
//	go run ./internal/passkey/passkeytest/record -at https://what-it-said.example.com
//
// The address and the name of the browser stay in the file, which is public. So don't use the address of a real
// installation. The passkey is for an account that doesn't exist, and can be deleted on the device afterwards.
package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/passkey"
	"github.com/zackpollard/firstline/internal/passkey/passkeytest"
)

//go:embed page.html
var page []byte

const listen = "127.0.0.1:8099"

func main() {
	at := flag.String("at", "http://localhost:8099", "the address that the browser opens")
	to := flag.String("to", "internal/passkey/testdata/devices", "the folder for the recordings")
	flag.Parse()
	address, err := url.Parse(*at)
	if err != nil {
		log.Fatal(err)
	}
	site := passkey.At(address)
	if site.Origin == "" {
		log.Fatalf("browsers have no passkeys at %s: it takes https and a name", *at)
	}
	if err := os.MkdirAll(*to, 0o750); err != nil {
		log.Fatal(err)
	}
	fmt.Println("Open", site.Origin)
	server := &http.Server{Addr: listen, Handler: handler(site, *to), ReadTimeout: time.Minute}
	log.Fatal(server.ListenAndServe())
}

// handler shows the page and keeps what it sends. Somebody else can find a public address too, so all they can
// do is add a file with a name of its own.
func handler(site passkey.Site, folder string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(page)
	})
	mux.HandleFunc("POST /", func(w http.ResponseWriter, r *http.Request) {
		says, err := save(http.MaxBytesReader(w, r.Body, 64<<10), r.UserAgent(), site, folder)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		fmt.Println(says)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = fmt.Fprintln(w, says) //nolint:gosec // as plain text
	})
	return mux
}

var notInNames = regexp.MustCompile(`[^a-z0-9]+`)

// save writes a recording down, also one that Firstline refuses: that's the kind that's worth having.
func save(body io.Reader, browser string, site passkey.Site, folder string) (says string, err error) {
	var r passkeytest.Recording
	if err := json.NewDecoder(body).Decode(&r); err != nil {
		return "", err
	}
	name := strings.Trim(notInNames.ReplaceAllString(strings.ToLower(r.Device), "-"), "-")
	if name == "" || len(name) > 80 {
		return "", errors.New("say in a few words what device it is")
	}
	r.Browser, r.Site = browser, passkeytest.Address(site)
	synced, refused := r.Check()
	r.Synced = synced
	var text bytes.Buffer
	to := json.NewEncoder(&text)
	to.SetEscapeHTML(false)
	to.SetIndent("", "\t")
	if err := to.Encode(r); err != nil {
		return "", err
	}
	name += ".json"
	file, err := os.OpenFile(filepath.Join(folder, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return "", fmt.Errorf("there's a recording called %s already; use another name, or delete that one", name)
	}
	if err != nil {
		return "", err
	}
	if _, err := file.Write(text.Bytes()); err != nil {
		return "", errors.Join(err, file.Close())
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	if refused != nil {
		return fmt.Sprintf("Firstline refuses this: %s. It's in %s all the same. Find out why before a release.", refused, name), nil
	}
	kind := "not synced"
	if synced {
		kind = "synced"
	}
	return fmt.Sprintf("Firstline takes it (%s). It's in %s. You can delete the passkey on the device.", kind, name), nil
}
