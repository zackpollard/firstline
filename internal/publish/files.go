package publish

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
)

const manifestName = ".firstline-manifest.json"

type snapshot map[string][]byte
type manifest map[string]string

func validPath(name string) bool {
	return fs.ValidPath(name) && name != "." && name != manifestName && !strings.ContainsAny(name, "\\\x00")
}

func readFiles(tree fs.FS) (snapshot, error) {
	files := snapshot{}
	err := fs.WalkDir(tree, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !validPath(name) || !d.Type().IsRegular() {
			return errors.New("invalid snapshot file")
		}
		files[name], err = fs.ReadFile(tree, name)
		return err
	})
	if err != nil {
		return nil, errors.New("could not read the rendered status page")
	}
	return files, nil
}

func digest(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }

func isPage(name string) bool { return strings.EqualFold(path.Ext(name), ".html") }

func parseManifest(data []byte) (manifest, error) {
	var m manifest
	bad := errors.New(manifestName + " is damaged, so Firstline can't tell which files are its own: delete everything it published, that file included, to start again")
	if json.Unmarshal(data, &m) != nil || m == nil {
		return nil, bad
	}
	for name, hash := range m {
		_, err := hex.DecodeString(hash)
		if !validPath(name) || err != nil || (hash != "" && len(hash) != 64) {
			return nil, bad
		}
	}
	return m, nil
}

func (m manifest) bytes() []byte { b, _ := json.Marshal(m); return b }

// changes is what an upload has to do. put has pages after the files they need.
type changes struct {
	hashes, pending manifest
	put, remove     []string
}

func (f snapshot) diff(old manifest) changes {
	d := changes{hashes: manifest{}, pending: maps.Clone(old)}
	for name, data := range f {
		hash := digest(data)
		d.hashes[name] = hash
		if old[name] != hash {
			d.put = append(d.put, name)
			// An upload can stop halfway. Writing down first which files it was
			// about to touch lets the next one replace or remove them.
			d.pending[name] = ""
		}
	}
	for name := range old {
		if _, ok := f[name]; !ok {
			d.remove = append(d.remove, name)
			d.pending[name] = ""
		}
	}
	slices.Sort(d.remove)
	slices.SortFunc(d.put, func(a, b string) int {
		if isPage(a) != isPage(b) {
			if isPage(a) {
				return 1
			}
			return -1
		}
		return strings.Compare(a, b)
	})
	return d
}
