//go:build !tinygo

package main

import "net/http"

func copied() *http.Client {
	return &http.Client{Transport: http.DefaultTransport.(*http.Transport).Clone()}
}
