package store

import (
	"context"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

type ChatLink struct{ Digest, User, Bot, Kind, Config, Account string }

func (s *Store) StartLink(ctx context.Context, l ChatLink) error {
	_, err := s.exec(ctx, `INSERT INTO chat_links(digest,user_id,bot,kind,config_enc,expires) VALUES(?,?,?,?,?,?)`, l.Digest, l.User, l.Bot, l.Kind, l.Config, ms(s.clock.Now().Add(10*time.Minute)))
	return err
}
func (s *Store) PendingLinks(ctx context.Context) ([]ChatLink, error) {
	return all(ctx, s, func(r scanner) (l ChatLink, err error) {
		err = r.Scan(&l.Digest, &l.User, &l.Bot, &l.Kind, &l.Config)
		return l, err
	}, `SELECT digest,user_id,bot,kind,config_enc FROM chat_links WHERE account='' AND expires>?`, ms(s.clock.Now()))
}

// PruneChat removes links and buttons that can't be used any more, and events that can't come again.
func (s *Store) PruneChat(ctx context.Context, before time.Time) (int64, error) {
	links, err := s.exec(ctx, `DELETE FROM chat_links WHERE expires<=?`, ms(before))
	if err != nil {
		return 0, err
	}
	actions, err := s.exec(ctx, `DELETE FROM chat_actions WHERE expires<=?`, ms(before))
	if err != nil {
		return 0, err
	}
	seen, err := s.exec(ctx, `DELETE FROM chat_seen WHERE expires<=?`, ms(before))
	return links + actions + seen, err
}

// FinishLink leaves an hour to fill in the rest of the form, because the bot is no longer read for
// this link.
func (s *Store) FinishLink(ctx context.Context, bot, digest, account string) (bool, error) {
	now := s.clock.Now()
	n, err := s.exec(ctx, `UPDATE chat_links SET account=?,config_enc='',expires=? WHERE bot=? AND digest=? AND account='' AND expires>?`, account, ms(now.Add(time.Hour)), bot, digest, ms(now))
	return n == 1, err
}
func (s *Store) LinkedAccount(ctx context.Context, user, digest string) (string, error) {
	return one(ctx, s, scanString, `SELECT account FROM chat_links WHERE user_id=? AND digest=? AND expires>?`, user, digest, ms(s.clock.Now()))
}

type ChatPost struct {
	Channel, Revision, Incident, Item, Fingerprint string
	Message, Thread                                string
}

func (s *Store) chatPosts(ctx context.Context, ch, rev, where string, args ...any) ([]ChatPost, error) {
	return all(ctx, s, func(r scanner) (p ChatPost, err error) {
		p.Channel, p.Revision = ch, rev
		err = r.Scan(&p.Incident, &p.Item, &p.Message, &p.Thread, &p.Fingerprint)
		return p, err
	}, `SELECT incident_id,item,message,thread,fingerprint FROM chat_posts WHERE channel_id=? AND revision=? AND `+where, append([]any{ch, rev}, args...)...)
}

// IncidentPosts is what a chat has about one incident.
func (s *Store) IncidentPosts(ctx context.Context, ch, rev, incident string) ([]ChatPost, error) {
	return s.chatPosts(ctx, ch, rev, `incident_id=?`, incident)
}

// ChatHas reports whether a chat has a post about something, whoever's channel that was sent through.
func (s *Store) ChatHas(ctx context.Context, rev, incident, item string) (bool, error) {
	return one(ctx, s, scanBool, `SELECT EXISTS (SELECT 1 FROM chat_posts WHERE revision=? AND incident_id=? AND item=? AND message<>'')`, rev, incident, item)
}

// ChatTopics are the threads of a chat, by their incident.
func (s *Store) ChatTopics(ctx context.Context, ch, rev string) (map[string]string, error) {
	list, err := s.chatPosts(ctx, ch, rev, `item='topic'`)
	topics := map[string]string{}
	for _, p := range list {
		topics[p.Incident] = p.Thread
	}
	return topics, err
}

// ChatPostOf is what was posted as a message, and ChatThread what started a thread. They're empty
// for one that isn't about an incident.
func (s *Store) ChatPostOf(ctx context.Context, ch, rev, message string) (ChatPost, error) {
	return s.chatPost(ctx, ch, rev, `message`, message)
}
func (s *Store) ChatThread(ctx context.Context, ch, rev, thread string) (ChatPost, error) {
	return s.chatPost(ctx, ch, rev, `item='topic' AND thread`, thread)
}
func (s *Store) chatPost(ctx context.Context, ch, rev, which, id string) (ChatPost, error) {
	if id == "" {
		return ChatPost{}, nil
	}
	list, err := s.chatPosts(ctx, ch, rev, which+`=?`, id)
	if err != nil || len(list) == 0 {
		return ChatPost{}, err
	}
	return list[0], nil
}

// ChatOrder lists the channels of a chat that several people share: those that said something about
// the incident already, by who did first, and then the others in the order they were paged. It's
// empty when nobody was paged there and nothing was said yet.
func (s *Store) ChatOrder(ctx context.Context, rev, incident string) ([]string, error) {
	return all(ctx, s, scanString, `SELECT channel FROM (
		SELECT d.channel_id AS channel,NULL AS posted,d.sent_at AS paged FROM chat_routes r JOIN page_deliveries d ON d.id=r.delivery_id JOIN pages p ON p.id=d.page_id
			WHERE r.revision=? AND p.incident_id=? AND d.sent_at IS NOT NULL AND d.channel_id IS NOT NULL
		UNION ALL SELECT channel_id,created_at,NULL FROM chat_posts WHERE revision=? AND incident_id=? AND item NOT LIKE 'page:%') AS said
		GROUP BY channel ORDER BY CASE WHEN MIN(posted) IS NULL THEN 1 ELSE 0 END,MIN(posted),
			CASE WHEN MIN(paged) IS NULL THEN 1 ELSE 0 END,MIN(paged),channel`, rev, incident, rev, incident)
}

// FollowChat says whether a chat gets every incident from now on, or only those it's paged for. A
// look that began before the channel was changed or switched off has no say in it any more.
func (s *Store) FollowChat(ctx context.Context, ch domain.Channel, rev string, every bool) error {
	before, err := all(ctx, s, scanString, `SELECT revision FROM chat_follows WHERE channel_id=?`, ch.ID)
	const current = ` FROM channels WHERE id=? AND config_enc=? AND id IN (` + usedChannels + `)`
	switch {
	case err != nil || every && len(before) == 1 && before[0] == rev || !every && len(before) == 0:
		return err
	case every:
		_, err = s.exec(ctx, `INSERT INTO chat_follows(channel_id,revision,since) SELECT id,CAST(? AS TEXT),CAST(? AS BIGINT)`+current+`
			ON CONFLICT(channel_id) DO UPDATE SET revision=excluded.revision,since=excluded.since`, rev, ms(s.clock.Now()), ch.ID, ch.ConfigEnc)
	default:
		_, err = s.exec(ctx, `DELETE FROM chat_follows WHERE channel_id IN (SELECT id`+current+`)`, ch.ID, ch.ConfigEnc)
	}
	return err
}

// EndChatFollows is for chats that aren't in use now. Switched on again, one starts with what's open
// then, and not with everything that happened in between.
func (s *Store) EndChatFollows(ctx context.Context) error {
	idle, err := all(ctx, s, scanString, `SELECT channel_id FROM chat_follows WHERE channel_id NOT IN (`+usedChannels+`)`)
	for _, ch := range idle {
		if _, err := s.exec(ctx, `DELETE FROM chat_follows WHERE channel_id=? AND channel_id NOT IN (`+usedChannels+`)`, ch); err != nil {
			return err
		}
	}
	return err
}

const usedChannels = `SELECT id FROM channels WHERE enabled AND user_id IN (SELECT id FROM users WHERE NOT disabled)`

// ChatIncident is one that a chat shows. Needs says how much somebody has to do with it.
type ChatIncident struct {
	ID    string
	Needs Needs
}
type Needs int

const (
	NeedsNobody  Needs = iota
	NeedsSomeone       // somebody was paged for it, or has it
	NeedsAnswer        // a page, a question or an approval waits
)

// ChatIncidents are the open ones and yesterday's, and those with a question that still waits, or
// was answered since yesterday. The same goes for a suggested rule, and one that the chat has a
// message about counts until a day after its time is up, so that the message says what came of it.
// The chat was paged for them, has a card for them, or gets every incident that wasn't over before it
// asked for that.
func (s *Store) ChatIncidents(ctx context.Context, ch, rev string) ([]ChatIncident, error) {
	// Both databases have to be led to start from the few incidents. SQLite does a CROSS JOIN in the
	// order it's written, and otherwise reads all that was ever sent to the channel for each of them.
	// PostgreSQL would read all pages for an EXISTS, but not to count those of one incident.
	now := s.clock.Now()
	yesterday, lastMonth := ms(now.Add(-24*time.Hour)), ms(now.Add(-30*24*time.Hour))
	return all(ctx, s, func(r scanner) (i ChatIncident, err error) {
		err = r.Scan(&i.ID, &i.Needs)
		return i, err
	}, `SELECT i.id,CASE
			WHEN i.resolved_at IS NULL AND (0<(SELECT COUNT(*) FROM pages p WHERE p.incident_id=i.id AND `+pageWaiting+`)
				OR EXISTS (SELECT 1 FROM questions q WHERE q.incident_id=i.id AND q.status='open' AND NOT q.quiet)
				OR EXISTS (SELECT 1 FROM tool_calls t WHERE t.incident_id=i.id AND t.status='pending_approval')) THEN 2
			WHEN i.owner_kind='user' OR 0<(SELECT COUNT(*) FROM pages p WHERE p.incident_id=i.id) THEN 1
			ELSE 0 END
		FROM incidents i WHERE i.id IN (
			SELECT id FROM incidents WHERE resolved_at IS NULL OR resolved_at>?
			UNION ALL SELECT incident_id FROM questions WHERE quiet AND (status='open' AND created_at>? OR answered_at>?)
			UNION ALL SELECT t.incident_id FROM tool_calls t WHERE t.status='succeeded' AND t.expires_at>? AND t.tool=? AND (t.outcome='' AND t.expires_at>?
				OR EXISTS (SELECT 1 FROM chat_posts c WHERE c.channel_id=? AND c.revision=? AND c.incident_id=t.incident_id AND c.item='rule:'||t.id)))
		AND (0<(SELECT COUNT(*) FROM pages p CROSS JOIN page_deliveries d CROSS JOIN chat_routes r
				WHERE p.incident_id=i.id AND d.page_id=p.id AND r.delivery_id=d.id AND d.channel_id=? AND r.revision=? AND d.sent_at IS NOT NULL)
			OR EXISTS (SELECT 1 FROM chat_posts c WHERE c.channel_id=? AND c.revision=? AND c.incident_id=i.id AND c.item='card')
			OR EXISTS (SELECT 1 FROM chat_follows f WHERE f.channel_id=? AND f.revision=? AND (i.resolved_at IS NULL OR i.resolved_at>f.since)))
		ORDER BY i.id DESC`, yesterday, lastMonth, yesterday, yesterday, domain.SuggestRule, ms(now), ch, rev, ch, rev, ch, rev, ch, rev)
}
func (s *Store) SaveChatPost(ctx context.Context, p ChatPost, account string, actions map[string]string, ttl time.Duration) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		if _, err := s.exec(ctx, `INSERT INTO chat_posts(channel_id,revision,incident_id,item,message,thread,fingerprint,created_at) VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(channel_id,revision,incident_id,item) DO UPDATE SET message=excluded.message,thread=excluded.thread,fingerprint=excluded.fingerprint`, p.Channel, p.Revision, p.Incident, p.Item, p.Message, p.Thread, p.Fingerprint, ms(s.clock.Now())); err != nil {
			return err
		}
		if _, err := s.exec(ctx, `DELETE FROM chat_actions WHERE channel_id=? AND revision=? AND message=?`, p.Channel, p.Revision, p.Message); err != nil {
			return err
		}
		for digest, action := range actions {
			if _, err := s.exec(ctx, `INSERT INTO chat_actions(digest,channel_id,revision,incident_id,account,message,action,expires) VALUES(?,?,?,?,?,?,?,?)`, digest, p.Channel, p.Revision, p.Incident, account, p.Message, action, ms(s.clock.Now().Add(ttl))); err != nil {
				return err
			}
		}
		return nil
	})
}

