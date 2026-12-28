package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/responder/engines"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/web"
)

var pageTool = tool{spec: domain.ToolSpec{
	Name: domain.ReadWebPage, Class: domain.ClassRead, TargetArg: "url",
	Description: "Read a public web page as text. Follow links to the provider's own documentation. The site sees the address. Leave out credentials, private addresses and runner names.",
	Schema: json.RawMessage(`{"type":"object","properties":{
		"url":{"type":"string","maxLength":1000,"description":"Full HTTP or HTTPS address. At most 200 bytes after the question mark."},
		"find":{"type":"string","maxLength":200,"description":"Only show passages containing this literal text, ignoring case."},
		"offset":{"type":"integer","minimum":0,"maximum":2147483647,"description":"Continue at the byte offset given in the previous answer."}
	},"required":["url"],"additionalProperties":false}`),
}}

var searchTool = tool{spec: domain.ToolSpec{
	Name: domain.SearchWeb, Class: domain.ClassRead, TargetArg: "query",
	Description: "Search the public web through the responder's engine. Read the best sources with read_web_page. The search leaves Firstline, so omit credentials, private addresses and runner names.",
	Schema:      json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","minLength":1,"maxLength":200}},"required":["query"],"additionalProperties":false}`),
}}

// A change of engine only applies to new runs.
func (s *Service) webSettings(ctx context.Context, runID string) (domain.ResponderSettings, engines.Searcher, error) {
	set, err := s.Settings.Settings(ctx)
	r := set.Responder
	if err != nil || !r.Web {
		return r, nil, err
	}
	if runID != "" {
		run, err := s.Store.Run(ctx, runID)
		if err != nil {
			return r, nil, err
		}
		r.Engine, r.Model = run.Engine, run.Model
		if r.MaxCostUSD > 0 {
			r.MaxCostUSD -= run.CostUSD
			if r.MaxCostUSD <= 0 {
				r.MaxCostUSD = -1
			}
		}
	}
	return r, s.Searchers[r.Engine], nil
}

func (s *Service) webTools(ctx context.Context, runID string) ([]tool, error) {
	if s.SecretSpellings == nil {
		return nil, nil
	}
	r, search, err := s.webSettings(ctx, runID)
	if err != nil || !r.Web {
		return nil, err
	}
	var list []tool
	if s.Pages != nil {
		list = append(list, pageTool)
	}
	if search != nil {
		list = append(list, searchTool)
	}
	return list, nil
}

// Check before recording arguments and again before sending them. A secret or a runner
// may have been added while the call waited for approval.
func (s *Service) checkWeb(ctx context.Context, name string, args map[string]any) (web.Guard, error) {
	var g web.Guard
	secrets, err := s.SecretSpellings(ctx)
	if err != nil {
		return g, err
	}
	g.Secrets = secrets
	runners, err := s.Store.Runners(ctx)
	if err != nil {
		return g, err
	}
	for _, r := range runners {
		g.Names = append(g.Names, r.Name)
	}
	if name == domain.SearchWeb {
		q := strings.TrimSpace(args["query"].(string))
		if q == "" || web.Clean(q) != q {
			return g, domain.Invalid("query", "give visible search terms")
		}
		if err := g.Check(q); err != nil {
			return g, domain.Invalid("query", "%s", err)
		}
		args["query"] = q
	} else {
		addr, err := g.Address(args["url"].(string))
		if err != nil {
			return g, domain.Invalid("url", "%s", err)
		}
		args["url"] = addr
		if find, ok := args["find"].(string); ok {
			args["find"] = secrets.Mask(redact.Secrets(find))
		}
	}
	return g, nil
}

func (s *Service) useWeb(ctx context.Context, c domain.ToolCall, t tool) result {
	runID := deref(c.RunID)
	r, search, err := s.webSettings(ctx, runID)
	if err != nil || !r.Web || c.Tool == domain.SearchWeb && search == nil {
		return notRun("web access is unavailable")
	}
	args, err := parseArgs(c.Args)
	if err != nil {
		return notRun("the arguments couldn't be read")
	}
	g, err := s.checkWeb(ctx, c.Tool, args)
	if err != nil {
		return notRun("the address or search can no longer be sent safely")
	}
	if c.Tool == domain.SearchWeb {
		return s.searchWeb(ctx, c, search, r, args["query"].(string), g.Secrets)
	}
	var q web.Request
	if err := json.Unmarshal(c.Args, &q); err != nil {
		return notRun("the address couldn't be read")
	}
	q.Mask = func(text string) string { return g.Secrets.Mask(redact.StoredText(text)) }
	q.Allow = func(address string) error {
		if err := g.Check(address); err != nil {
			return err
		}
		args["url"] = address
		texts, err := argTexts(args)
		if err != nil {
			return err
		}
		p := prepared{tool: t, spec: t.spec, callID: c.ID, texts: texts, incidentID: deref(c.IncidentID)}
		p.target = p.targetText()
		incident, err := s.incident(ctx, p.incidentID)
		if err != nil {
			return errors.New("the page sends us on to another address, and that couldn't be checked")
		}
		d, err := s.currentDecision(ctx, c.Actor, runID, p, incident)
		if err != nil || d.Effect != domain.EffectAllow {
			return errors.New("The page sends us on to " + address + ", which the rules don't allow without asking. Ask for that address if you need it.")
		}
		return nil
	}
	page, err := s.Pages.Read(ctx, q)
	if err != nil {
		return answered(g.Secrets.Mask(web.Clean(err.Error())), true)
	}
	return answered(g.Secrets.Mask(web.Clean(page.String())), page.Status >= 400)
}

func (s *Service) searchWeb(ctx context.Context, c domain.ToolCall, search engines.Searcher, r domain.ResponderSettings, query string, secrets redact.Exact) result {
	if r.MaxCostUSD < 0 {
		return notRun("the run has reached its cost limit")
	}
	found, err := search.Search(ctx, query, r.Model, r.MaxCostUSD)
	if runID := deref(c.RunID); runID != "" {
		u := found.Used
		save, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveLimit)
		defer cancel()
		if err := s.Store.AddRunUsage(save, runID, store.TurnUsage{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, CostUSD: u.CostUSD}); err != nil {
			s.Log.Error("couldn't record the cost of a search", "call", c.ID, "error", err)
			return failed("The cost of the search couldn't be recorded.", true)
		}
	}
	if err != nil {
		text := "The search failed."
		if problem, ok := errors.AsType[*engines.EngineError](err); ok {
			text = problem.Message
		}
		return answered(secrets.Mask(web.Clean(text)), true)
	}
	if len(found.Results) == 0 {
		return answered("No results.", false)
	}
	var b strings.Builder
	for _, hit := range found.Results[:min(len(found.Results), 8)] {
		fmt.Fprintf(&b, "%s\n%s\n%s\n\n", hit.Title, hit.URL, hit.Says)
	}
	return answered(secrets.Mask(web.Clean(strings.TrimSpace(b.String()))), false)
}
