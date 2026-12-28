package chattest

import (
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/paging/channels/channelstest"
)

func (w *World) merge(config map[string]string, code string, _ bool) {
	ch := w.Channel(config, code)
	ctx := w.Context()
	app, err := w.Pager.Chat(ctx, w.Stored(ch.ID))
	w.must(err)
	k := w.Open("Storage is down")
	i := w.Open("Uploads fail")
	w.Call(i, "page_human", `{"reason":"Please check the disks.","urgent":true}`)
	w.Pass()
	page := w.Post("Please check the disks.", "Acknowledge")
	card := w.Post("Uploads fail", "Take over")
	q := w.Asks(i, "Which disk?", "The first")
	w.Call(i, "docker_restart", `{"runner":"web-1","container":"photos","reason":"Clears the queue."}`)
	w.Pass()
	question := w.Post("Which disk?", "The first")
	approval := w.Post("Restart photos on web-1", "Approve")
	if app.Features().Threads && (approval.Thread == "" || approval.Thread != question.Thread) {
		w.Fatal("missing topic", question, approval)
	}
	_, err = w.incidents.Merge(ctx, domain.UserActor(w.User.ID), i.ID, k.ID, "The same disk failed")
	w.must(err)

	// These presses were on their way when the incidents were merged.
	const merged = "Merged into #1"
	const link = "https://firstline.example/app/incidents/1"
	for label, p := range map[string]channelstest.Post{"Approve": approval, "The first": question, "Resolve": card, "Acknowledge": page} {
		before := len(w.App.Told(w.Account))
		if !w.App.Press(w.Account, p.ID, label, "") {
			w.Fatal("missing button", label)
		}
		w.Settle()
		if len(w.App.Told(w.Account)) != before+1 {
			w.Errorf("expected one answer to %q", label)
		}
		w.Heard(w.Account, merged)
		w.Heard(w.Account, link)
	}
	w.Pass()
	got, err := w.DB.LatestPage(ctx, k.ID)
	w.must(err)
	if got.AckedBy != nil {
		w.Fatal("old page acknowledged the keeper")
	}
	q, err = w.DB.Question(ctx, q.ID)
	w.must(err)
	if w.Run != 0 || q.Status != domain.QuestionWithdrawn {
		w.Fatal("an old button worked", q)
	}
	posts := w.App.Posts()
	for _, old := range []channelstest.Post{card, page, question, approval} {
		n := slices.IndexFunc(posts, func(p channelstest.Post) bool { return p.ID == old.ID })
		if n < 0 {
			w.Fatal("message disappeared", old.ID)
		}
		p := posts[n]
		if len(p.Buttons) != 0 || !strings.Contains(p.Text, merged) || strings.Contains(p.Text, "Resolved after") {
			w.Errorf("old message still asks for action or lacks the destination: %+v", p)
		}
		if (p.ID == card.ID || p.ID == page.ID) && !strings.Contains(p.Text, link) {
			w.Errorf("wrong link: %+v", p)
		}
	}
	before := len(posts)
	w.replies(question, "The second disk")
	w.App.Again()
	w.Settle()
	posts = w.App.Posts()
	if len(posts) != before+1 || !strings.Contains(posts[before].Text, merged) || !strings.Contains(posts[before].Text, link) {
		w.Errorf("expected one reply with a link, got %+v", posts)
	}
}
