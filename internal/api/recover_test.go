package api

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAbortedAnswersAreCutOff(t *testing.T) {
	s := &Surface{Log: slog.New(slog.DiscardHandler)}
	srv := httptest.NewServer(s.recover(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bug" {
			panic("a bug")
		}
		panic(http.ErrAbortHandler)
	})))
	defer srv.Close()
	if res, err := http.Get(srv.URL + "/bug"); err != nil || res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("a bug should answer 500, got %v %v", res, err)
	}
	if res, err := http.Get(srv.URL + "/abort"); err == nil {
		t.Fatalf("an aborted answer looked complete: %s", res.Status)
	}
}
