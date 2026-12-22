// Package email sends pages through the server's SMTP settings.
package email

import (
	"context"
	"errors"
	"html"
	"net/mail"
	"net/textproto"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

type Channel struct {
	Mailer channels.Mailer
	To     string
}

func (e Channel) Send(ctx context.Context, m channels.Message) (channels.Result, error) {
	if e.Mailer == nil || !e.Mailer.Enabled() {
		return channels.Result{}, errors.New("email needs an SMTP server")
	}
	body := "<h1>" + html.EscapeString(m.Title) + "</h1><pre>" + html.EscapeString(m.Body) + "</pre>"
	if m.URL != "" {
		body += "<p><a href=\"" + html.EscapeString(m.URL) + "\">Open incident room</a></p>"
	}
	if m.AckURL != "" {
		body += "<p><a href=\"" + html.EscapeString(m.AckURL) + "\">Acknowledge</a></p>"
	}
	if err := e.Mailer.Send(ctx, channels.Mail{To: e.To, Subject: channels.Headline(m.Title), Text: m.Linked(), HTML: body}); err != nil {
		if reply, ok := errors.AsType[*textproto.Error](err); ok && reply.Code >= 500 && reply.Code < 600 {
			return channels.Result{}, channels.ErrRefused
		}
		return channels.Result{}, errors.New("the mail server could not send the message")
	}
	return channels.Result{}, nil
}

func Definition() channels.Definition {
	return channels.Definition{
		Info: integration.Info{
			Kind: "email", Name: "Email", Description: "Send a text and HTML email.", Docs: "docs/integrations.md#channels",
			Fields:       []integration.Field{integration.Required("to", "Email address", "email")},
			Capabilities: []integration.Capability{{Name: "smtp", Condition: "Email needs an SMTP server."}},
			Display:      integration.Display{Icon: "mail"},
		},
		Example: `{"to":"owner@example.invalid"}`,
		Build: func(s channels.Setup, cfg map[string]string) channels.Channel {
			return Channel{Mailer: s.Mailer, To: cfg["to"]}
		},
		Watch: channels.Watchdog{
			Env: []channels.WatchEnv{{Name: "EMAIL", Into: func(c *channels.WatchConfig) *string { return &c.To }}},
			Check: func(ch channels.WatchConfig) string {
				if _, err := mail.ParseAddress(ch.To); err != nil || !ch.SMTPReady {
					return "an address in to, and smtp with host, port, from, and tls of starttls, tls or none"
				}
				return ""
			},
			Send: watchSend,
		},
	}
}

func watchSend(ctx context.Context, ch channels.WatchMessage) (string, error) {
	return "", ch.Mailer.Send(ctx, channels.Mail{To: ch.To, Subject: ch.Text, Text: ch.Text})
}
