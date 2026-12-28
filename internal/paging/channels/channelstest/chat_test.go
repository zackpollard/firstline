package channelstest_test

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/paging/channels/channelstest"
	"github.com/zackpollard/firstline/internal/providers/examples/intercom"
	"github.com/zackpollard/firstline/internal/providers/examples/intercom/house"
)

// broken is the intercom with something wrong.
type broken struct {
	channels.Chat
	channels.Channel
	channels.Linker
	channels.Finder
	write    func(context.Context, channels.ChatPost) (string, error)
	page     func(*channels.Message)
	comes    func(*channels.Incoming)
	features func(*channels.Features)
	tell     func(context.Context, channels.Incoming, channels.Answer) error
	read     func(context.Context, channels.Connection) ([]channels.Incoming, error)
	received func(context.Context, channels.Connection, channels.Incoming) error
	close    func(channels.Connection)
	missed   func(context.Context, channels.Connection, channels.Place, time.Time) ([]channels.Incoming, error)
	connect  func(context.Context) (channels.Connection, error)
	address  func(room, account string) (string, string)
}

func (b *broken) Address() (string, string) {
	room, account := b.Chat.Address()
	if b.address != nil {
		return b.address(room, account)
	}
	return room, account
}

func (b *broken) Write(ctx context.Context, p channels.ChatPost) (string, error) {
	if b.write != nil {
		return b.write(ctx, p)
	}
	return b.Chat.Write(ctx, p)
}
func (b *broken) Features() channels.Features {
	f := b.Chat.Features()
	if b.features != nil {
		b.features(&f)
	}
	return f
}
func (b *broken) Tell(ctx context.Context, u channels.Incoming, a channels.Answer) error {
	if b.tell != nil {
		return b.tell(ctx, u, a)
	}
	return b.Chat.Tell(ctx, u, a)
}
func (b *broken) Connect(ctx context.Context) (channels.Connection, error) {
	open := b.Chat.Connect
	if b.connect != nil {
		open = b.connect
	}
	conn, err := open(ctx)
	if err != nil {
		return nil, err
	}
	return brokenLine{conn, b}, nil
}

type brokenLine struct {
	channels.Connection
	b *broken
}

func (l brokenLine) Read(ctx context.Context, after int64) ([]channels.Incoming, error) {
	if l.b.read != nil {
		return l.b.read(ctx, l.Connection)
	}
	list, err := l.Connection.Read(ctx, after)
	for n := range list {
		if l.b.comes != nil {
			l.b.comes(&list[n])
		}
	}
	return list, err
}
func (l brokenLine) Missed(ctx context.Context, where channels.Place, since time.Time) ([]channels.Incoming, error) {
	if l.b.missed != nil {
		return l.b.missed(ctx, l.Connection, where, since)
	}
	list, err := l.Connection.Missed(ctx, where, since)
	for n := range list {
		if l.b.comes != nil {
			l.b.comes(&list[n])
		}
	}
	return list, err
}
func (l brokenLine) Received(ctx context.Context, u channels.Incoming) error {
	if l.b.received != nil {
		return l.b.received(ctx, l.Connection, u)
	}
	return l.Connection.Received(ctx, u)
}
func (l brokenLine) Close() {
	if l.b.close != nil {
		l.b.close(l.Connection)
		return
	}
	l.Connection.Close()
}

