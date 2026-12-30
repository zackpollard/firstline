# Firstline plugins in Go

For plugins that add a secret store, a channel, an alert source or tools, compiled to WebAssembly. Most plugins are better off in JavaScript: it's shorter, anybody can read it before they install it, and there's nothing to compile. Go is for a vendor's library, or for code that you have already.

**No Firstline installs a module yet.** That comes with a later release, and the kit can still change until then. [Code in JavaScript](https://github.com/zackpollard/firstline/blob/main/docs/plugins-code.md) works today.

A module can calculate and ask Firstline for requests to the addresses in its file. It has no files, sockets or programs.

This kit is under [AGPL-3.0](LICENSE), and so is a plugin built with it.

## A secret store

```go
// Secrets from Acme's lockers, which have a number and a label.
package main

import fl "github.com/zackpollard/firstline/kit/go"

type lockers struct{}

func ask(c *fl.Call, path string, answer any) error {
	return fl.Fetch(c.Text("address") + path).
		Expect(fl.Or{401: "it refused. Check the token", 404: "it has no locker with this number"}).
		JSON(answer)
}

func (lockers) Check(c *fl.Call) error { return ask(c, "/me", &struct{}{}) }

func (lockers) List(c *fl.Call) ([]fl.StoreKey, error) {
	var all []struct{ Number, Label string }
	err := ask(c, "/lockers", &all)
	var keys []fl.StoreKey
	for _, l := range all {
		keys = append(keys, fl.StoreKey{Key: l.Number, Name: l.Label})
	}
	return keys, err
}

func (lockers) Fetch(c *fl.Call, number string) (string, error) {
	var locker struct{ Secret string }
	err := ask(c, "/lockers/"+number, &locker)
	return locker.Secret, err
}

func init() { fl.ProvideSecretStore("lockers", lockers{}) }

func main() {}
```

The folder also needs a `go.mod` that has this kit:

```sh
go mod init example.com/lockers
go get github.com/zackpollard/firstline/kit/go
GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -trimpath -ldflags="-s -w" -o main.wasm .
```

That's 3 to 5 MB, and Firstline takes up to 20. [TinyGo](https://tinygo.org) makes about 0.5 MB of the same code:

```sh
tinygo build -target=wasip1 -buildmode=c-shared -no-debug -o main.wasm .
```

It needs Go 1.24 or later, or TinyGo 0.41.1 or later with Go 1.24.13 or later. A module from TinyGo 0.40 crashes at every call.

## What to know

- Call `ProvideSecretStore`, `ProvideChannel`, `ProvideSource` or `ProvideTools` in an `init` function. `main` has to be there and never runs.
- Before each call the kit checks that the kinds and this kind's tools match the plugin's file, even for “Test”.
- `c.Text("address")` is a setting. A secret isn't given to the code unless the plugin's file says `read: true`, because Firstline adds it to the request.
- An error made with `Say`, or a `Problem`, is for people. **Any other error counts as a mistake in the plugin**, and only the plugin's own page shows its text.
- `Remember` keeps a sign-in token for the next call. `Recall` can find an old one or nothing.
- In a channel, exactly one request says `Delivers`: the one that hands the page over. `AnyOK` is any 2xx. `Holds` is for services that say no with a 200.
- What's put into an address goes through `url.PathEscape`, unless its field allows only letters and digits.
- A store call has 10 seconds in all, including requests. A channel call has 30 seconds in all, with 20 seconds for the code. A source has 2 seconds and can't send requests. A tool call has 2 minutes.
- Within that time a call can send up to 100 requests, each with at most 10 seconds. It has 2 seconds of calculating between requests and 64 MB of memory.
- Goroutines can call `Fetch` and `Log` together. Requests go to Firstline one after another, including those from libraries.

## Libraries

Try `GOOS=wasip1 GOARCH=wasm go build` with yours before anything else. If it speaks through `net/http`, import the adapter:

```go
import _ "github.com/zackpollard/firstline/kit/go/web"
```

That's enough for a library that uses Go's default client or transport. One with a transport of its own has to be given `web.Transport{}`, and in TinyGo one with a client of its own too. For a channel, `web.Delivers` picks the request that hands the page over.

If a library says “Connection refused” or TinyGo says “Netdev not set”, it tried to open a connection itself. Give its client `web.Transport{}`. The request never reached the service.

## Tests

`go test` runs on your own computer, without Firstline. Set `Answer` to what the service says, and make a call with `NewCall`:

```go
package main

import (
	"testing"

	fl "github.com/zackpollard/firstline/kit/go"
)

// These run on your own computer, without Firstline: go test.
func TestFetch(t *testing.T) {
	fl.Answer = func(url string, _ fl.Request) fl.Response {
		if url != "https://lockers.example.invalid/lockers/12" {
			return fl.Response{Status: 404}
		}
		return fl.Response{Status: 200, Body: []byte(`{"secret":"open-sesame"}`)}
	}
	c := fl.NewCall(map[string]any{"address": "https://lockers.example.invalid"})
	if secret, err := (lockers{}).Fetch(c, "12"); secret != "open-sesame" || err != nil {
		t.Error(secret, err)
	}
	if _, err := (lockers{}).Fetch(c, "13"); err == nil || err.Error() != "it has no locker with this number" {
		t.Error(err)
	}
}
```
