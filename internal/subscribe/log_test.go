package subscribe

import (
	"io"
	"log/slog"
	"testing"
)

func testLog(t *testing.T) *slog.Logger { return logTo(t.Output()) }

func logTo(w io.Writer) *slog.Logger { return slog.New(slog.NewTextHandler(w, nil)) }
