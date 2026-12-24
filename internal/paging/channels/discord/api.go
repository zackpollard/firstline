package discord

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/paging/channels"
)

const (
	api = "https://discord.com/api/v10"
	// Without a name in this form, Cloudflare may turn a request away. The number is this client's.
	agent = "DiscordBot (https://github.com/zackpollard/firstline, 1)"
)

type object = map[string]any

// These are Discord's own numbers for why it says no.
const (
	unknownChannel   = 10003
	unknownMessage   = 10008
	tooManyEdits     = 30046 // of messages that are older than an hour
	missingAccess    = 50001
	noPrivateChat    = 50007
	missingRight     = 50013
	archivedThread   = 50083
	noSharedServer   = 50278
	alreadyHasThread = 160004
	lockedThread     = 160005
)

const (
	notAllowed channels.ChatProblem = "The bot doesn’t have the permissions it needs in this channel. Add it to the server again with the link from the channel’s form, or change what it may do in the channel’s settings in Discord."
	noChannel  channels.ChatProblem = "The channel was deleted. Choose another one."
	noPrivate  channels.ChatProblem = "The bot can’t write to you. Share a server with it, and allow direct messages from that server in its privacy settings."
	locked     channels.ChatProblem = "An incident’s thread is locked, so Firstline can’t write there. Unlock it in Discord."
)

// refusal is an answer that isn't a success, with Discord's number for it.
type refusal struct {
	error
	code int
}

func (r refusal) Unwrap() error { return r.error }

func code(err error) int {
	r, _ := errors.AsType[refusal](err)
	return r.code
}

// advised is a refusal that somebody can do something about.
type advised struct {
	refused error
	advice  channels.ChatProblem
}

func (a advised) Error() string   { return a.advice.Error() }
func (a advised) Unwrap() []error { return []error{a.advice, a.refused} }

func refused(res *http.Response) error {
	var why struct{ Code int }
	_ = json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&why) // the status says enough without it
	err := channels.ResponseError(res)
	if why.Code == tooManyEdits { // the documentation doesn't say which status it has, or how long it takes
		err = channels.RateLimit(max(time.Minute, channels.RetryAfter(err, time.Now())))
	}
	return refusal{err, why.Code}
}

// upload is a message with a file.
type upload struct {
	message any
	file    string
}

func (u upload) encode() (io.Reader, string, error) {
	message, err := json.Marshal(u.message)
	if err != nil {
		return nil, "", err
	}
	var b bytes.Buffer
	form := multipart.NewWriter(&b)
	file, err := form.CreateFormFile("files[0]", outputName)
	if err == nil {
		_, err = io.WriteString(file, u.file)
	}
	return &b, form.FormDataContentType(), errors.Join(err, form.WriteField("payload_json", string(message)), form.Close())
}

// ask sends one request. What it's about counts against the limits.
func (b bot) ask(ctx context.Context, about, method, path string, body, answer any) error {
	var content io.Reader = http.NoBody
	kind := ""
	var err error
	switch v := body.(type) {
	case nil:
	case upload:
		content, kind, err = v.encode()
	default:
		var raw []byte
		raw, err = json.Marshal(v)
		content, kind = bytes.NewReader(raw), "application/json"
	}
	if err != nil {
		return errors.New("could not encode a request to Discord")
	}
	return b.pacer.Do(b.token, about, b.Now, b.urgency, func() error {
		req, err := http.NewRequestWithContext(ctx, method, api+path, content)
		if err != nil {
			return errors.New("could not make a request to Discord")
		}
		req.Header.Set("User-Agent", agent)
		if kind != "" {
			req.Header.Set("Content-Type", kind)
		}
		// What answers a press has a token of its own in the address.
		if !strings.HasPrefix(path, "/interactions/") && !strings.HasPrefix(path, "/webhooks/") {
			req.Header.Set("Authorization", "Bot "+b.token)
		}
		res, err := b.HTTP().Do(req)
		if err != nil {
			return channels.Unreachable(err)
		}
		defer res.Body.Close()
		if res.StatusCode < 200 || res.StatusCode >= 300 {
			return refused(res)
		}
		if answer != nil && json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(answer) != nil {
			return channels.ErrInvalidReply
		}
		return nil
	})
}

// opened holds the channel of each private chat, which stays the same. A bot is made anew for each
// post, and one that keeps asking for private chats can be stopped from it.
var opened sync.Map

func (b bot) chat(account string) [sha256.Size]byte {
	return sha256.Sum256([]byte(b.token + "\x00" + account))
}

// channelOf is where to post for an address. For somebody's private chat that has to be asked.
func (b bot) channelOf(ctx context.Context, address string) (string, error) {
	account, private := strings.CutPrefix(address, "@")
	if !private {
		return address, nil
	}
	if id, ok := opened.Load(b.chat(account)); ok {
		return id.(string), nil
	}
	var chat struct{ ID string }
	if err := b.ask(ctx, address, http.MethodPost, "/users/@me/channels", object{"recipient_id": account}, &chat); err != nil {
		return "", err
	}
	if chat.ID == "" {
		return "", channels.ErrInvalidReply
	}
	opened.Store(b.chat(account), chat.ID)
	return chat.ID, nil
}

// at does something in the channel for an address, or in one of its threads.
func (b bot) at(ctx context.Context, address, thread string, do func(channel string) error) error {
	if thread != "" {
		return do(thread)
	}
	channel, err := b.channelOf(ctx, address)
	if err != nil {
		return err
	}
	if err = do(channel); code(err) == unknownChannel && channel != address {
		opened.Delete(b.chat(strings.TrimPrefix(address, "@")))
		if channel, err = b.channelOf(ctx, address); err == nil {
			err = do(channel)
		}
	}
	return err
}

// explain turns Discord's reasons into what the rest of Firstline goes by.
func explain(err error, thread string) error {
	switch code(err) {
	case unknownMessage:
		return channels.StatusError(http.StatusBadRequest)
	case unknownChannel:
		if thread != "" {
			return channels.ErrNoThread
		}
		return advised{err, noChannel}
	case missingAccess, missingRight:
		return advised{err, notAllowed}
	case noPrivateChat, noSharedServer:
		return advised{err, noPrivate}
	case lockedThread:
		return advised{channels.StatusError(http.StatusBadRequest), locked}
	}
	return err
}
