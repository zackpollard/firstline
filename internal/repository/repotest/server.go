// Package repotest serves a small Git history over SSH on loopback.
package repotest

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-git/go-billy/v5/memfs"
	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/storage/memory"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/repository/settings"
)

type Server struct {
	Input           settings.RepositoryInput
	First, Last     string
	Fetches, Packs  atomic.Int32
	Rewind, Offline atomic.Bool
	// Cut is how many bytes of the pack go missing at its end.
	Cut atomic.Int64

	push   func(title string, files map[string]string) plumbing.Hash
	branch atomic.Pointer[branch]
}

// branch is what a fetch gets: the newest commit, and a pack with all of them.
type branch struct {
	head plumbing.Hash
	pack []byte
}

// Push commits to the branch.
func (s *Server) Push(title string, files map[string]string) { s.Last = s.push(title, files).String() }

func check(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func Start(t testing.TB, title string, files map[string]string) *Server {
	t.Helper()
	fs := memfs.New()
	storage := memory.NewStorage()
	repo, err := git.Init(storage, fs)
	check(t, err)
	tree, err := repo.Worktree()
	check(t, err)
	author := object.Signature{Name: "Ada", Email: "private@example.invalid", When: clock.System.Now().Add(-time.Minute)}
	commit := func(message string, files map[string]string) plumbing.Hash {
		for name, content := range files {
			f, err := fs.Create(name)
			check(t, err)
			_, err = io.WriteString(f, content)
			check(t, err)
			check(t, f.Close())
			_, err = tree.Add(name)
			check(t, err)
		}
		h, err := tree.Commit(message, &git.CommitOptions{Author: &author})
		check(t, err)
		return h
	}
	check(t, fs.Symlink("app.yaml", "current"))
	_, err = tree.Add("current")
	check(t, err)
	first := commit("Start service", map[string]string{"app.yaml": "port: 8080\n"})
	_, key, err := ed25519.GenerateKey(rand.Reader)
	check(t, err)
	host, err := ssh.NewSignerFromKey(key)
	check(t, err)
	// Most servers have several kinds of host key. Only the first is in KnownHosts.
	other, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	check(t, err)
	unpinned, err := ssh.NewSignerFromKey(other)
	check(t, err)
	block, err := ssh.MarshalPrivateKey(key, "test")
	check(t, err)
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if !bytes.Equal(k.Marshal(), host.PublicKey().Marshal()) {
			return nil, fmt.Errorf("unexpected key")
		}
		return nil, nil
	}}
	cfg.AddHostKey(host)
	cfg.AddHostKey(unpinned)
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	check(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	addr := listener.Addr().String()
	s := &Server{First: first.String(), Input: settings.RepositoryInput{
		Name: "deploy", URL: "ssh://git@" + addr + "/team/deploy", Branch: "main",
		Description: "Deployment settings for Photos in app.yaml.",
		Credential: &settings.RepositoryCredential{
			PrivateKey: string(pem.EncodeToMemory(block)),
			KnownHosts: knownhosts.Line([]string{addr}, host.PublicKey()),
		},
	}}
	s.push = func(title string, files map[string]string) plumbing.Hash {
		author.When = author.When.Add(time.Second)
		head := commit(title, files)
		var pack bytes.Buffer
		_, err := packfile.NewEncoder(&pack, storage, false).Encode(slices.Collect(maps.Keys(storage.Objects)), 0)
		check(t, err)
		s.branch.Store(&branch{head, pack.Bytes()})
		return head
	}
	s.Push(title, files)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				s.Fetches.Add(1)
				if s.Offline.Load() {
					return
				}
				sc, chans, requests, err := ssh.NewServerConn(conn, cfg)
				if err != nil {
					return
				}
				defer func() { _ = sc.Close() }()
				go ssh.DiscardRequests(requests)
				channel, ok := <-chans
				if !ok {
					return
				}
				ch, reqs, err := channel.Accept()
				if err != nil {
					return
				}
				defer func() { _ = ch.Close() }()
				req, ok := <-reqs
				var cmd struct{ Command string }
				if !ok || req.Type != "exec" || ssh.Unmarshal(req.Payload, &cmd) != nil || cmd.Command != "git-upload-pack '/team/deploy'" {
					return
				}
				if req.Reply(true, nil) != nil {
					return
				}
				now := s.branch.Load()
				head := now.head
				if s.Rewind.Load() {
					head = first
				}
				adv := packp.NewAdvRefs()
				adv.References["refs/heads/main"] = head
				adv.References["refs/heads/other"] = first
				if adv.Encode(ch) != nil {
					return
				}
				body, err := io.ReadAll(io.LimitReader(ch, 4096))
				wants := func(h plumbing.Hash) bool { return bytes.Contains(body, []byte("want "+h.String())) }
				if err != nil || !wants(head) && !wants(first) || bytes.Count(body, []byte("want ")) != 1 {
					return
				}
				if _, err := io.WriteString(ch, "0008NAK\n"); err != nil {
					return
				}
				s.Packs.Add(1)
				_, _ = ch.Write(now.pack[:len(now.pack)-int(s.Cut.Load())])
				_ = ch.Close()
				_ = sc.Wait() // like sshd, let the client hang up when it has read everything
			}()
		}
	}()
	return s
}

// ServeHTTP serves the same history as the SSH endpoint over smart HTTP.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b := s.branch.Load()
	if r.Method == "GET" {
		refs := packp.NewAdvRefs()
		refs.References["refs/heads/main"] = b.head
		_ = refs.Encode(w)
		return
	}
	_, _ = io.WriteString(w, "0008NAK\n")
	_, _ = w.Write(b.pack)
}
