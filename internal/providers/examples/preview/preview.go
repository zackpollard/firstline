// Package preview is an example of a publish target. It has no settings, and keeps the last
// copy in memory.
package preview

import (
	"context"
	"errors"
	"maps"
	"sync"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/publish/targets"
)

var (
	mu   sync.Mutex
	last targets.Files
)

// Last is what was published last.
func Last() targets.Files {
	mu.Lock()
	defer mu.Unlock()
	return maps.Clone(last)
}

func upload(ctx context.Context, _ integration.Runtime, _ targets.Target, files targets.Files, _ string) error {
	if len(files["index.html"]) == 0 {
		return errors.New("there's no front page")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	mu.Lock()
	defer mu.Unlock()
	last = maps.Clone(files)
	return nil
}

func Definition() targets.Definition {
	return targets.Definition{
		Info:    integration.Info{Kind: "preview", Name: "Preview", Description: "The last copy, in memory.", Docs: "docs/integrations.md#publish-targets"},
		Upload:  upload,
		Example: func(string) targets.Target { return targets.Target{} },
	}
}