// A contract that lets a broken chat through is worth nothing, so break one in every way.
func TestChatProblems(t *testing.T) {
	n := 0
	for want, change := range map[string]func(*broken){
		"a press has to say who pressed": func(b *broken) { b.comes = func(u *channels.Incoming) { u.Account = "" } },
		"which button of which message":  func(b *broken) { b.comes = func(u *channels.Incoming) { u.Thread = "" } },
		"nobody sees the answer": func(b *broken) {
			b.tell = func(context.Context, channels.Incoming, channels.Answer) error { return nil }
		},
		"everybody sees the answer": func(b *broken) {
			b.tell = func(ctx context.Context, u channels.Incoming, a channels.Answer) error {
				_, err := b.Chat.Write(ctx, channels.ChatPost{Kind: "notice", Text: a.Text})
				return errors.Join(err, b.Chat.Tell(ctx, u, a))
			}
		},
		"whether they only passed it on": func(b *broken) { b.comes = func(u *channels.Incoming) { u.Forwarded = false } },
		"has to have the same Event":     func(b *broken) { b.comes = func(u *channels.Incoming) { n++; u.Event += strings.Repeat("x", n) } },
		"has the same Event, so it wouldn't count": func(b *broken) {
			b.comes = func(u *channels.Incoming) { u.Event = "same" }
		},
		"everything needs an Event": func(b *broken) { b.comes = func(u *channels.Incoming) { u.Event = "" } },
		"a form has to come in":     func(b *broken) { b.comes = func(u *channels.Incoming) { u.Form = "" } },
		"by when it has to be confirmed": func(b *broken) {
			b.comes = func(u *channels.Incoming) { u.AnswerBy = time.Time{} }
		},
		"is too late for the app": func(b *broken) {
			b.comes = func(u *channels.Incoming) { u.AnswerBy = u.AnswerBy.Add(2 * time.Second) }
		},
		"without news, Read has to return nothing": func(b *broken) {
			b.read = func(ctx context.Context, c channels.Connection) ([]channels.Incoming, error) {
				for {
					if list, err := c.Read(ctx, 0); len(list) > 0 || err != nil {
						return list, err
					}
					select {
					case <-ctx.Done():
						return nil, ctx.Err()
					case <-time.After(10 * time.Minute):
						return nil, nil
					}
				}
			}
		},
		"Read has to stop with its context": func(b *broken) {
			b.read = func(ctx context.Context, c channels.Connection) ([]channels.Incoming, error) {
				return c.Read(context.WithoutCancel(ctx), 0)
			}
		},
		"still open after it was closed": func(b *broken) { b.close = func(channels.Connection) {} },
		"2 connections are open": func(b *broken) {
			b.connect = func(ctx context.Context) (channels.Connection, error) {
				if other, err := b.Chat.Connect(ctx); err == nil {
					time.AfterFunc(30*time.Second, other.Close)
				}
				return b.Chat.Connect(ctx)
			}
		},
		"while nobody listened is lost": func(b *broken) {
			b.missed = func(context.Context, channels.Connection, channels.Place, time.Time) ([]channels.Incoming, error) {
				return nil, nil
			}
		},
		"what couldn't be looked up is lost": func(b *broken) {
			b.missed = func(ctx context.Context, c channels.Connection, where channels.Place, since time.Time) ([]channels.Incoming, error) {
				list, _ := c.Missed(ctx, where, since)
				return list, nil
			}
		},
		"would be looked for again and again": func(b *broken) {
			b.missed = func(ctx context.Context, c channels.Connection, where channels.Place, since time.Time) ([]channels.Incoming, error) {
				list, err := c.Missed(ctx, where, since)
				if errors.Is(err, channels.ErrNoThread) {
					err = errors.New("something is wrong")
				}
				return list, err
			}
		},
		"has to say that the connection is closed": func(b *broken) {
			b.read = func(ctx context.Context, c channels.Connection) ([]channels.Incoming, error) {
				list, err := c.Read(ctx, 0)
				if errors.Is(err, channels.ErrClosed) {
					err = errors.New("the line is dead")
				}
				return list, err
			}
		},
		"has to be the same as when it came in": func(b *broken) {
			b.comes = func(u *channels.Incoming) { u.Event = time.Now().String() }
		},
		"shows the link that acknowledges it for everybody": func(b *broken) {
			b.page = func(m *channels.Message) { m.Body += "\n" + m.AckURL }
		},
		"the button of a page has to bring its value": func(b *broken) {
			b.page = func(m *channels.Message) { m.Button = "secret" }
		},
		"an edit has to change the message": writes(func(p *channels.ChatPost) { p.Message = "" }),
		"has to be a 400":                   fails(channels.ErrNoThread),
		"has to be ErrNoThread":             fails(channels.StatusError(400)),
		"a post for a thread isn't in it": writes(func(p *channels.ChatPost) {
			if p.Kind != "topic" {
				p.Thread = ""
			}
		}),
		"after a 401, a post counts as refused: false": fails(channels.StatusError(503)),
		"it connects although the app said 401": func(b *broken) {
			b.connect = func(ctx context.Context) (channels.Connection, error) {
				conn, err := b.Chat.Connect(ctx)
				if err != nil {
					return silent{}, nil //nolint:nilerr // that's what is broken here
				}
				return conn, nil
			}
		},
		"a credential in an error": func(b *broken) {
			b.write = func(ctx context.Context, p channels.ChatPost) (string, error) {
				id, err := b.Chat.Write(ctx, p)
				if err != nil {
					err = errors.Join(err, errors.New("Bearer "+house.Key))
				}
				return id, err
			}
		},
		"it loses when to try again": func(b *broken) {
			b.write = func(ctx context.Context, p channels.ChatPost) (string, error) {
				id, err := b.Chat.Write(ctx, p)
				if errors.Is(err, channels.StatusError(429)) {
					err = channels.StatusError(429)
				}
				return id, err
			}
		},
		"a card makes a sound": writes(func(p *channels.ChatPost) {
			p.Kind, p.For = "page", cmp.Or(p.For, "@sam")
		}),
		"unless it says that everything does: true":  func(b *broken) { b.features = func(f *channels.Features) { f.Rings = false } },
		"unless it says that everything does: false": func(b *broken) { b.features = func(f *channels.Features) { f.Rings = true } },
		"a loud approval has to be heard":            writes(func(p *channels.ChatPost) { p.Loud = false }),
		"a change to a loud question calls somebody again": writes(func(p *channels.ChatPost) {
			if p.Loud && p.Message != "" {
				p.Text += " " + p.For
			}
		}),
		"has to be heard by the person it's for": writes(func(p *channels.ChatPost) { p.For = "" }),
		"code from outside isn't shown as it is": writes(func(p *channels.ChatPost) { p.Code = strings.ReplaceAll(p.Code, "`", "") }),
		"although it isn't all there": writes(func(p *channels.ChatPost) {
			p.Code = p.Code[:min(len(p.Code), 3000)]
			p.Body = nil
		}),
		"doesn't lead to the console": writes(func(p *channels.ChatPost) {
			if p.Kind == "approval" {
				p.Buttons = p.Buttons[:min(2, len(p.Buttons))]
			}
		}),
		"it can't write a detail": func(b *broken) {
			b.write = func(ctx context.Context, p channels.ChatPost) (string, error) {
				if len(p.Text) > 4000 {
					return "", channels.StatusError(400)
				}
				return b.Chat.Write(ctx, p)
			}
		},
		"the address in private is": func(b *broken) {
			b.address = func(room, _ string) (string, string) { return room, "" }
		},
		"the address in a group is": func(b *broken) {
			b.address = func(room, _ string) (string, string) { return room, room }
		},
		"has to be the account it's with": func(b *broken) {
			b.comes = func(u *channels.Incoming) {
				if u.Account == u.Recipient {
					u.Recipient = "direct-7"
				}
			}
		},
		"whether it can find a chat":    func(b *broken) { b.Finder = nil },
		"nobody can link their account": func(b *broken) { b.Linker = nil },
		"isn't among those that the bot": func(b *broken) {
			b.Finder = finder(func(context.Context) (channels.Found, error) { return channels.Found{}, nil })
		},
		"for one person alone isn't in their chat": writes(func(p *channels.ChatPost) { p.PrivateTo = "" }),
	} {
		t.Run(want, func(t *testing.T) {
			d := intercom.Definition()
			build := d.Build
			d.Build = func(s channels.Setup, cfg map[string]string) channels.Channel {
				ch := build(s, cfg)
				b := &broken{Chat: ch.(channels.Chat), Channel: ch, Linker: ch.(channels.Linker), Finder: ch.(channels.Finder)}
				change(b)
				b.Channel = sends{b}
				switch {
				case b.Linker == nil:
					return struct {
						channels.Chat
						channels.Channel
						channels.Finder
					}{b, b.Channel, b.Finder}
				case b.Finder == nil:
					return struct {
						channels.Chat
						channels.Channel
						channels.Linker
					}{b, b.Channel, b.Linker}
				}
				return b
			}
			got := channelstest.ChatProblems(t, d, d.Example, func() channelstest.App { return house.New() })
			if !strings.Contains(strings.Join(got, "\n"), want) {
				t.Errorf("it doesn't notice. It says %q", got)
			}
		})
	}
}

