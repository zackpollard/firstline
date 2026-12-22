// Package directory puts the status page into a folder on this machine.
package directory

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/publish/targets"
)

// The web server that serves these files usually runs as another user.
const (
	dirMode  = 0o755
	fileMode = 0o644
)

// upload replaces files one at a time, pages after the files they need. It never
// swaps the whole directory for a new one: a container that mounts it would be
// left holding the old one.
func upload(ctx context.Context, dir string, files targets.Files) error {
	if dir == "" {
		return errors.New("the publish directory is missing")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if filepath.Dir(dir) == dir {
		return errors.New("choose a publish directory below the filesystem root")
	}
	if err := os.MkdirAll(dir, dirMode); err != nil { //nolint:gosec // public pages
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	old, err := published(root, files)
	if err != nil {
		return err
	}
	delta := files.Diff(old)
	if len(delta.Put)+len(delta.Remove) == 0 {
		return nil
	}
	if err := replace(root, targets.ManifestName, delta.Pending.Bytes()); err != nil {
		return err
	}
	for _, name := range delta.Put {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := replace(root, name, files[name]); err != nil {
			return err
		}
	}
	for _, name := range delta.Remove {
		if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return replace(root, targets.ManifestName, delta.Hashes.Bytes())
}

// published is what Firstline put in the directory, as it is there now. It refuses
// if a new file would replace one that someone else put there.
func published(root *os.Root, files targets.Files) (targets.Manifest, error) {
	old := targets.Manifest{}
	data, err := root.ReadFile(targets.ManifestName)
	if err == nil {
		old, err = targets.ParseManifest(data)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	onDisk := len(old)
	for name, hash := range old {
		b, err := root.ReadFile(name)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		_, wanted := files[name]
		switch {
		case err != nil:
			old[name] = ""
		case targets.Digest(b) == hash:
		case wanted || hash == "":
			old[name] = ""
		default:
			delete(old, name) // someone has put their own there since
		}
	}
	if len(old) < onDisk {
		if err := replace(root, targets.ManifestName, old.Bytes()); err != nil {
			return nil, err
		}
	}
	for name := range files {
		if _, ours := old[name]; ours {
			continue
		}
		if _, err := root.Lstat(name); err == nil {
			return nil, fmt.Errorf("%s already has a file %s that Firstline didn't publish: move it away, or publish to an empty directory", root.Name(), name)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return old, nil
}

func replace(r *os.Root, name string, data []byte) error {
	if err := r.MkdirAll(filepath.Dir(name), dirMode); err != nil {
		return err
	}
	temp := ".publish_" + rand.Text()
	f, err := r.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		return err
	}
	defer func() { _ = r.Remove(temp) }()
	_, err = f.Write(data)
	if closeErr := f.Close(); err != nil {
		return err
	} else if closeErr != nil {
		return closeErr
	}
	return r.Rename(temp, name)
}

func Definition() targets.Definition {
	return targets.Definition{
		Info: integration.Info{
			Kind: "directory", Name: "A folder", Description: "On the machine Firstline runs on, for a web server or a sync job to pick up.", Docs: "docs/config-files.md", Order: 1,
			Fields: []integration.Field{
				{Name: "path", Label: "Folder", Help: "As Firstline sees it. In a container, that's a path inside it, so mount a folder there.", Type: "text", Required: true},
			},
			Display: integration.Display{Place: []integration.Part{{Field: "path", Empty: "No folder set"}}},
		},
		Upload: func(ctx context.Context, _ integration.Runtime, t targets.Target, files targets.Files, _ string) error {
			return upload(ctx, t.Path, files)
		},
		Example: func(dir string) targets.Target { return targets.Target{Path: dir} },
	}
}
