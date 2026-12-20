package paging

import (
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func instant(t *testing.T, text string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, text)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestHours(t *testing.T) {
	for _, tc := range []struct {
		name, at, from, to, next string
		day                      int
		in                       bool
	}{
		{"always", "2026-12-20T01:00:00Z", "", "", "", 0, true},
		{"end midnight", "2026-12-20T23:59:59Z", "20:00", "24:00", "", 0, true},
		{"end excluded", "2026-12-21T00:00:00Z", "20:00", "24:00", "2026-12-27T20:00:00Z", 0, false},
		{"Saturday into Sunday", "2026-12-20T01:00:00Z", "23:30", "02:00", "", 6, true},
		{"same time next day", "2026-12-20T03:00:00Z", "04:00", "04:00", "", 6, true},
		{"gap", "2026-03-29T00:50:00Z", "01:15", "04:00", "2026-03-29T01:00:00Z", 0, false},
		{"missing window", "2026-03-29T00:50:00Z", "01:15", "01:45", "2026-04-05T00:15:00Z", 0, false},
		{"second occurrence", "2026-10-25T00:55:00Z", "01:15", "01:45", "2026-10-25T01:15:00Z", 0, false},
		{"second start inclusive", "2026-10-25T01:15:00Z", "01:15", "01:45", "", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := domain.User{Timezone: "Europe/London"}
			if tc.from != "" {
				u.Hours = []domain.HoursWindow{{Days: []int{tc.day}, Start: tc.from, End: tc.to}}
			}
			in, next := hours(u, instant(t, tc.at))
			if in != tc.in || (next == nil) != (tc.next == "") || next != nil && !next.Equal(instant(t, tc.next)) {
				t.Fatalf("in %v, next %v", in, next)
			}
		})
	}
}

func TestRota(t *testing.T) {
	r := domain.Rota{ID: "r", Members: []string{"one", "two"}, Timezone: "Europe/London", StartsAt: instant(t, "2026-03-22T09:00:00Z"), ShiftDays: 7}
	overrides := []domain.RotaOverride{{RotaID: r.ID, UserID: "cover", StartsAt: instant(t, "2026-03-30T01:00:00Z"), EndsAt: instant(t, "2026-03-31T01:00:00Z")}}
	for _, tc := range []struct{ at, want string }{
		{"2026-03-22T08:59:59Z", ""}, {"2026-03-22T09:00:00Z", "one"},
		{"2026-03-29T07:59:59Z", "one"}, {"2026-03-29T08:00:00Z", "two"},
		{"2026-03-30T01:00:00Z", "cover"}, {"2026-03-31T01:00:00Z", "two"},
		{"2026-04-05T08:00:00Z", "one"}, {"2026-10-25T08:59:59Z", "one"}, {"2026-10-25T09:00:00Z", "two"},
	} {
		if got := onRota(r, overrides, instant(t, tc.at)); got != tc.want {
			t.Errorf("%s got %q want %q", tc.at, got, tc.want)
		}
	}
	r.StartsAt = instant(t, "2026-03-22T01:30:00Z")
	if onRota(r, nil, instant(t, "2026-03-29T01:00:00Z")) != "two" {
		t.Fatal("shift did not start after the gap")
	}
	r.Members = nil
	if onRota(r, nil, storetest.Start) != "" {
		t.Fatal("empty rota")
	}
}

