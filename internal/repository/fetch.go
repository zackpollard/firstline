package repository

import (
	"bytes"
	"cmp"
	"context"
	"crypto"
	"crypto/ed25519"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/idxfile"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/plumbing/hash"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/githubapp"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/repository/settings"
)

// maxPack is a variable for the tests.
var maxPack int64 = 128 << 20

var errTooLarge = errors.New("the repository is larger than 128 MiB")

// Use only upload-pack. Both transports pass the same branch request to Git,
// without installing a process-wide transport or consulting local Git settings.
// wanted gets the branch's newest commit, and returns an error if it isn't worth a download.
func (s *Service) fetch(ctx context.Context, v domain.Repository, dir string, old plumbing.Hash, wanted func(plumbing.Hash) error) error {
	var c settings.RepositoryCredential
	if !v.Public {
		if err := s.box.OpenJSON(v.ID, v.CredentialEnc, &c); err != nil {
			return errors.New("could not open the stored repository credential")
		}
	}
	u, err := url.Parse(v.URL)
	if err != nil {
		return errors.New("invalid repository URL")
	}
	switch u.Scheme {
	case "https":
		var status int
		sign := func() error {
			c.Username = "x-access-token"
			c.Token, err = s.appTokens.Token(ctx, s.db, s.box, v.URL, "contents", c.Token)
			if err != nil {
				return err
			}
			// The token is from the app as it is now. A change to the app seals this credential again, so that
			// shows whether it's still the app that these settings were approved with.
			now, err := s.db.Repository(ctx, v.ID)
			if err == nil && now.CredentialEnc != v.CredentialEnc || errors.Is(err, domain.ErrNotFound) {
				return errChanged
			}
			return err
		}
		if c.GitHubApp {
			if err := sign(); err != nil {
				return err
			}
		}
		client := outbound.Client(outbound.Options{NoRedirects: true, Timeout: fetchLimit})
		defer client.CloseIdleConnections()
		request := func(body io.Reader) (io.ReadCloser, error) {
			method, suffix := "GET", "/info/refs?service=git-upload-pack"
			if body != nil {
				method, suffix = "POST", "/git-upload-pack"
			}
			req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(v.URL, "/")+suffix, body)
			if err != nil {
				return nil, errors.New("invalid repository address")
			}
			if body != nil {
				req.Header.Set("Content-Type", "application/x-git-upload-pack-request")
			}
			if !v.Public {
				req.SetBasicAuth(cmp.Or(c.Username, "git"), c.Token)
			}
			res, err := client.Do(req)
			if err != nil {
				return nil, errors.New("could not connect to Git over HTTPS, check the address and certificate")
			}
			if res.StatusCode != 200 {
				status, _ = githubapp.Status(res, nil, s.clock.Now())
				res.Body.Close()
				return nil, fmt.Errorf("the Git server returned HTTP %d, check the URL and read access", res.StatusCode)
			}
			return res.Body, nil
		}
		refs, err := request(nil)
		if err != nil && c.GitHubApp && githubapp.Denied(status) {
			if err := sign(); err != nil {
				return err
			}
			refs, err = request(nil)
		}
		if err != nil {
			return err
		}
		defer refs.Close()
		return receive(ctx, v.Branch, dir, old, wanted, refs, request)
	case "ssh":
		return fetchSSH(ctx, u, c, v.Branch, dir, old, wanted)
	default:
		return errors.New("use HTTPS or SSH")
	}
}

