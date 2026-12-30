//go:build !tinygo

package web

import (
	"context"
	"errors"
	"net"
	"net/http"
)

// Go's own transport stays what it is, because libraries count on its type, and hands everything over. A
// copy of it doesn't have what's registered here, so that one says what to do.
func init() {
	t := http.DefaultTransport.(*http.Transport)
	t.RegisterProtocol("http", Transport{})
	t.RegisterProtocol("https", Transport{})
	t.DialContext = func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("this client has a copy of Go's own transport, which can't reach anything in here. Give it web.Transport{}")
	}
}
