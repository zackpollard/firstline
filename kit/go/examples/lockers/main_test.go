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