func fetchSSH(ctx context.Context, u *url.URL, c settings.RepositoryCredential, branch, dir string, old plumbing.Hash, wanted func(plumbing.Hash) error) error {
	signer, err := ssh.ParsePrivateKey([]byte(c.PrivateKey))
	if err != nil {
		return errors.New("check the SSH private key")
	}
	hosts, err := os.CreateTemp("", "firstline-known-hosts-")
	if err != nil {
		return errors.New("could not prepare SSH host keys")
	}
	defer func() { _ = os.Remove(hosts.Name()) }()
	_, err = hosts.WriteString(c.KnownHosts)
	if closeErr := hosts.Close(); err != nil || closeErr != nil {
		return errors.New("could not save SSH host keys")
	}
	verify, err := knownhosts.New(hosts.Name())
	if err != nil {
		return errors.New("check the SSH knownHosts lines")
	}
	addr := net.JoinHostPort(u.Hostname(), cmp.Or(u.Port(), "22"))
	conn, err := outbound.Dialer(outbound.Options{})(ctx, "tcp", addr)
	if err != nil {
		return errors.New("could not reach the SSH server")
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	clientConn, chans, requests, err := ssh.NewClientConn(conn, addr, &ssh.ClientConfig{
		User: cmp.Or(u.User.Username(), "git"), Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: verify, HostKeyAlgorithms: hostKeyAlgorithms(verify, addr, conn.RemoteAddr(), c.KnownHosts),
	})
	if err != nil {
		return errors.New("SSH connection refused, check the host key, user and private key")
	}
	client := ssh.NewClient(clientConn, chans, requests)
	defer func() { _ = client.Close() }()
	session, err := client.NewSession()
	if err != nil {
		return errors.New("could not open an SSH session")
	}
	stdin, err := session.StdinPipe()
	if err != nil {
		return errors.New("could not open SSH input")
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		return errors.New("could not open SSH output")
	}
	if err := session.Start("git-upload-pack '" + strings.ReplaceAll(u.Path, "'", "'\\''") + "'"); err != nil {
		return errors.New("could not start Git on the SSH server")
	}
	return receive(ctx, branch, dir, old, wanted, stdout, func(body io.Reader) (io.ReadCloser, error) {
		_, err := io.Copy(stdin, body)
		if closeErr := stdin.Close(); err != nil || closeErr != nil {
			return nil, errors.New("could not request the branch over SSH")
		}
		return io.NopCloser(stdout), nil
	})
}

// hostKeyAlgorithms asks a server that has several host keys for one that knownHosts covers.
// Otherwise it answers with the kind the SSH library likes best, and that one may be unknown.
func hostKeyAlgorithms(verify ssh.HostKeyCallback, addr string, remote net.Addr, knownHosts string) []string {
	// No server has this key, so the refusal lists the keys that are expected.
	nobody, err := ssh.NewPublicKey(make(ed25519.PublicKey, ed25519.PublicKeySize))
	var refused *knownhosts.KeyError
	if err != nil || !errors.As(verify(addr, remote, nobody), &refused) {
		return nil
	}
	lines := strings.Split(knownHosts, "\n")
	return slices.DeleteFunc(append(ssh.SupportedAlgorithms().HostKeys, ssh.KeyAlgoRSA), func(algorithm string) bool {
		certificate := strings.Contains(algorithm, "-cert-")
		return !slices.ContainsFunc(refused.Want, func(known knownhosts.KnownKey) bool {
			if strings.HasPrefix(strings.TrimSpace(lines[known.Line-1]), "@cert-authority") {
				return certificate
			}
			// An RSA key can sign in several ways, each with a name of its own.
			return !certificate && (algorithm == known.Key.Type() || known.Key.Type() == ssh.KeyAlgoRSA && strings.HasPrefix(algorithm, "rsa-"))
		})
	})
}

func receive(ctx context.Context, branch, dir string, old plumbing.Hash, wanted func(plumbing.Hash) error, refs io.Reader, request func(io.Reader) (io.ReadCloser, error)) error {
	adv := packp.NewAdvRefs()
	if err := adv.Decode(io.LimitReader(refs, 4<<20)); err != nil {
		return errors.New("could not read Git references, check repository access")
	}
	head, ok := adv.References[plumbing.NewBranchReferenceName(branch).String()]
	if !ok || head.IsZero() {
		return errors.New("configured branch was not found")
	}
	if head == old {
		return nil
	}
	if err := wanted(head); err != nil {
		return err
	}
	req := packp.NewUploadPackRequest()
	req.Wants = []plumbing.Hash{head}
	if !old.IsZero() {
		req.Haves = []plumbing.Hash{old}
	}
	var body bytes.Buffer
	if err := req.UploadRequest.Encode(&body); err != nil {
		return errors.New("could not prepare the Git request")
	}
	if err := req.UploadHaves.Encode(&body, false); err != nil {
		return errors.New("could not prepare Git history")
	}
	body.WriteString("0009done\n")
	response, err := request(&body)
	if err != nil {
		return err
	}
	defer response.Close()
	pack := packp.NewUploadPackResponse(req)
	if err := pack.Decode(response); err != nil {
		return errors.New("the Git server did not return a pack")
	}
	if err := savePack(ctx, dir, pack); err != nil {
		return err
	}
	r, err := git.PlainOpen(dir)
	if err != nil {
		return errors.New("could not open the repository cache")
	}
	if _, err := r.CommitObject(head); err != nil {
		return errors.New("the Git server did not send the branch commit")
	}
	return nil
}

// savePack adds a pack to the cache once all of it is here and checked. go-git's own writer
// can't be stopped while it works through a pack, accepts one that ends right before its
// checksum, and leaves its files behind when it fails.
func savePack(ctx context.Context, dir string, pack io.Reader) error {
	incomplete, unsaved := errors.New("the Git transfer was incomplete"), errors.New("could not save the Git pack")
	// Each fetch uses the same names, so a crash can't leave more than one of them.
	file, err := os.OpenFile(filepath.Join(dir, "incoming.pack"), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return unsaved
	}
	defer func() { _ = os.Remove(file.Name()) }()
	defer file.Close()
	limited := &io.LimitedReader{R: pack, N: maxPack + 1}
	size, err := io.Copy(file, limited)
	if limited.N == 0 {
		return errTooLarge
	}
	if err != nil {
		return incomplete
	}
	// The work takes memory for as many objects as the pack says it has. Each also gets 28 bytes
	// in the index, which counts towards the limit.
	var header [12]byte
	if _, err := file.ReadAt(header[:], 0); err != nil {
		return incomplete
	}
	if int64(binary.BigEndian.Uint32(header[8:]))*28 > maxPack-size {
		return errTooLarge
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return unsaved
	}
	entries := new(idxfile.Writer)
	parser, err := packfile.NewParser(packfile.NewScanner(&untilDone{ctx, file}), entries)
	if err != nil {
		return incomplete
	}
	sum, err := parser.Parse()
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || sum.IsZero() {
		return incomplete
	}
	// The parser doesn't look further than the checksum, so make sure that it's at the end.
	whole := hash.New(crypto.SHA1)
	if _, err := io.Copy(whole, io.NewSectionReader(file, 0, size-hash.Size)); err != nil || !bytes.Equal(whole.Sum(nil), sum[:]) {
		return incomplete
	}
	index, err := entries.Index()
	if err != nil {
		return incomplete
	}
	var encoded bytes.Buffer
	if _, err := idxfile.NewEncoder(&encoded).Encode(index); err != nil {
		return unsaved
	}
	// A pack is only looked for with its index in place.
	name := filepath.Join(dir, "objects", "pack", "pack-"+sum.String())
	if os.WriteFile(name+".idx", encoded.Bytes(), 0600) != nil || os.Rename(file.Name(), name+".pack") != nil {
		return unsaved
	}
	return nil
}

// untilDone is a file that can't be read any more once its context ends.
type untilDone struct {
	ctx  context.Context
	file *os.File
}

func (u *untilDone) Read(p []byte) (int, error) {
	if err := u.ctx.Err(); err != nil {
		return 0, err
	}
	return u.file.Read(p)
}

func (u *untilDone) Seek(offset int64, whence int) (int64, error) { return u.file.Seek(offset, whence) }
