package publish

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/zackpollard/firstline/internal/id"
)

func directory(ctx context.Context, dir string, files snapshot) error {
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
	if err := os.MkdirAll(dir, 0750); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	old := manifest{}
	data, err := root.ReadFile(manifestName)
	if err == nil {
		old, err = parseManifest(data)
		if err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for name, hash := range old {
		b, err := root.ReadFile(name)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err != nil || digest(b) != hash {
			old[name] = ""
		}
	}
	delta := files.diff(old)
	if len(delta.put)+len(delta.remove) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Reuse unchanged and unrelated files by hard link. A mount point
	// cannot be exchanged, so it gets individual atomic replacements.
	if stage, err := os.MkdirTemp(filepath.Dir(dir), ".firstline-"); err == nil {
		defer func() { _ = os.RemoveAll(stage) }()
		if err := stageDirectory(ctx, dir, stage, files, delta); err == nil {
			return nil
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := replace(root, manifestName, delta.pending.bytes()); err != nil {
		return err
	}
	for _, name := range delta.put {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := replace(root, name, files[name]); err != nil {
			return err
		}
	}
	for _, name := range delta.remove {
		if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return replace(root, manifestName, delta.hashes.bytes())
}

func stageDirectory(ctx context.Context, dir, stage string, files snapshot, d changes) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.ErrUnsupported
	}
	if err := os.Chmod(stage, info.Mode().Perm()); err != nil {
		return err
	}
	err = fs.WalkDir(os.DirFS(dir), ".", func(name string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() && name != "." {
			info, err := e.Info()
			if err != nil {
				return err
			}
			return os.Mkdir(filepath.Join(stage, name), info.Mode().Perm())
		}
		if name == "." || name == manifestName {
			return nil
		}
		hash, owned := d.pending[name]
		if !e.Type().IsRegular() {
			return errors.ErrUnsupported
		}
		if owned && hash == "" {
			return nil
		}
		dest := filepath.Join(stage, name)
		if err := os.MkdirAll(filepath.Dir(dest), 0750); err != nil {
			return err
		}
		return os.Link(filepath.Join(dir, name), dest)
	})
	if err != nil {
		return err
	}
	r, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	for _, name := range d.put {
		if err := replace(r, name, files[name]); err != nil {
			return err
		}
	}
	if err := replace(r, manifestName, d.hashes.bytes()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return exchange(dir, stage)
}

func replace(r *os.Root, name string, data []byte) error {
	if err := r.MkdirAll(filepath.Dir(name), 0750); err != nil {
		return err
	}
	temp := id.New(".publish")
	f, err := r.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0640)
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