// ForgetThread is for a thread that somebody deleted. The card, and what still waits for an
// answer, are then posted anew. What the responder said there isn't said again.
func (s *Store) ForgetThread(ctx context.Context, ch, rev, incident string) error {
	_, err := s.exec(ctx, `DELETE FROM chat_posts WHERE channel_id=? AND revision=? AND incident_id=? AND item NOT LIKE 'page:%' AND item NOT LIKE 'text:%'`, ch, rev, incident)
	return err
}

// ForgetPosts is for a thread that's gone while the card it hung from is still there. Only what was
// in it is posted anew.
func (s *Store) ForgetPosts(ctx context.Context, ch, rev, incident, thread string) error {
	_, err := s.exec(ctx, `DELETE FROM chat_posts WHERE channel_id=? AND revision=? AND incident_id=? AND thread=? AND item<>'card' AND item NOT LIKE 'page:%' AND item NOT LIKE 'text:%'`, ch, rev, incident, thread)
	return err
}

func (s *Store) TakeChatAction(ctx context.Context, ch, rev, account, digest, message string) (incident, action string, err error) {
	if s.Replicated() {
		// The message before its buttons, as in SaveChatPost, or the two could wait for each other.
		if _, err := s.exec(ctx, `SELECT 1 FROM chat_posts WHERE channel_id=? AND revision=? AND message=? FOR UPDATE`, ch, rev, message); err != nil {
			return "", "", err
		}
	}
	type pair struct{ i, a string }
	v, err := one(ctx, s, func(r scanner) (p pair, e error) { e = r.Scan(&p.i, &p.a); return p, e }, `DELETE FROM chat_actions WHERE digest=? AND channel_id=? AND revision=? AND (account=? OR account='') AND message=? AND expires>? RETURNING incident_id,action`, digest, ch, rev, account, message, ms(s.clock.Now()))
	if err == nil {
		// A one-time button on a persistent card needs a fresh value for the next use.
		_, err = s.exec(ctx, `UPDATE chat_posts SET fingerprint='' WHERE channel_id=? AND revision=? AND message=? AND (item='card' OR item LIKE 'call:%' OR item LIKE 'question:%' OR item LIKE 'rule:%')`, ch, rev, message)
	}
	return v.i, v.a, err
}

