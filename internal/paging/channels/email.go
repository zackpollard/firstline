package channels

import (
	"context"
	"errors"
	"html"
	"net/textproto"

	"github.com/zackpollard/firstline/internal/core"
)

type Email struct {
	Mailer core.Mailer
	To     string
}

func (e Email) Send(ctx context.Context, m Message) (Result, error) {
	if e.Mailer == nil || !e.Mailer.Enabled() {
		return Result{}, errors.New("email needs an SMTP server")
	}
	body := "<h1>" + html.EscapeString(m.Title) + "</h1><pre>" + html.EscapeString(m.Body) + "</pre>"
	if m.URL != "" {
		body += "<p><a href=\"" + html.EscapeString(m.URL) + "\">Open incident room</a></p>"
	}
	if m.AckURL != "" {
		body += "<p><a href=\"" + html.EscapeString(m.AckURL) + "\">Acknowledge</a></p>"
	}
	if err := e.Mailer.Send(ctx, core.Mail{To: e.To, Subject: headline(m.Title), Text: m.linked(), HTML: body}); err != nil {
		if reply, ok := errors.AsType[*textproto.Error](err); ok && reply.Code >= 500 && reply.Code < 600 {
			return Result{}, errRefused
		}
		return Result{}, errors.New("the mail server could not send the message")
	}
	return Result{}, nil
}
