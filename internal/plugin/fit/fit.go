// Package fit makes providers out of a plugin's file and its code. It puts together what others do: file reads
// what a plugin provides, run runs its code in a locked process, and each family's package knows what a
// provider of it has to do.
//
// Whoever installs or starts plugins needs these, in this order:
//
//	p := fit.New(host, f, fit.Options{Ran: …})  // nothing starts yet
//	err := p.Check(ctx)                         // before somebody installs it: would it work here?
//	err = p.Provide()                           // from now on Firstline finds its providers, instead of the old ones
//	old.Close()                                 // after that, the version before it
//
//	err := fit.Withdraw(id)                     // to switch it off or remove it
//	p.Close()                                   // after that
//
// Its secret stores are used like any other then, through their secretstores.Definition. An author's tests get
// the same ones from SecretStores, without Provide.
//
// An error from a provider is in words for people, and holds what it was: an *api.Problem that the code
// reported, an *api.Crash for a mistake in it, or run.ErrGone, run.ErrClosed or run.ErrUnlocked. The secrets
// that somebody entered are taken out of all those texts.
//
// To add a family, give it a file like store.go: a function that makes the family's own Definition out of a
// file.Provider, with methods that call session.do and read the answer with one of the readers in plugin/api.
// Then add it to Provide, Withdraw and Check here, and to the families in plugin/file. session.do has what's
// the same for all of them: what a call may ask for, the settings as the code sees them, what the code keeps, the
// second try after a sign-in that has run out, and the words.
package fit

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/plugin/run"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
)

// Plugin is one version of a plugin with code.
type Plugin struct {
	file    *file.File
	code    *run.Plugin
	options Options
	states  states
}

// Options can all be left out.
type Options struct {
	// Ran hears of each run of the code, for the plugin's page. Calls come from several goroutines, and the
	// provider waits for it.
	Ran func(Ran)
	// Lineage tells an installed plugin from another one with its ID. See integration.PluginRef.
	Lineage string
	// Revision tells this installation from any other. See domain.PluginRevision.
	Revision string

	// The rest is for an author's tests. Hosts says how requests get to a host that the plugin's file names.
	// Without it they only go to public addresses, whatever the runtime does.
	Hosts func(integration.Runtime) http.RoundTripper
	// AuthorText lets test and try mask logins from the service before a text is shortened. With it, what the code
	// says instead of giving a secret isn't kept from its author.
	AuthorText func(text string, secrets ...string) string
	// Now is a time that stands still for the code.
	Now time.Time
	// State is what the first call finds, as if an earlier one had kept it.
	State json.RawMessage
}

// Ran is what one run of a function did. A call can have two, see session.do. The texts are the plugin's own, so
// they're text from outside.
type Ran struct {
	Kind     string // with the plugin's name, such as acme.lockers
	Function string
	// Crash is the mistake in the code, or how its process ended, and "" if neither happened. A problem that
	// the code reported is no crash.
	Crash string
	// Said is what it wrote with console.log.
	Said string
	// Told says that a secret was in one of its texts. It's taken out by the time somebody reads them, but only
	// in the usual ways to write one.
	Told bool
	// Report is what Firstline saw of its requests.
	Report run.Report
}

// New adds a plugin's code to a host. The file comes from file.Read, and has code.
func New(host *run.Host, f *file.File, o Options) *Plugin {
	return &Plugin{file: f, code: host.Script([]byte(f.Code)), options: o, states: states{first: o.State}}
}

// Described is a plugin that's only there to look at the settings of its providers. Nothing can be asked of them.
func Described(f *file.File, lineage string) *Plugin {
	return New(run.NewHost(), f, Options{Lineage: lineage})
}

// Provide puts the plugin's providers where Firstline looks for them, in place of the ones that an earlier
// version had. After an error it's still those.
func (p *Plugin) Provide() error { return secretstores.Replace(p.file.ID, p.SecretStores()) }

// Withdraw takes out all that a plugin provides. Settings that name one of them stay as they are.
func Withdraw(plugin string) error { return secretstores.Replace(plugin, nil) }

// Close lets the calls that run end, and frees the rest. A request that wants one more secret from this version
// fails then, and says why.
func (p *Plugin) Close() { p.code.Close() }

// Forget drops what the code kept between calls, so that the next one finds what the first one did. An author's
// tests begin with it.
func (p *Plugin) Forget() { p.states.forget(p.options.State) }

// Check finds out whether the plugin would work here, and asks no service: whether its names are free, and
// whether its code compiles, has the functions of its families and can say that nobody answers. For a mistake
// in the code the error holds an *api.Crash with all of its text. If it's run.ErrUnlocked, this computer can't
// lock the code's process, and the plugin isn't at fault.
func (p *Plugin) Check(ctx context.Context) error {
	if err := secretstores.Check(p.file.ID, p.SecretStores()); err != nil {
		return err
	}
	if _, err := p.code.Compile(ctx); err != nil {
		return p.unfit(err)
	}
	quiet := &Plugin{file: p.file, code: p.code, options: Options{Hosts: integration.Runtime.Transport, AuthorText: p.options.AuthorText}}
	rt := integration.NewRuntime(&http.Client{Transport: silent{}}, clock.System, nil)
	for _, d := range quiet.SecretStores() {
		st, err := d.Open(rt, d.Example)
		if err != nil {
			return err
		}
		err = st.Check(ctx)
		_ = st.(*store).Close()
		if _, reported := errors.AsType[*api.Problem](err); err != nil && !reported {
			return p.unfit(err)
		}
	}
	return nil
}

// unfit is for somebody who installs the plugin. It has no page yet, so a mistake is in the error.
func (p *Plugin) unfit(err error) error {
	if crash, ok := errors.AsType[*api.Crash](err); ok {
		return said{p.file.Name + " has a mistake in it: " + oneLine(crash.Text), crash}
	}
	return p.words(err)
}

// silent is a network in which nobody answers.
type silent struct{}

func (silent) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		r.Body.Close()
	}
	return nil, errors.New("nobody is asked while a plugin is checked")
}