type sends struct{ b *broken }

func (s sends) Send(ctx context.Context, m channels.Message) (channels.Result, error) {
	if s.b.page != nil {
		s.b.page(&m)
	}
	id, err := s.b.Write(ctx, m.Post())
	return channels.Result{Ref: id}, err
}

type finder func(context.Context) (channels.Found, error)

func (f finder) Find(ctx context.Context) (channels.Found, error) { return f(ctx) }

// silent is a connection that nothing comes through.
type silent struct{}

func (silent) Read(ctx context.Context, _ int64) ([]channels.Incoming, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
func (silent) Missed(context.Context, channels.Place, time.Time) ([]channels.Incoming, error) {
	return nil, nil
}
func (silent) Received(context.Context, channels.Incoming) error { return nil }
func (silent) Close()                                            {}

func writes(change func(*channels.ChatPost)) func(*broken) {
	return func(b *broken) {
		b.write = func(ctx context.Context, p channels.ChatPost) (string, error) {
			change(&p)
			return b.Chat.Write(ctx, p)
		}
	}
}

func fails(as error) func(*broken) {
	return func(b *broken) {
		b.write = func(ctx context.Context, p channels.ChatPost) (string, error) {
			id, err := b.Chat.Write(ctx, p)
			if err != nil {
				err = as
			}
			return id, err
		}
	}
}
