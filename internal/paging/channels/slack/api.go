package slack

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/paging/channels"
)

const (
	api = "https://slack.com/api/"

	posting = "chat.postMessage"
	editing = "chat.update"
	opening = "apps.connections.open"
)

type object = map[string]any

// Reasons that Write knows a way around.
var (
	errForm   = errors.New("the message was refused for how it's built")
	errTooOld = errors.New("the message can't be changed any more")
)

// call sends one request. Slack counts each method by itself, and messages by their channel.
func (b bot) call(ctx context.Context, method string, in, out any) error {
	about := method
	if method == posting {
		about = b.address
	}
	return b.pacer.Do(b.token, about, b.Now, b.urgency, func() error { return b.request(ctx, method, in, out) })
}

// request sends JSON, or a form for the methods that ignore JSON, which are those that only read.
func (b bot) request(ctx context.Context, method string, in, out any) error {
	var body, content string
	if form, ok := in.(url.Values); ok {
		body, content = form.Encode(), channels.Form
	} else {
		raw, err := json.Marshal(in)
		if err != nil {
			return errors.New("could not encode the message")
		}
		body, content = string(raw), "application/json; charset=utf-8"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, api+method, strings.NewReader(body))
	if err != nil {
		return channels.ErrInvalidReply
	}
	token := b.token
	if method == opening {
		token = b.appToken
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", content)
	res, err := b.HTTP().Do(req)
	if err != nil {
		return channels.Unreachable(err)
	}
	defer res.Body.Close()
	if at, err := http.ParseTime(res.Header.Get("Date")); err == nil {
		ahead := at.Add(time.Second).Sub(b.Now()) // the header leaves out the part of a second
		b.ahead.Store(&ahead)
	}
	if res.StatusCode != http.StatusOK {
		return channels.ResponseError(res)
	}
	var answer struct {
		OK    bool
		Error string
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil || json.Unmarshal(raw, &answer) != nil || !answer.OK && answer.Error == "" {
		return channels.ErrInvalidReply
	}
	if !answer.OK {
		if answer.Error == "ratelimited" || answer.Error == "rate_limited" {
			res.StatusCode = http.StatusTooManyRequests
			if res.Header.Get("Retry-After") == "" {
				return channels.RateLimit(30 * time.Second)
			}
			return channels.ResponseError(res)
		}
		return b.refusal(method, answer.Error)
	}
	if out != nil && json.Unmarshal(raw, out) != nil {
		return channels.ErrInvalidReply
	}
	return nil
}

// refusal says why Slack didn't do something, in our words and never in its own. It's nil when there
// was nothing left to do.
func (b bot) refusal(method, reason string) error {
	because := func(status int, why channels.ChatProblem) error {
		return channels.Because(channels.StatusError(status), why)
	}
	_, private := b.Address()
	switch reason {
	case "already_reacted":
		return nil
	case "invalid_auth", "not_authed", "missing_args", "token_revoked", "token_expired", "account_inactive", "not_allowed_token_type":
		if method == opening {
			return because(http.StatusUnauthorized, "Slack refused the app-level token. Make a new one under Basic Information in the app’s settings, with connections:write, and enter it here.")
		}
		return because(http.StatusUnauthorized, "Slack refused the bot token. Copy it again from OAuth & Permissions in the app’s settings, and enter it here.")
	case "missing_scope", "no_permission":
		if method == opening {
			return because(http.StatusForbidden, "The app-level token can’t open a connection. Make a new one with connections:write, and enter it here.")
		}
		return because(http.StatusForbidden, "The Slack app is missing a permission. Copy the manifest from Add a channel into the app’s settings, then install the app again.")
	case "not_in_channel", "channel_not_found":
		if private != "" {
			return because(http.StatusForbidden, "The bot can’t write to this Slack account. Link it again.")
		}
		return because(http.StatusForbidden, "The bot isn’t in this Slack channel. Send /invite @Firstline there.")
	case "user_not_found", "user_disabled", "user_not_visible", "invalid_users", "cannot_dm_bot":
		return because(http.StatusForbidden, "Slack doesn’t know this account any more. Link it again.")
	case "messages_tab_disabled":
		return because(http.StatusForbidden, "The Slack app doesn’t take messages. Turn on the Messages tab under App Home in its settings.")
	case "is_archived", "is_inactive":
		return because(http.StatusForbidden, "This Slack channel is archived. Choose another one.")
	case "restricted_action", "restricted_action_read_only_channel", "restricted_action_thread_only_channel":
		return because(http.StatusForbidden, "The bot may not post in this Slack channel. Allow it in the channel’s settings.")
	case "access_denied", "accesslimited", "app_access_restricted", "ekm_access_denied", "enterprise_is_restricted", "team_access_not_granted", "message_limit_exceeded":
		return channels.StatusError(http.StatusForbidden)
	case "thread_not_found", "cannot_reply_to_message", "restricted_action_thread_locked", "restricted_action_non_threadable_channel":
		return channels.ErrNoThread
	case "edit_window_closed":
		return errTooOld
	case "invalid_blocks", "invalid_blocks_format", "msg_blocks_too_long", "msg_too_long", "block_mismatch":
		return errors.Join(channels.StatusError(http.StatusBadRequest), errForm)
	case "internal_error", "fatal_error", "service_unavailable", "request_timeout", "team_added_to_org", "org_login_required", "external_channel_migrating":
		return channels.StatusError(http.StatusServiceUnavailable)
	}
	return channels.StatusError(http.StatusBadRequest) // such as message_not_found
}
