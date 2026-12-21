// Package repository reads one configured branch from a disposable bare Git cache.
package repository

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/githubapp"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
)

const (
	fetchLimit = 20 * time.Second
	// maxPacks is how many fetches a cache takes before it's replaced with a fresh copy. Each
	// adds a pack to look through, and a force push leaves commits behind that nobody can read.
	maxPacks = 20
	// largeRetry is how long a commit that was too large to copy isn't downloaded again. The
	// server may have thrown away old history without a new commit.
	largeRetry = time.Hour
)

type Service struct {
	appTokens githubapp.Cache
	db        *store.Store
	box       *secretbox.Box
	clock     clock.Clock
	dir       string
	locks     sync.Map
	// large has the last download that was too large, by folder.
	large sync.Map
}

type oversized struct {
	marker string
	head   plumbing.Hash
	at     time.Time
}

func New(db *store.Store, box *secretbox.Box, clk clock.Clock, dataDir string) *Service {
	return &Service{db: db, box: box, clock: clk, dir: filepath.Join(dataDir, "repositories")}
}

func (s *Service) Test(ctx context.Context, v domain.Repository) error {
	_, err := s.use(ctx, v, nil)
	return err
}

var (
	errMissing = errors.New("commit not found on this branch")
	errChanged = errors.New("the settings of the repository changed. Try again")
)

type readFunc func(context.Context, *git.Repository, plumbing.Hash) (string, error)

func (s *Service) use(ctx context.Context, v domain.Repository, read readFunc) (string, error) {
	return s.readBranch(ctx, v, v.ID, read, false)
}

