package api

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

// uploadPause is how long an upload can stand still. Gigabytes take a while on a slow line.
const uploadPause = time.Minute

// ByKind is exported, because huma leaves out what's embedded otherwise.
type ByKind struct {
	Kind string `path:"kind" maxLength:"64"`
}

type importSettings struct {
	ByKind
	Body struct {
		Settings map[string]string `json:"settings" doc:"The importer's fields. They're used once and not kept"`
	}
}

// importFile leaves the body where it is, because it's too large to hold in memory, and nobody
// has checked who sends it yet.
type importFile struct {
	ByKind
	body upload
	size int64
}

func (f *importFile) Resolve(ctx huma.Context) []error {
	r, w := humago.Unwrap(ctx)
	f.body, f.size = upload{r.Body, http.NewResponseController(w)}, r.ContentLength
	f.body.wait()
	return nil
}

type upload struct {
	io.Reader
	conn *http.ResponseController
}

func (u upload) wait() { _ = u.conn.SetReadDeadline(time.Now().Add(uploadPause)) } // a test has no connection to set it for

func (u upload) Read(p []byte) (int, error) {
	u.wait()
	return u.Reader.Read(p)
}

type monitorImports struct {
	Kind     string               `json:"kind" maxLength:"64"`
	Monitors []core.MonitorImport `json:"monitors" minItems:"1" maxItems:"500" doc:"The chosen ones, as the preview has them"`
}

type monitorsUse struct {
	IDs     []string `json:"ids" minItems:"1" maxItems:"2000"`
	MuteOld bool     `json:"muteOld,omitempty" doc:"Also mute the checks that they were compared with. What can't change places yet then stays as it is"`
}

type monitorsAsFile struct {
	IDs []string `query:"id,explode" maxItems:"100" doc:"Left out, it's all of them"`
}

// ConfigText is a part of a config file.
type ConfigText struct {
	Text string `json:"text"`
}

func (a *API) registerMonitorImports() {
	handle(a, domain.RoleAdmin, tagSignals, http.MethodPost, "/monitor-imports/{kind}", "previewImport", "What another tool watches and how it would come in. Nothing is added", func(ctx context.Context, in *importSettings) ([]core.Proposal, error) {
		return a.Monitors.PreviewImport(ctx, in.Kind, in.Body.Settings)
	})
	const file = "/monitor-imports/{kind}/file"
	handle(a, domain.RoleAdmin, tagSignals, http.MethodPost, file, "previewImportFile", "The same for a tool whose file has the monitors. It can be up to 4 GB, and it's removed when the answer comes", func(ctx context.Context, in *importFile) ([]core.Proposal, error) {
		return a.Monitors.PreviewImportFile(ctx, in.Kind, in.body, in.size)
	})
	a.OpenAPI().Paths["/api/v1"+file].Post.RequestBody = &huma.RequestBody{Required: true, Content: map[string]*huma.MediaType{
		"application/octet-stream": {Schema: &huma.Schema{Type: huma.TypeString, Format: "binary"}},
	}}
	handleEdit(a, domain.RoleAdmin, tagSignals, http.MethodPost, "/monitors/import", "importMonitors", "Add monitors from another tool, all or none. They're compared with that tool until someone uses them", func(ctx context.Context, in *Sent[monitorImports]) ([]core.ImportedMonitor, error) {
		return a.Monitors.Import(ctx, actor(ctx), in.Body.Kind, in.Body.Monitors)
	})
	handle(a, domain.RoleViewer, tagSignals, http.MethodGet, "/monitors/comparing", "listComparisons", "Monitors that still run beside the tool they came from", func(ctx context.Context, _ *None) ([]core.Comparison, error) {
		return a.Monitors.Comparisons(ctx)
	})
	handleEdit(a, domain.RoleAdmin, tagSignals, http.MethodPost, "/monitors/use", "useMonitors", "Have monitors count that were only compared", func(ctx context.Context, in *Sent[monitorsUse]) ([]core.UsedMonitor, error) {
		out, err := a.Monitors.Use(ctx, actor(ctx), in.Body.IDs, in.Body.MuteOld)
		if err != nil {
			return nil, err
		}
		return out, a.Projector.Recompute(ctx)
	})
	handle(a, domain.RoleViewer, tagSignals, http.MethodGet, "/monitors/config", "getMonitorConfig", "Monitors the way a config file has them", func(ctx context.Context, in *monitorsAsFile) (ConfigText, error) {
		text, err := a.MonitorConfig(ctx, in.IDs)
		return ConfigText{Text: text}, err
	})
}
