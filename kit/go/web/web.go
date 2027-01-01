// Package web lets libraries that speak through net/http work inside of a plugin. Importing it is enough
// for the ones that use Go's default client or transport.
package web

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	firstline "github.com/zackpollard/firstline/kit/go"
)

// Transport sends requests through Firstline. A library that brings a transport of its own usually takes
// this one as an option. A deadline that's shorter than Firstline's 10 seconds for a request doesn't
// interrupt one, because nothing else runs in a module while it waits.
type Transport struct{}

// connection are headers that belong to the connection, which Firstline makes. Go's own transport doesn't
// send most of them as they are either, but libraries set them.
var connection = []string{"Host", "Connection", "Content-Length", "Transfer-Encoding", "Te", "Trailer", "Keep-Alive", "Expect", "Accept-Encoding"}

func (Transport) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		defer r.Body.Close()
		var err error
		if body, err = io.ReadAll(r.Body); err != nil {
			return nil, err
		}
	}
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	if r.Header.Get("Upgrade") != "" {
		return nil, errors.New("a connection that stays open can't go through Firstline")
	}
	if r.Host != "" && r.Host != r.URL.Host {
		return nil, errors.New("this request names another Host than its address, and Firstline sends only that one")
	}
	headers := map[string]string{}
	for name, values := range r.Header {
		name = http.CanonicalHeaderKey(name)
		if !slices.Contains(connection, name) && !strings.HasPrefix(name, "Proxy-") && len(values) > 0 {
			headers[name] = strings.Join(values, ", ")
		}
	}
	// Go has made a header of a login by now, and never sends what follows a #.
	to := *r.URL
	to.User, to.Fragment, to.RawFragment = nil, "", ""
	ask := firstline.Request{Method: r.Method, Headers: headers, Body: body}
	if m, ok := r.Context().Value(marked{}).(mark); ok && m.which(r) {
		ask.Delivers = m.yes
	}
	a := firstline.Fetch(to.String(), ask)
	if a.Err != nil {
		return nil, a.Err
	}
	h := http.Header{}
	for name, value := range a.Headers {
		h.Set(name, value)
	}
	if len(a.Cookies) > 0 {
		h["Set-Cookie"] = a.Cookies
	}
	return &http.Response{
		Request: r, Status: strconv.Itoa(a.Status) + " " + http.StatusText(a.Status), StatusCode: a.Status,
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: h, ContentLength: int64(len(a.Body)), Body: io.NopCloser(bytes.NewReader(a.Body)),
	}, nil
}

type marked struct{}

type mark struct {
	yes   firstline.Yes
	which func(*http.Request) bool
}

// Delivers marks the request that hands a page over, for a channel that sends through a library. A library
// may sign in first with the same context, and that mustn't count as the page, so which says which one it is.
func Delivers(ctx context.Context, yes firstline.Yes, which func(*http.Request) bool) context.Context {
	return context.WithValue(ctx, marked{}, mark{yes, which})
}
