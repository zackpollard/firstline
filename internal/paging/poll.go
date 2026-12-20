package paging

import (
	"context"
	"errors"
	"strconv"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

func (s *Service) poll(ctx context.Context, list []domain.PageDelivery) error {
	var jobs []func() error
	bots := map[string]channels.Telegram{}
	var problems []error
	for _, d := range list {
		ch, err := s.d.Store.Channel(ctx, *d.ChannelID)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		provider, err := s.provider(ctx, ch, "")
		if err != nil {
			problems = append(problems, err)
			continue
		}
		switch v := provider.(type) {
		case channels.Telegram:
			bots[id.Hash(v.Token)] = v
		case channels.Pushover:
			if d.ProviderRef == "" {
				continue
			}
			jobs = append(jobs, func() error {
				ack, err := v.Poll(ctx, d.ProviderRef)
				if err != nil {
					s.d.Log.Warn("Could not check a Pushover receipt", "channel", ch.ID, "error", err)
					return nil
				}
				if !ack {
					return nil
				}
				_, err = s.Ack(ctx, d.PageID, d.UserID, "Pushover")
				if obsolete(err) {
					return nil
				}
				return err
			})
		}
	}
	for key, bot := range bots {
		jobs = append(jobs, func() error { return s.telegram(ctx, "telegram:"+key, bot) })
	}
	return errors.Join(append(problems, parallel(jobs))...)
}

func obsolete(err error) bool {
	return errors.Is(err, domain.ErrConflict) || errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrForbidden)
}

func (s *Service) telegram(ctx context.Context, key string, bot channels.Telegram) error {
	cursor, _, err := s.d.Store.Cursor(ctx, key)
	if err != nil {
		return err
	}
	updates, err := bot.Updates(ctx, cursor.Seq)
	if err != nil {
		s.d.Log.Warn("Could not check Telegram acknowledgements", "error", err)
		return nil
	}
	for _, u := range updates {
		if u.ID < cursor.Seq {
			continue
		}
		err = s.consumeUpdate(ctx, key, bot, u)
		if err != nil {
			return err
		}
		cursor.Seq = u.ID + 1
	}
	return nil
}

// Advance the bot's cursor in the same commit as the acknowledgement. A
// rejected press also consumes its update, without touching the page.
func (s *Service) consumeUpdate(ctx context.Context, key string, bot channels.Telegram, u channels.Update) error {
	var confirmed *channels.Telegram
	err := s.d.Store.Tx(ctx, func(ctx context.Context) error {
		if u.Callback.ID != "" && u.Callback.Data != "" {
			t, d, err := s.button(ctx, bot, u)
			if err != nil && !obsolete(err) {
				return err
			}
			if err == nil {
				if _, err = s.Ack(ctx, d.PageID, d.UserID, "Telegram"); err != nil {
					return err
				}
				confirmed = &t
			}
		}
		return s.d.Store.AdvanceCursor(ctx, key, u.ID+1)
	})
	if obsolete(err) {
		return s.d.Store.AdvanceCursor(ctx, key, u.ID+1)
	}
	if err != nil {
		return err
	}
	if confirmed != nil {
		if err = confirmed.Confirm(ctx, u); err != nil {
			s.d.Log.Warn("Could not confirm the Telegram button press", "error", err)
		}
	}
	return nil
}

func (s *Service) button(ctx context.Context, bot channels.Telegram, u channels.Update) (channels.Telegram, domain.PageDelivery, error) {
	d, err := s.d.Store.DeliveryByAckHash(ctx, id.Hash(u.Callback.Data))
	if err != nil {
		return channels.Telegram{}, d, err
	}
	if d.ChannelID == nil || d.ChannelKind != domain.ChannelTelegram {
		return channels.Telegram{}, d, domain.ErrForbidden
	}
	ch, err := s.d.Store.Channel(ctx, *d.ChannelID)
	if err != nil {
		return channels.Telegram{}, d, err
	}
	provider, err := s.provider(ctx, ch, "")
	if err != nil {
		return channels.Telegram{}, d, err
	}
	t, ok := provider.(channels.Telegram)
	if !ok || bot.Token != t.Token || t.ChatID != strconv.FormatInt(u.Callback.Message.Chat.ID, 10) {
		return t, d, domain.ErrForbidden
	}
	return t, d, nil
}

func (s *Service) cancelRepeats(ctx context.Context) error {
	list, err := s.d.Store.PageRepeats(ctx)
	if err != nil {
		return err
	}
	var jobs []func() error
	for _, d := range list {
		jobs = append(jobs, func() error {
			if d.ChannelID == nil {
				s.d.Log.Warn("Cannot stop Pushover repeats after channel deletion", "delivery", d.ID)
			} else if err := s.cancelReceipt(ctx, d); err != nil {
				s.d.Log.Warn("Could not stop Pushover repeats", "delivery", d.ID, "error", err)
				return nil
			}
			return s.d.Store.ClearPageRef(ctx, d)
		})
	}
	return parallel(jobs)
}

func (s *Service) cancelReceipt(ctx context.Context, d domain.PageDelivery) error {
	ch, err := s.d.Store.Channel(ctx, *d.ChannelID)
	if err != nil {
		return err
	}
	provider, err := s.provider(ctx, ch, "")
	if err != nil {
		return err
	}
	return provider.(channels.Pushover).Cancel(ctx, d.ProviderRef)
}
