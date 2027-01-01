// Package integrationtest is what the contract tests of every family share: the other side of
// a provider, which misbehaves in the ways that real ones do.
package integrationtest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/integration"
)

// Secret stands for a credential in every example.
const Secret = "private-value"

// patience is how long a provider may take to notice that its time is up.
const patience = 2 * time.Second

// Server gives every request the same answer, and keeps it.
type Server struct {
	// Works answers the way the real service does, as many requests as Good says. What comes after those gets
	// what the fields below say.
	Works http.Handler
	Good  int
	// Breaks ends the answer that Works gives in the middle.
	Breaks bool
	// Status is what it answers with. 0 means that nobody can reach it.
	Status int
	// Hang leaves every request without an answer until its context ends.
	Hang bool
	// Large makes every answer longer than anybody has a use for.
	Large bool

	read atomic.Int64
	mu   sync.Mutex
	sent []Sent
	stop chan struct{}
	bad  func() // hears of each request that Works doesn't get
}

type Sent struct {
	Method string
	Host   string
	Header http.Header
	Body   []byte
}

func (s *Server) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
		r.Body.Close()
	}
	s.mu.Lock()
	s.sent = append(s.sent, Sent{r.Method, r.URL.Host, r.Header.Clone(), body})
	good := s.Works != nil && len(s.sent) <= s.Good
	if s.stop == nil {
		s.stop = make(chan struct{})
	}
	stop := s.stop
	s.mu.Unlock()
	if !good && s.bad != nil {
		s.bad()
	}
	if s.Hang && !good {
		select {
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-stop:
			return nil, errors.New("the test is over")
		}
	}
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	if good || s.Breaks {
		return s.works(r, body, good), nil
	}
	if s.Status == 0 {
		return nil, errors.New("can't reach " + r.URL.String() + ", which said " + Secret)
	}
	var answer io.Reader = strings.NewReader(Secret)
	if s.Large {
		answer = io.LimitReader(&flood{s}, 2*tooMuch)
	}
	return &http.Response{
		Request: r, StatusCode: s.Status, Status: fmt.Sprint(s.Status), Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{"Retry-After": {"45"}, "Content-Type": {"text/plain"}},
		Body:   io.NopCloser(answer),
	}, nil
}

// works lets the real service answer.
func (s *Server) works(r *http.Request, body []byte, whole bool) *http.Response {
	asked := r.Clone(r.Context())
	asked.Body = io.NopCloser(bytes.NewReader(body))
	w := &writer{header: http.Header{}, status: http.StatusOK}
	s.Works.ServeHTTP(w, asked)
	var answer io.Reader = &w.body
	if !whole {
		answer = io.MultiReader(bytes.NewReader(w.body.Bytes()[:w.body.Len()/2]), broken{})
	}
	return &http.Response{
		Request: r, StatusCode: w.status, Status: fmt.Sprint(w.status), Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: w.header, Body: io.NopCloser(answer),
	}
}

// writer keeps what a handler answers.
type writer struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (w *writer) Header() http.Header         { return w.header }
func (w *writer) WriteHeader(status int)      { w.status = status }
func (w *writer) Write(p []byte) (int, error) { return w.body.Write(p) }

// broken is where a connection ends too early.
type broken struct{}

func (broken) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

// tooMuch is what no provider reads of one answer.
const tooMuch = 32 << 20

// flood is a string in JSON that doesn't end, so that a decoder has to keep all of it.
type flood struct{ s *Server }

func (f *flood) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	if n := int64(len(p)); n > 0 && f.s.read.Add(n) == n {
		p[0] = '"'
	}
	return len(p), nil
}

// ReadTooMuch reports whether somebody went on reading a Large answer.
func (s *Server) ReadTooMuch() bool { return s.read.Load() > tooMuch }

// Do makes a Server an integration.HTTP.
func (s *Server) Do(r *http.Request) (*http.Response, error) { return s.RoundTrip(r) }

// Sent is what was asked of it so far.
func (s *Server) Sent() []Sent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Sent(nil), s.sent...)
}

func (s *Server) end() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stop == nil {
		s.stop = make(chan struct{})
	}
	close(s.stop)
}

// Runtime sends everything to the server.
func (s *Server) Runtime(log *slog.Logger) integration.Runtime {
	client := &http.Client{Transport: s, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return integration.NewRuntime(client, clock.System, log)
}

// Notices reports whether do returns once its context has ended, with a server that never
// answers.
func Notices(do func(context.Context, *Server)) bool {
	return NoticesContext(context.Background(), do)
}

// NoticesContext also stops the call when the author interrupts a test.
func NoticesContext(ctx context.Context, do func(context.Context, *Server)) bool {
	s := &Server{Hang: true}
	defer s.end()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	return ends(func() { do(ctx, s) })
}

// NoticesLater is Notices with a service that answers so many requests before it falls silent.
func NoticesLater(ctx context.Context, works http.Handler, good int, do func(context.Context, *Server)) bool {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s := &Server{Works: works, Good: good, Hang: true, bad: cancel}
	defer s.end()
	return ends(func() { do(ctx, s) })
}

func ends(do func()) bool {
	done := make(chan struct{})
	go func() {
		defer close(done)
		do()
	}()
	select {
	case <-done:
		return true
	case <-time.After(patience):
		return false
	}
}

type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

// Logged is everything that's logged while do runs, through its logger or behind its back. No
// other test may run at the same time.
func Logged(do func(*slog.Logger)) string {
	var b buffer
	logger := slog.New(slog.NewTextHandler(&b, &slog.HandlerOptions{Level: slog.LevelDebug}))
	before, writer, flags := slog.Default(), log.Writer(), log.Flags()
	slog.SetDefault(logger)
	defer func() {
		slog.SetDefault(before)
		log.SetOutput(writer)
		log.SetFlags(flags)
	}()
	do(logger)
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// Holds returns whether a text has one of the secrets in it.
func Holds(text string, secrets ...string) bool {
	for _, s := range append(secrets, Secret) {
		if s != "" && strings.Contains(text, s) {
			return true
		}
	}
	return false
}

// Findings collects what's wrong with a provider, each once.
type Findings []string

func (f *Findings) Add(format string, args ...any) {
	text := fmt.Sprintf(format, args...)
	for _, old := range *f {
		if old == text {
			return
		}
	}
	*f = append(*f, text)
}
