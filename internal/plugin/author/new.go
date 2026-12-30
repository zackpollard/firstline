package author

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/plugin/file"
)

//go:embed template
var template embed.FS

// What New can start, each in a folder of template.
const (
	WithContent     = "content"
	WithSecretStore = "secret-store"
)

// New writes a folder with a small plugin that works, and returns the files in it.
func New(dir, id, with string) ([]string, error) {
	if !domain.PluginID.MatchString(id) || strings.HasSuffix(id, "-") || strings.Contains(id, "--") {
		return nil, errors.New("give it a name of 2 to 32 lowercase letters, digits and single dashes, with a letter first")
	}
	if file.Reserved(id) {
		return nil, errors.New("give it a name of your own, because this one looks like a part of Firstline")
	}
	target := filepath.Join(dir, id)
	if err := os.Mkdir(target, 0o755); errors.Is(err, os.ErrExist) { //nolint:gosec // it's meant to be shared
		return nil, fmt.Errorf("there's something at %s already", id)
	} else if err != nil {
		return nil, fmt.Errorf("the folder %s can't be made here: %w", domain.Visible(target), errors.Unwrap(err))
	}
	words := strings.ReplaceAll(id, "-", " ")
	fill := strings.NewReplacer("example-name", id, "Example name", strings.ToUpper(words[:1])+words[1:])
	var written []string
	write := func(name, text string) error {
		written = append(written, id+"/"+name)
		return os.WriteFile(filepath.Join(target, name), []byte(text), 0o644) //nolint:gosec // it's meant to be shared
	}
	root, err := fs.Sub(template, "template/"+with)
	if err != nil {
		return nil, err
	}
	err = fs.WalkDir(root, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return err
		}
		if d.IsDir() {
			return os.Mkdir(filepath.Join(target, name), 0o755) //nolint:gosec // see above
		}
		raw, err := fs.ReadFile(root, name)
		if err != nil {
			return err
		}
		return write(strings.ReplaceAll(name, "example-name", id), fill.Replace(string(raw)))
	})
	if err == nil && with != WithContent {
		err = write(TypesFile, Types())
	}
	return written, err
}
