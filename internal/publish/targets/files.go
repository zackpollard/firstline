package targets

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

// ManifestName is the file in which Firstline keeps which files it put somewhere.
const ManifestName = ".firstline-manifest.json"

// Files are the status page, by the path below the place it goes to.
type Files map[string][]byte

// Manifest is the digest of every file that Firstline put somewhere. It's empty for a file
// that an upload may or may not have finished.
type Manifest map[string]string

func ValidPath(name string) bool {
	return fs.ValidPath(name) && name != "." && name != ManifestName && !strings.ContainsAny(name, "\\\x00")
}

func Digest(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }

// IsPage reports whether a file needs others to look right.
func IsPage(name string) bool { return strings.EqualFold(path.Ext(name), ".html") }

// ParseManifest reads what Manifest.Bytes wrote. Its error says what to do about it.
func ParseManifest(data []byte) (Manifest, error) {
	var m Manifest
	bad := errors.New(ManifestName + " is damaged, so Firstline can't tell which files are its own: delete everything it published, that file included, to start again")
	if json.Unmarshal(data, &m) != nil || m == nil {
		return nil, bad
	}
	for name, hash := range m {
		_, err := hex.DecodeString(hash)
		if !ValidPath(name) || err != nil || (hash != "" && len(hash) != 64) {
			return nil, bad
		}
	}
	return m, nil
}

func (m Manifest) Bytes() []byte { b, _ := json.Marshal(m); return b }

// Changes is what an upload has to do. Write Pending down first, then the files in Put, in
// which pages come after what they need, then remove the ones in Remove, and write Hashes
// down last. The next upload can then clean up after one that stopped halfway.
type Changes struct {
	Hashes, Pending Manifest
	Put, Remove     []string
}

// Diff compares the files with what's there.
func (f Files) Diff(old Manifest) Changes {
	d := Changes{Hashes: Manifest{}, Pending: Manifest{}}
	maps.Copy(d.Pending, old)
	for name, data := range f {
		hash := Digest(data)
		d.Hashes[name] = hash
		if old[name] != hash {
			d.Put = append(d.Put, name)
			// An upload can stop halfway. Writing down first which files it was
			// about to touch lets the next one replace or remove them.
			d.Pending[name] = ""
		}
	}
	for name := range old {
		if _, ok := f[name]; !ok {
			d.Remove = append(d.Remove, name)
			d.Pending[name] = ""
		}
	}
	slices.Sort(d.Remove)
	slices.SortFunc(d.Put, func(a, b string) int {
		if IsPage(a) != IsPage(b) {
			if IsPage(a) {
				return 1
			}
			return -1
		}
		return strings.Compare(a, b)
	})
	return d
}

// Prefix is a setting for a folder below the top as the start of a path.
func Prefix(raw string) (string, error) {
	p := strings.Trim(raw, "/")
	if p == "" {
		return "", nil
	}
	if !fs.ValidPath(p) || p == "." || strings.Contains(p, "\\") {
		return "", errors.New("invalid publish prefix")
	}
	return p + "/", nil
}