// ChatAction is what a button stands for, without using it up. It's empty for one that doesn't count
// any more, and for that of a page.
func (s *Store) ChatAction(ctx context.Context, digest string) (string, error) {
	return one(ctx, s, scanString, `SELECT COALESCE((SELECT action FROM chat_actions WHERE digest=?),'')`, digest)
}

// Claim the update before running its effects in this transaction.
func (s *Store) ClaimChatUpdate(ctx context.Context, key string, seq int64) (bool, error) {
	n, err := s.exec(ctx, `INSERT INTO cursors(name,seq,updated_at) VALUES(?,?,?) ON CONFLICT(name) DO UPDATE SET seq=excluded.seq,updated_at=excluded.updated_at WHERE cursors.seq<excluded.seq OR cursors.updated_at<?`, key, seq, ms(s.clock.Now()), ms(s.clock.Now().Add(-24*time.Hour)))
	return n == 1, err
}

// ClaimChatEvent does the same for an app that gives each event an ID instead of a place in a queue.
// It's remembered for longer than the day that a look at what nobody heard goes back.
func (s *Store) ClaimChatEvent(ctx context.Context, bot, event string) (bool, error) {
	n, err := s.exec(ctx, `INSERT INTO chat_seen(bot,event,expires) VALUES(?,?,?) ON CONFLICT DO NOTHING`, bot, event, ms(s.clock.Now().Add(48*time.Hour)))
	return n == 1, err
}

