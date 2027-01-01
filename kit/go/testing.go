//go:build !wasip1

package firstline

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// Answer is what the services say in an author's tests, which run without Firstline. The request has its
// Method, Headers, Body and Delivers. A Problem as the Err of a Response stands for one that Firstline
// makes, such as Timeout. It isn't there in a module.
var Answer func(url string, r Request) Response

func say(s said, _ []byte) { fmt.Fprintln(os.Stderr, *s.Text) }

func ask(s said, body []byte) (heard, []byte) {
	if Answer == nil {
		panic("there's no Firstline here to ask. Set firstline.Answer to what the service says")
	}
	r := Answer(*s.URL, Request{Method: s.Method, Headers: s.Headers, Body: body, Delivers: Yes{string(s.Delivers)}})
	if r.Err != nil {
		var p *Problem
		if !errors.As(r.Err, &p) {
			panic("Firstline answers with a Problem, and not with another error")
		}
		return heard{Problem: p.wire()}, nil
	}
	headers := map[string]string{}
	for name, value := range r.Headers {
		headers[strings.ToLower(name)] = value
	}
	return heard{Status: r.Status, Headers: headers, Cookies: r.Cookies, After: int64(r.After / time.Second)}, r.Body
}
