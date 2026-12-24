package discord

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/zackpollard/firstline/internal/paging/channels"
)

// needs are the permissions that the bot uses, and all that it asks for.
var needs = []struct {
	bit  uint64
	name string
}{
	{1 << 10, "View Channel"},
	{1 << 11, "Send Messages"},
	{1 << 38, "Send Messages in Threads"},
	{1 << 35, "Create Public Threads"},
	{1 << 15, "Attach Files"},
	{1 << 16, "Read Message History"},
	{1 << 6, "Add Reactions"},
}

const administrator = 1 << 3

// lacking names what somebody with these permissions still needs.
func lacking(has uint64) (names []string) {
	for _, n := range needs {
		if has&(n.bit|administrator) == 0 {
			names = append(names, n.name)
		}
	}
	return names
}

// invite is a link that adds the bot to a server.
func (a application) invite() string {
	var all uint64
	for _, n := range needs {
		all |= n.bit
	}
	return "https://discord.com/oauth2/authorize?client_id=" + a.ID + "&scope=bot&permissions=" + strconv.FormatUint(all, 10)
}

// Link has somebody send the code themselves, because no link to a bot can do that. Discord only lets
// people write to a bot that they share a server with, so without a server that comes first.
func (b bot) Link(ctx context.Context, code string) (channels.Invite, error) {
	b.urgency = channels.Answering
	app, err := b.application(ctx)
	if err != nil {
		return channels.Invite{}, err
	}
	if app.Flags&readsMessages == 0 { // it saves people a step that's easy to miss
		if err := b.ask(ctx, "", http.MethodPatch, "/applications/@me", object{"flags": app.Flags&canSwitchOn | mayRead}, &app); err != nil && !channels.Refused(err) {
			return channels.Invite{}, err
		}
		if app.Flags&readsMessages == 0 {
			return channels.Invite{}, mustRead
		}
	}
	var in []struct{ ID string }
	if err := b.ask(ctx, "", http.MethodGet, "/users/@me/guilds?limit=1", nil, &in); err != nil {
		return channels.Invite{}, err
	}
	if len(in) == 0 {
		return channels.Invite{URL: app.invite(), Text: code}, nil
	}
	return channels.Invite{URL: "https://discord.com/users/" + app.account(), Text: code}, nil
}

type channel struct {
	ID         string
	Name       string
	Type       int
	Position   int
	Overwrites []struct {
		ID          string
		Allow, Deny string
	} `json:"permission_overwrites"`
}

// Find lists the channels in which the bot may do all that it has to.
func (b bot) Find(ctx context.Context) (channels.Found, error) {
	b.urgency = channels.Answering
	app, err := b.application(ctx)
	if err != nil {
		return channels.Found{}, err
	}
	found := channels.Found{Add: app.invite()}
	var servers []struct{ ID, Name, Permissions string }
	if err := b.ask(ctx, "", http.MethodGet, "/users/@me/guilds", nil, &servers); err != nil {
		return found, err
	}
	for _, s := range servers {
		var list []channel
		if err := b.ask(ctx, "", http.MethodGet, "/guilds/"+s.ID+"/channels", nil, &list); err != nil {
			return found, err
		}
		var self struct{ Roles []string }
		if err := b.ask(ctx, "", http.MethodGet, "/guilds/"+s.ID+"/members/"+app.account(), nil, &self); err != nil {
			return found, err
		}
		slices.SortStableFunc(list, func(a, b channel) int { return cmp.Compare(a.Position, b.Position) })
		for _, c := range list {
			if c.posts() && len(lacking(c.allows(bits(s.Permissions), s.ID, self.Roles, app.account()))) == 0 {
				found.Rooms = append(found.Rooms, channels.Room{ID: c.ID, Name: "#" + c.Name + " in " + s.Name})
			}
		}
	}
	return found, nil
}

// posts is false for a category, a forum and the like, and for a thread.
func (c channel) posts() bool { return c.Type == textChannel || c.Type == announcement }

func bits(text string) uint64 { n, _ := strconv.ParseUint(text, 10, 64); return n }

// allows works out what somebody may do in a channel from what they may do in its server. What's set
// for everybody comes first, then their roles together, and what's set for them alone last.
func (c channel) allows(may uint64, everybody string, roles []string, account string) uint64 {
	if may&administrator != 0 {
		return may
	}
	apply := func(ids ...string) {
		var allow, deny uint64
		for _, o := range c.Overwrites {
			if slices.Contains(ids, o.ID) {
				allow, deny = allow|bits(o.Allow), deny|bits(o.Deny)
			}
		}
		may = may&^deny | allow
	}
	apply(everybody)
	apply(roles...)
	apply(account)
	return may
}

var commands = []object{
	command("status", "Health and maintenance"),
	command("incidents", "Open incidents"),
	command("oncall", "Who is on call"),
	command("responder", "Current work"),
	command("help", "What you can do here"),
}

// command is one that works in servers and in private with the bot.
func command(name, description string) object {
	return object{"name": name, "description": description, "contexts": []int{0, 1}}
}

// Configure gives the bot its commands, and says what it may not do in its channel before that
// matters.
func (b bot) Configure(ctx context.Context, _ string, _ bool) error {
	app, err := b.application(ctx)
	if err != nil {
		return err
	}
	if err := b.ask(ctx, "", http.MethodPut, "/applications/"+app.ID+"/commands", commands, nil); err != nil {
		return err
	}
	if _, private := b.Address(); private != "" {
		return nil
	}
	var c channel
	if err := b.ask(ctx, b.address, http.MethodGet, "/channels/"+b.address, nil, &c); err != nil {
		return explain(err, "")
	}
	if !c.posts() {
		return channels.ChatProblem("Choose a text channel. Firstline can’t work in a thread, a forum or a voice channel.")
	}
	var may struct{ Permissions string }
	if err := b.ask(ctx, b.address, http.MethodGet, "/channels/"+b.address+"/permissions/member/"+app.account(), nil, &may); err != nil {
		return explain(err, "")
	}
	if names := lacking(bits(may.Permissions)); len(names) > 0 {
		return channels.ChatProblem("The bot needs more permissions in this channel: " + strings.Join(names, ", ") + ".")
	}
	return nil
}
