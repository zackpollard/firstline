package subscribe

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

// requestConfirmation asks the owner of an address whether they want this. Anyone can
// fill in the form, so until they say yes it changes nothing, not even earlier links.
func (s *Service) requestConfirmation(ctx context.Context, address string, components []string) error {
	sub, err := s.Store.LockEmailSubscription(ctx, address)
	if errors.Is(err, domain.ErrNotFound) {
		sub = domain.Subscription{ID: id.New("sub"), Kind: domain.SubscribeEmail, Target: address, Components: components, CreatedAt: s.Clock.Now()}
		sub.TokenHash = id.Hash(s.token(sub.ID, false))
		var ok bool
		if ok, err = s.Store.CreateSubscription(ctx, sub); err == nil && !ok {
			return nil
		}
	}
	if err != nil {
		return err
	}
	if slices.Equal(sub.Components, components) {
		if sub.ConfirmedAt != nil {
			return nil
		}
		return s.Store.QueueConfirmation(ctx, sub.ID, "confirm")
	}
	hash := id.Hash(s.choiceToken(sub.ID, components))
	if err := s.Store.ProposeSubscriptionChange(ctx, sub.ID, hash, components); err != nil {
		return err
	}
	return s.Store.QueueConfirmation(ctx, sub.ID, "confirm:"+hash)
}

// choiceToken is for the link that confirms another choice for a subscription.
func (s *Service) choiceToken(sub string, components []string) string {
	return s.token(sub+" "+strings.Join(components, " "), false)
}

func (s *Service) describeChoice(ctx context.Context, ids []string) (string, error) {
	if len(ids) == 0 {
		return "You will receive status updates for all components.", nil
	}
	components, err := s.componentMap(ctx)
	if err != nil {
		return "", err
	}
	names := make([]string, 0, len(ids))
	for _, key := range ids {
		c := components[key]
		if !c.Public {
			return "", domain.ErrNotFound
		}
		names = append(names, domain.Visible(c.Name))
	}
	return "You will receive status updates for " + domain.JoinNames(names) + ".", nil
}

func (s *Service) sendConfirmation(ctx context.Context, sub domain.Subscription, key string) error {
	token := s.token(sub.ID, false)
	if hash, ok := strings.CutPrefix(key, "confirm:"); ok {
		change, err := s.Store.SubscriptionChange(ctx, hash)
		if err != nil {
			return err
		}
		sub.Components = change.Components
		token = s.choiceToken(sub.ID, sub.Components)
	} else if sub.ConfirmedAt != nil {
		return domain.ErrNotFound
	}
	description, err := s.describeChoice(ctx, sub.Components)
	if err != nil {
		return err
	}
	link := s.StatusURL.JoinPath("subscribe", token).String()
	return s.mail(ctx, core.Mail{To: sub.Target, Subject: "Confirm your status subscription", Text: description + "\n\nConfirm this choice here.\n" + link})
}
