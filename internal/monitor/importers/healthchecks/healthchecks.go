// Package healthchecks reads the checks of a Healthchecks project with its management API.
package healthchecks

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/monitor/importers"
)

// longest is how many seconds Firstline waits for a report at most.
const longest = 31 * 24 * 60 * 60

var errNoList = errors.New("not a list of checks")

// check is what every version of the API answers with. Older ones leave some of it out.
type check struct {
	Name, Slug, Tags, Status string
	Grace, Timeout           int64
	Schedule, TZ, Methods    string
	PingURL                  string `json:"ping_url"`
	UniqueKey                string `json:"unique_key"`
	Subject                  string
	SubjectFail              string `json:"subject_fail"`
	FilterSubject            bool   `json:"filter_subject"`
	FilterBody               bool   `json:"filter_body"`
	FilterHTTPBody           bool   `json:"filter_http_body"`
}

func read(ctx context.Context, r importers.Request) ([]importers.Proposal, error) {
	// Every version has the first version of the API.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(r.Settings["address"], "/")+"/api/v1/checks/", nil)
	if err != nil {
		return nil, integration.Invalid("address", "isn't valid")
	}
	req.Header.Set("X-Api-Key", r.Settings["key"])
	res, err := r.HTTP().Do(req)
	if err != nil {
		return nil, integration.Invalid("address", "didn't answer")
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		return nil, integration.Invalid("key", "Healthchecks doesn't accept it")
	case res.StatusCode/100 == 3:
		return nil, integration.Invalid("address", "leads to another address. Enter that one, with https if it has it")
	case res.StatusCode != http.StatusOK:
		return nil, integration.Invalid("address", "answered with status %d. Is this where Healthchecks is?", res.StatusCode)
	}
	answer := &io.LimitedReader{R: res.Body, N: importers.MostText + 1}
	checks, err := readChecks(answer)
	switch {
	case answer.N == 0 || len(checks) > importers.MostEntries:
		return nil, integration.Invalid("address", "has more than %d checks, or far too much text about them", importers.MostEntries)
	case ctx.Err() != nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
		return nil, integration.Invalid("address", "didn't finish its answer")
	case err != nil:
		return nil, integration.Invalid("address", "gave an answer that isn't a list of checks. Is this where Healthchecks is?")
	}
	list := make([]importers.Proposal, len(checks))
	for i, c := range checks {
		if c.UniqueKey != "" {
			return nil, integration.Invalid("key", "can only read, and Healthchecks hides the addresses that jobs report to from it. Enter one that can read and write")
		}
		list[i] = c.proposal()
	}
	return list, nil
}

// readChecks takes them one by one, and stops after one too many.
func readChecks(answer io.Reader) (list []check, err error) {
	dec := json.NewDecoder(answer)
	if begin, err := dec.Token(); err != nil || begin != json.Delim('{') {
		return nil, errNoList
	}
	for dec.More() {
		name, err := dec.Token()
		if err != nil {
			return nil, err
		}
		if name != "checks" {
			var other json.RawMessage
			if err := dec.Decode(&other); err != nil {
				return nil, err
			}
			continue
		}
		if begin, err := dec.Token(); err != nil || begin != json.Delim('[') {
			return nil, cmp.Or(err, errNoList)
		}
		for dec.More() && len(list) <= importers.MostEntries {
			var c check
			if err := dec.Decode(&c); err != nil {
				return nil, err
			}
			list = append(list, c)
		}
		_, err = dec.Token()
		return list, err
	}
	_, err = dec.Token()
	return nil, cmp.Or(err, errNoList)
}

func (c check) proposal() importers.Proposal {
	uuid := path.Base(c.PingURL)
	p := importers.Proposal{
		Key: uuid, Address: uuid, Labels: importers.Labels(strings.Fields(c.Tags)),
		Monitor: importers.Monitor{
			Kind: importers.Heartbeat, Name: cmp.Or(c.Name, c.Slug, "Job without a name"), Slug: c.Slug,
			IntervalSeconds: c.Timeout, FailuresToFire: 1, Enabled: c.Status != "paused",
			Config: importers.Config{Schedule: c.Schedule, Timezone: c.TZ, HeartbeatGrace: c.Grace},
		},
	}
	switch {
	case c.Schedule == "" && c.Timeout > longest:
		p.Refused = "It waits longer than 31 days for a report, and Firstline doesn't. Give it a cron schedule in Healthchecks first."
	case c.Schedule != "" && !isCron(c.Schedule):
		p.Refused = "Its schedule isn't a cron schedule, but one for systemd (OnCalendar). Give it a cron schedule in Healthchecks first."
	}
	change := func(when bool, what string) {
		if when {
			p.Changed = append(p.Changed, what)
		}
	}
	change(!p.Monitor.Enabled, "It's paused there, so it comes in switched off.")
	change(c.Methods == http.MethodPost, "There, only a POST request counts as a report. Here, any request does.")
	change(c.FilterHTTPBody, "There, words in what the job sends say how it went. Here, only the address and the exit code do.")
	change(c.FilterSubject || c.FilterBody || c.Subject+c.SubjectFail != "", "It reads reports from emails, and Firstline takes none. The job has to call its address instead.")
	return p
}

// isCron tells the two kinds of schedule apart like Healthchecks does.
func isCron(schedule string) bool {
	return len(strings.Fields(schedule)) == 5 && !strings.Contains(strings.TrimSpace(schedule), "\n")
}

func Definition() importers.Definition {
	return importers.Definition{
		Info: integration.Info{
			Kind: "healthchecks", Name: "Healthchecks", Description: "Every check of a project comes in. Its jobs keep the end of their address, so only the host changes.", Docs: "docs/monitoring.md#moving-from-another-tool",
			Fields: []integration.Field{
				{Name: "address", Label: "Address", Help: "Where you open Healthchecks.", Type: "url", Default: "https://healthchecks.io", Pattern: `^[^?#]*$`},
				{Name: "key", Label: "API key", Help: "One that can read and write. A read-only key doesn't show the addresses that jobs report to. Firstline uses it once and doesn't keep it.", Type: "secret", Secret: true, Required: true},
			},
			Display: integration.Display{Guide: &integration.Guide{
				Steps: []integration.Step{
					{Say: "In Healthchecks, open the project and then its **Settings**."},
					{Say: "Under **API access**, create an API key if there's none. Don't take the read-only one."},
					{Say: "Enter the address and the key here. A key belongs to one project, so repeat this for each."},
				},
				Test: integration.Step{Say: "You see what would come in before anything is added."},
				Notes: []integration.Step{
					{Say: "If your jobs report with a ping key and a slug, set the same ping key in Firstline. It takes one, so jobs of a second project with slugs need Firstline's key."},
				},
			}},
		},
		Read:    read,
		Example: map[string]string{"address": "https://healthchecks.example.invalid", "key": "private-value"},
	}
}