// readBranch keeps its copy under name. Each copy has a single branch.
func (s *Service) readBranch(ctx context.Context, v domain.Repository, name string, read readFunc, fresh bool) (string, error) {
	lock, _ := s.locks.LoadOrStore(name, make(chan struct{}, 1))
	gate := lock.(chan struct{})
	select {
	case gate <- struct{}{}:
		defer func() { <-gate }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	dir := filepath.Join(s.dir, name)
	// Never answer from a previous location or with a previous credential.
	marker := fmt.Sprintf("fetched-%x", sha256.Sum256([]byte(v.URL+"\x00"+v.Branch+"\x00"+v.CredentialEnc)))
	_ = swap(dir, marker) // A crash can have cut the last one short.
	r, old, fetched := cached(dir, marker)
	age := s.clock.Now().Sub(fetched)
	if !fresh && read != nil && r != nil && age >= 0 && age <= 30*time.Second {
		out, err := read(ctx, r, old)
		if !errors.Is(err, errMissing) {
			return out, err
		}
	}
	head, err := s.refresh(ctx, v, dir, marker, old)
	if err != nil {
		if fresh || r == nil || read == nil || errors.Is(err, errChanged) {
			return "", err
		}
		out, readErr := read(ctx, r, old)
		return fmt.Sprintf("Fetch failed (%s). Cached copy is %s old.\n%s", err, s.clock.Now().Sub(fetched).Round(time.Second), out), readErr
	}
	if read == nil {
		return "", nil
	}
	// Open it again, because an open repository doesn't notice new packs.
	r, err = git.PlainOpen(dir)
	if err != nil {
		return "", errors.New("could not open the repository cache")
	}
	return read(ctx, r, head)
}

// refresh fetches what's new since old, or a fresh copy once the last one has outgrown its
// use. The last one stays as it was until all of that has worked.
func (s *Service) refresh(ctx context.Context, v domain.Repository, dir, marker string, old plumbing.Hash) (plumbing.Hash, error) {
	target, head, fresh := dir, old, dir+".new"
	if old.IsZero() || overgrown(dir) {
		target, head = fresh, plumbing.ZeroHash
		if err := os.MkdirAll(s.dir, 0700); err != nil {
			return head, errors.New("could not create the repository cache")
		}
		if old.IsZero() && os.RemoveAll(dir) != nil || os.RemoveAll(fresh) != nil {
			return head, errors.New("could not clear the repository cache")
		}
		defer func() {
			if _, err := os.Stat(filepath.Join(fresh, marker)); err != nil { // Otherwise the next call can still swap it in.
				_ = os.RemoveAll(fresh)
			}
		}()
		if _, err := git.PlainInit(fresh, true); err != nil {
			return head, errors.New("could not create the bare repository")
		}
	}
	fetchCtx, cancel := context.WithTimeout(ctx, fetchLimit)
	defer cancel()
	remembered := false
	err := s.fetch(fetchCtx, v, target, head, func(tip plumbing.Hash) error {
		head = tip
		last, _ := s.large.Load(dir)
		big, ok := last.(oversized)
		if remembered = ok && big.marker == marker && big.head == tip && s.clock.Now().Sub(big.at) < largeRetry; remembered {
			return errTooLarge
		}
		return nil
	})
	if err == nil && target == fresh {
		err = checkCloneSize(fresh)
	}
	if errors.Is(err, errTooLarge) {
		if !remembered {
			s.large.Store(dir, oversized{marker, head, s.clock.Now()})
		}
		if head == old { // Only a smaller copy was wanted. The one that's here is up to date.
			target, err = dir, nil
		}
	}
	if fetchCtx.Err() != nil {
		err = errors.New("the Git fetch timed out")
	}
	if err == nil {
		err = save(target, marker, head, s.clock.Now())
	}
	if err == nil && target == fresh {
		err = swap(dir, marker)
	}
	return head, err
}

// save records which commit a copy is good for, and when it was fetched. That's a single step,
// so a refresh that fails or stops earlier changes neither.
func save(dir, marker string, head plumbing.Hash, now time.Time) error {
	next := filepath.Join(dir, "incoming.fetched")
	if os.WriteFile(next, []byte(head.String()), 0600) != nil || os.Chtimes(next, now, now) != nil || os.Rename(next, filepath.Join(dir, marker)) != nil {
		return errors.New("could not record the fetch")
	}
	return nil
}

// cached opens the copy that save recorded, if there is one for these settings.
func cached(dir, marker string) (*git.Repository, plumbing.Hash, time.Time) {
	file := filepath.Join(dir, marker)
	info, statErr := os.Stat(file)
	head, readErr := os.ReadFile(file)
	r, openErr := git.PlainOpen(dir)
	if statErr != nil || readErr != nil || openErr != nil || !plumbing.IsHash(string(head)) {
		return nil, plumbing.ZeroHash, time.Time{}
	}
	return r, plumbing.NewHash(string(head)), info.ModTime()
}

// swap puts a fresh copy in the place of the last one, which stays if that fails. Only a whole
// copy has a marker, so the next call can finish this if it's interrupted.
func swap(dir, marker string) error {
	fresh, last, failed := dir+".new", dir+".old", errors.New("could not replace the repository cache")
	_ = os.RemoveAll(last)
	if _, err := os.Stat(filepath.Join(fresh, marker)); err == nil {
		if err := os.Rename(dir, last); err != nil && !errors.Is(err, os.ErrNotExist) {
			return failed
		}
		if os.Rename(fresh, dir) != nil {
			_ = os.Rename(last, dir)
			return failed
		}
		_ = os.RemoveAll(last)
	}
	return nil
}

func overgrown(dir string) bool {
	// Each pack has an index.
	files, err := os.ReadDir(filepath.Join(dir, "objects", "pack"))
	return err != nil || len(files) >= 2*maxPacks || checkCloneSize(dir) != nil
}

// The index and refs also take space beyond the incoming pack.
func checkCloneSize(dir string) error {
	var total int64
	err := filepath.WalkDir(dir, func(_ string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err == nil {
			total += info.Size()
		}
		return err
	})
	if err != nil {
		return errors.New("could not measure the repository cache")
	}
	if total > maxPack {
		return errTooLarge
	}
	return nil
}