func TestEscalate(t *testing.T) {
	now := storetest.Start
	future := now.Add(time.Minute)
	past := now.Add(-time.Minute)
	r := roster{users: map[string]domain.User{"a": {ID: "a"}, "b": {ID: "b"}}, channels: map[string][]domain.Channel{"a": {{ID: "1"}, {ID: "2", UrgentOnly: true}}, "b": {{ID: "3"}}}}
	policy := domain.EscalationPolicy{Repeat: 2, Steps: []domain.EscalationStep{
		{Targets: []domain.PageTarget{{Kind: "user", ID: "a"}, {Kind: "user", ID: "a"}}, WaitMinutes: 1},
		{Targets: []domain.PageTarget{{Kind: "user", ID: "b"}}, WaitMinutes: 2},
	}}
	lead := "b"
	sent := domain.PageDelivery{Status: domain.DeliverySent, SentAt: &past}
	failed := domain.PageDelivery{Status: domain.DeliveryFailed}
	for _, tc := range []struct {
		name                     string
		page                     domain.Page
		step, round, left, count int
		status                   domain.PageStatus
		wait                     time.Duration
	}{
		{"first", domain.Page{RoundsLeft: 2}, 0, 0, 2, 1, domain.PageActive, 0},
		{"urgent", domain.Page{Urgency: domain.UrgencyUrgent, RoundsLeft: 2}, 0, 0, 2, 2, domain.PageActive, 0},
		{"lead", domain.Page{Step: -1, LeadUserID: &lead, RoundsLeft: 2}, -1, 0, 2, 1, domain.PageActive, 0},
		{"lead wait", domain.Page{Step: -1, LeadUserID: &lead, RoundsLeft: 2, Deliveries: []domain.PageDelivery{{Step: -1, SentAt: &now}}}, -1, 0, 2, 0, domain.PageActive, time.Minute},
		{"pending", domain.Page{RoundsLeft: 2, Deliveries: []domain.PageDelivery{{Status: domain.DeliveryPending}}}, 0, 0, 2, 0, domain.PageActive, 0},
		{"sending", domain.Page{RoundsLeft: 2, Deliveries: []domain.PageDelivery{{Status: domain.DeliverySending}}}, 0, 0, 2, 0, domain.PageActive, 0},
		{"failed step", domain.Page{RoundsLeft: 2, Deliveries: []domain.PageDelivery{failed}}, 1, 0, 2, 1, domain.PageActive, 0},
		{"mixed wait", domain.Page{RoundsLeft: 2, Deliveries: []domain.PageDelivery{failed, {SentAt: &now}}}, 0, 0, 2, 0, domain.PageActive, time.Minute},
		{"wait elapsed", domain.Page{RoundsLeft: 2, Deliveries: []domain.PageDelivery{sent}}, 1, 0, 2, 1, domain.PageActive, 0},
		{"failed round", domain.Page{RoundsLeft: 2, Step: 1, Deliveries: []domain.PageDelivery{failed, {Step: 1, Status: domain.DeliveryFailed}}}, 0, 1, 2, 0, domain.PageActive, 2 * time.Minute},
		{"pause", domain.Page{RoundsLeft: 2, Round: 1, NextAt: &future}, 0, 1, 2, 0, domain.PageActive, time.Minute},
		{"repeat", domain.Page{RoundsLeft: 2, Step: 1, Deliveries: []domain.PageDelivery{sent, {Step: 1, Status: domain.DeliveryFailed}}}, 0, 1, 1, 1, domain.PageActive, 0},
		{"lead repeat", domain.Page{RoundsLeft: 2, LeadUserID: &lead, Step: 1, Deliveries: []domain.PageDelivery{sent, {Step: 1, Status: domain.DeliveryFailed}}}, -1, 1, 1, 1, domain.PageActive, 0},
		{"last round", domain.Page{RoundsLeft: 1, Step: 1, Deliveries: []domain.PageDelivery{sent, {Step: 1, Status: domain.DeliveryFailed}}}, 1, 0, 0, 0, domain.PageExhausted, 0},
		{"ack", domain.Page{Status: domain.PageAcked}, 0, 0, 0, 0, domain.PageAcked, 0},
		{"cancel", domain.Page{Status: domain.PageCancelled}, 0, 0, 0, 0, domain.PageCancelled, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.page.Status == "" {
				tc.page.Status = domain.PageActive
			}
			p, d := escalate(tc.page, policy, r, now)
			if p.Status != tc.status || p.Step != tc.step || p.Round != tc.round || p.RoundsLeft != tc.left || len(d) != tc.count || (p.NextAt == nil) != (tc.wait == 0) || p.NextAt != nil && p.NextAt.Sub(now) != tc.wait {
				t.Fatalf("%+v %+v", p, d)
			}
			if p.Status == domain.PageExhausted && !p.EndedAt.Equal(now) {
				t.Fatal("missing end")
			}
		})
	}
	r.users["a"] = domain.User{ID: "a", Hours: []domain.HoursWindow{{Days: []int{0}, Start: "13:00", End: "15:00"}}}
	p, d := escalate(domain.Page{Status: domain.PageActive}, policy, r, now)
	if p.Step != 1 || len(d) != 1 || d[0].UserID != "b" {
		t.Fatal("out of hours target was not skipped")
	}
}
