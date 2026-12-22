// Package codehost is what starts and follows an approved repository change. Every kind of
// host has a package of its own below this one, and internal/providers lists them.
package codehost

import (
	"context"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
)

// Change is an approved change. Diff has to get to the workflow as it is.
type Change struct{ ID, Title, Reason, Base, Link, Branch, Diff, Undo string }

// Host is one repository on a code host. What it says about a problem is a sentence for
// people. It must not hold the token or anything from an answer.
type Host interface {
	// Prepare makes the body for Start, or an error that says why the change can't be sent.
	Prepare(Change) ([]byte, error)
	// Start is called once for a change. No run and no refusal mean that the answer was lost,
	// and Find then looks for the run.
	Start(ctx context.Context, body []byte) (run int64, refusal string)
	// Find returns every run of a change since then. A problem means that asking again won't help.
	Find(ctx context.Context, branch, change string, since time.Time) (runs []int64, problem string)
	// Follow returns the result once there is one. A problem means that there won't be any.
	Follow(ctx context.Context, runURL string) (resultJSON []byte, problem string)
	// RunURL and PullURL are below the address from Definition.Address.
	RunURL(int64) string
	PullURL(int64) string
	// RetryAt is when a rate limit ends, if one was hit.
	RetryAt() time.Time
	// Started says that the run started.
	Started() string
}

// Access is what a host may sign in with. A host without the "token" and "app" capabilities
// gets neither of the first two.
type Access struct {
	Token string
	// Renew gets another token when the host no longer takes this one. Only "app" has it.
	Renew func(ctx context.Context, denied string) (string, error)
	// Download is for an address that the host sent. It only goes to public ones, and it
	// must not get the token.
	Download integration.HTTP
}

// Refused is an answer that stays the same until somebody changes the access.
type Refused string

func (r Refused) Error() string { return string(r) }

// Limited is the rate limit of a host, with when it ends.
type Limited struct {
	By    string
	Until time.Time
}

func (l Limited) Error() string { return l.By + " rate limit reached. Try again later" }

// Definition is one kind of code host. Its capabilities are:
//
//	token  people enter a token for it
//	app    the GitHub App that Firstline is connected to gives it tokens
type Definition struct {
	integration.Info
	// Fallback is for a kind that people host themselves, and that takes any server with the
	// right path. One that knows its own address goes first.
	Fallback bool
	// Address turns the address that Git uses into the one for people, without a slash at the
	// end. Its error says what kind of address to use.
	Address func(string) (string, error)
	// Workflow says what's wrong with the name of a workflow.
	Workflow func(string) error
	// Open gets an address from Address and a name that Workflow took. It calls nobody.
	Open func(rt integration.Runtime, web, workflow string, access Access) (Host, error)
	// Example is for the contract tests.
	Example Example
}

type Example struct {
	Address, Workflow          string
	NotAddresses, NotWorkflows []string
}

// Providers holds every kind of code host. internal/providers fills it.
var Providers integration.Registry[Definition]

func Register(d Definition) {
	if d.Address == nil || d.Workflow == nil || d.Open == nil {
		panic("invalid code host: " + d.Kind + ": it needs Address, Workflow and Open")
	}
	if _, err := d.Address(d.Example.Address); err != nil || d.Workflow(d.Example.Workflow) != nil {
		panic("invalid code host: " + d.Kind + ": its example isn't valid")
	}
	Providers.Register(d.Info, d)
}

// Resolve finds the kind of host behind a repository address, and the address for people. Its
// error is a domain.UnknownKindError, which says what kind of address a fallback takes.
func Resolve(raw string) (Definition, string, error) {
	missing := &domain.UnknownKindError{Field: "url", What: "code host for this address"}
	for _, fallback := range []bool{false, true} {
		for _, e := range Providers.List() {
			if e.Provider.Fallback != fallback {
				continue
			}
			address, err := e.Provider.Address(raw)
			if err == nil {
				return e.Provider, address, nil
			}
			if fallback {
				missing.What = "code host for this address: " + err.Error()
			}
		}
	}
	return Definition{}, "", missing
}

// CannotFollow is the problem to report when the access is gone for good.
func CannotFollow(why string) string {
	return "Firstline can't follow the workflow any more: " + why + ". Check the workflow before trying again."
}