func (s *Store) ChatChannels(ctx context.Context) ([]domain.Channel, error) {
	return all(ctx, s, scanChannel, `SELECT `+channelCols+` FROM channels WHERE id IN (`+usedChannels+`) ORDER BY id`)
}

func (s *Store) RouteChat(ctx context.Context, delivery, channel, rev string) error {
	_, err := s.exec(ctx, `INSERT INTO chat_routes(delivery_id,channel_id,revision) SELECT id,channel_id,? FROM page_deliveries WHERE id=? AND channel_id=? ON CONFLICT DO NOTHING`, rev, delivery, channel)
	return err
}

// ChatSource is called in the same transaction as Answer, Decide or AnswerSuggestion.
func (s *Store) ChatSource(ctx context.Context, by domain.Actor, kind, key, app, account string) error {
	query := `UPDATE questions SET answered_via=? WHERE id=? AND answered_by=?`
	if kind == "approval" || kind == "rule" {
		query = `UPDATE tool_calls SET decided_via=? WHERE id=? AND decided_by=?`
	}
	if err := s.execOne(ctx, query, app, key, by.ID); err != nil {
		return err
	}
	return s.AppendAudit(ctx, by, "chat."+kind, kind, key, app, map[string]string{"account": account})
}

// AuditApprovals records that a chat may approve now, or may not any more.
func (s *Store) AuditApprovals(ctx context.Context, by domain.Actor, ch domain.Channel, on bool) error {
	return s.AppendAudit(ctx, by, "channel.approvals", "channel", ch.ID, ch.Name, map[string]bool{"enabled": on})
}

// LinkGroup consumes the private Start proof when its owner saves a group channel.
func (s *Store) LinkGroup(ctx context.Context, ch domain.Channel, rev, bot, digest string) error {
	account, err := one(ctx, s, scanString, `DELETE FROM chat_links WHERE digest=? AND bot=? AND user_id=? AND expires>? AND account<>'' RETURNING account`, digest, bot, ch.UserID, ms(s.clock.Now()))
	if err != nil {
		return err
	}
	_, err = s.exec(ctx, `INSERT INTO chat_members(channel_id,revision,account) VALUES(?,?,?) ON CONFLICT(channel_id) DO UPDATE SET revision=excluded.revision,account=excluded.account`, ch.ID, rev, account)
	return err
}
func (s *Store) ChatMember(ctx context.Context, ch, rev string) (string, error) {
	return one(ctx, s, scanString, `SELECT COALESCE((SELECT account FROM chat_members WHERE channel_id=? AND revision=?),'')`, ch, rev)
}

type ChatAck struct {
	ID, Title, Body, By, Message string
	Over                         bool // it doesn't wait for anybody any more
}

// ChatAcks lists the pages of an incident, newest first. It also picks up acknowledgements made in the console or on another channel.
func (s *Store) ChatAcks(ctx context.Context, ch, rev, incident string) ([]ChatAck, error) {
	return all(ctx, s, func(r scanner) (a ChatAck, err error) {
		err = r.Scan(&a.ID, &a.Title, &a.Body, &a.By, &a.Message, &a.Over)
		return a, err
	}, `SELECT d.id,p.title,p.body,COALESCE(p.acked_by,''),d.provider_ref,`+pageOver+` FROM chat_routes r JOIN page_deliveries d ON d.id=r.delivery_id JOIN pages p ON p.id=d.page_id WHERE r.channel_id=? AND r.revision=? AND p.incident_id=? AND d.provider_ref<>'' ORDER BY p.created_at DESC,d.id`, ch, rev, incident)
}

// NoteProblem shows what's wrong with a channel. This and the next two do nothing once its settings
// have changed, because it was about the old ones.
func (s *Store) NoteProblem(ctx context.Context, c domain.Channel, problem string) error {
	_, err := s.exec(ctx, `UPDATE channels SET last_error=? WHERE id=? AND config_enc=?`, problem, c.ID, c.ConfigEnc)
	return err
}

// NoteTrouble shows a problem that may pass by itself, unless the channel has one to show already.
func (s *Store) NoteTrouble(ctx context.Context, c domain.Channel, problem string) error {
	_, err := s.exec(ctx, `UPDATE channels SET last_error=? WHERE id=? AND config_enc=? AND last_error=''`, problem, c.ID, c.ConfigEnc)
	return err
}

// EndTrouble takes one of these away again, and leaves any other problem.
func (s *Store) EndTrouble(ctx context.Context, c domain.Channel, problems ...string) error {
	marks, args := in(problems)
	_, err := s.exec(ctx, `UPDATE channels SET last_error='' WHERE id=? AND config_enc=? AND last_error IN `+marks, append([]any{c.ID, c.ConfigEnc}, args...)...)
	return err
}

// SwitchChat keeps the live page's credentials intact while its owner changes
// only boolean preferences. The caller has checked the patch and owns the transaction.
func (s *Store) SwitchChat(ctx context.Context, id, old, next string) error {
	return s.execOne(ctx, `UPDATE channels SET config_enc=? WHERE id=? AND config_enc=? AND NOT managed`, next, id, old)
}

func (s *Store) RecentTimeline(ctx context.Context, incident string, limit int) ([]domain.TimelineEntry, error) {
	return all(ctx, s, func(r scanner) (e domain.TimelineEntry, err error) {
		err = r.Scan(&e.Kind, &e.Title, &e.Body, &e.Actor.Kind, &e.Actor.ID, jsonCol{&e.Data}, timeCol{&e.CreatedAt})
		return e, err
	}, `SELECT kind,title,body,actor_kind,actor_id,data,created_at FROM timeline WHERE incident_id=? ORDER BY seq DESC LIMIT ?`, incident, limit)
}
