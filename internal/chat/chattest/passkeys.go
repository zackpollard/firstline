package chattest

import (
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/paging/channels/channelstest"
)

// passkeys plays approvals of people who confirm with a passkey. No chat can ask for one, so there's no way
// to a yes from here for them, whenever they turned it on. Others in the group keep theirs.
func (w *World) passkeys(config map[string]string, code string, private bool) {
	rings := w.everySounds(w.Channel(config, code))
	i := w.Open("Photos is down")
	asks := func(container string) {
		w.Helper()
		w.Call(i, "docker_restart", `{"runner":"web-1","container":"`+container+`","reason":"It hangs."}`)
		w.Pass()
	}
	if !private {
		w.passkeysInAGroup(config, asks, i, rings)
		return
	}

	// The message is from before, and still has the button.
	asks("photos")
	w.signs(w.User, true)
	w.Press(w.Account, "Approve", "Restart photos")
	w.Pass()
	if p := w.Post("Restart photos", signsElsewhere, "Deny"); offers(p, "Approve") || offers(p, "Yes, run it") {
		w.Errorf("a chat takes a yes: %+v", p)
	}
	// It came between the two presses.
	w.signs(w.User, false)
	asks("films")
	w.Press(w.Account, "Approve", "Restart films")
	w.signs(w.User, true)
	w.Press(w.Account, "Yes, run it", "Restart films")
	w.Pass()
	// And one that comes later doesn't offer it.
	asks("music")
	p := w.Post("Restart music", signsElsewhere, "Deny")
	if offers(p, "Approve") {
		w.Errorf("a chat takes a yes: %+v", p)
	}
	if !slices.ContainsFunc(p.Buttons, func(b channelstest.Button) bool { return strings.HasSuffix(b.URL, "#needs") }) {
		w.Errorf("there's no way to the action: %+v", p)
	}
	w.Press(w.Account, "Deny", "Restart music")
	w.Pass()
	w.Post("Restart music", "Denied by Sam")
	if w.Run != 0 {
		w.Errorf("%d actions ran without a passkey", w.Run)
	}

	// A rule changes what may run, so it's the same with one that the responder suggests.
	if rings {
		return // a card never offers it
	}
	w.signs(w.User, false)
	w.suggests(i)
	w.signs(w.User, true)
	w.Press(w.Account, "Approve", ruleWords)
	w.Pass()
	if p := w.Post("Suggested rule", signsElsewhere, "Decline"); offers(p, "Approve") || offers(p, "Yes, add the rule") {
		w.Errorf("a chat adds a rule: %+v", p)
	}
	w.signs(w.User, false)
	w.Pass()
	w.Press(w.Account, "Approve", ruleWords)
	w.signs(w.User, true)
	w.Press(w.Account, "Yes, add the rule", ruleWords)
	w.Pass()
	if w.added() {
		w.Error("a rule was added without a passkey")
	}
	w.Press(w.Account, "Decline", ruleWords)
	w.Pass()
	w.Post("Suggested rule", ruleWords, "Declined by Sam")
}

const ruleWords = "Restart photos or films on any host, up to 2 times per incident"

func (w *World) suggests(i Incident) {
	w.Helper()
	w.Call(i, domain.SuggestRule, `{"name":"Restart the apps","tools":["docker_restart"],"hosts":["*"],"args":{"container":["photos","films"]},"limit":2,"needed":"One restart.","also":"The same for films.","why":"It helps."}`)
	w.Pass()
}

// everySounds reports whether every new message makes a sound there. A suggested rule then only goes on the card.
func (w *World) everySounds(ch domain.Channel) bool {
	app, err := w.Pager.Chat(w.Context(), w.Stored(ch.ID))
	w.must(err)
	return app.Features().Rings
}

const signsElsewhere = "You approve with your passkey. Open it in the console."

func (w *World) passkeysInAGroup(config map[string]string, asks func(string), i Incident, rings bool) {
	sam, account := w.User, w.Account
	grace := domain.User{Name: "Grace", Email: "grace@example.invalid", Role: domain.RoleAdmin}
	w.must(w.DB.PutUser(w.Context(), &grace))
	w.User, w.Account, w.Stranger = grace, w.Stranger, w.Account
	bot := map[string]string{}
	for name, value := range config {
		if value != "true" {
			bot[name] = value
		}
	}
	w.Channel(config, w.Link(bot))
	hers := w.Account
	w.User, w.Account, w.Stranger = sam, account, hers

	w.signs(grace, true)
	asks("photos")
	w.Press(hers, "Approve", "Restart photos")
	w.Heard(hers, signsElsewhere)
	w.Pass()
	if p := w.Post("Restart photos"); !offers(p, "Approve") || offers(p, "Yes, run it") {
		w.Errorf("it took the button from the other one: %+v", p)
	}
	w.Press(account, "Approve", "Restart photos")
	w.Press(account, "Yes, run it", "Restart photos")
	w.Pass()
	w.Post("Restart photos", "Approved by Sam")
	if w.Run != 1 {
		w.Fatalf("it ran %d times", w.Run)
	}

	// He turns it on between his two presses. Hers would count.
	w.signs(grace, false)
	asks("music")
	w.Press(account, "Approve", "Restart music")
	w.signs(sam, true)
	w.Press(account, "Yes, run it", "Restart music")
	w.Heard(account, signsElsewhere)
	w.Pass()
	w.Post("Restart music", "Approve")
	if w.Run != 1 {
		w.Fatalf("it ran %d times", w.Run)
	}

	// With both of them there's nobody left whose yes counts here.
	w.signs(grace, true)
	asks("films")
	if p := w.Post("Restart films", "Approving takes a passkey here. Open it in the console.", "Deny"); offers(p, "Approve") {
		w.Errorf("a chat takes a yes: %+v", p)
	}
	w.Press(hers, "Deny", "Restart films")
	w.Pass()
	w.Post("Restart films", "Denied by Grace")
	if w.Run != 1 {
		w.Errorf("it ran %d times", w.Run)
	}

	// The same with a suggested rule.
	if rings {
		return
	}
	w.suggests(i)
	if p := w.Post("Suggested rule", ruleWords, "Adding a rule takes a passkey here. Open it in the console.", "Decline"); offers(p, "Approve") {
		w.Errorf("a chat adds a rule: %+v", p)
	}
	w.signs(sam, false)
	w.Pass()
	w.Press(hers, "Approve", ruleWords)
	w.Heard(hers, signsElsewhere)
	w.Press(account, "Approve", ruleWords)
	w.signs(sam, true)
	w.signs(grace, false)
	w.Press(account, "Yes, add the rule", ruleWords)
	w.Heard(account, signsElsewhere)
	if w.added() {
		w.Fatal("a rule was added without a passkey")
	}
	w.Pass()
	w.Press(hers, "Approve", ruleWords)
	w.Press(hers, "Yes, add the rule", ruleWords)
	w.Pass()
	w.Post("Suggested rule", ruleWords, "Added by Grace")
	if !w.added() {
		w.Error("it wasn't added")
	}
}

// signs turns on or off that somebody confirms with a passkey, one that works at this address.
func (w *World) signs(u domain.User, on bool) {
	w.Helper()
	keys, err := w.DB.Passkeys(w.Context(), u.ID)
	w.must(err)
	if len(keys) == 0 {
		w.must(w.DB.InsertPasskey(w.Context(), domain.Passkey{ID: "pky_" + u.ID, UserID: u.ID, Credential: []byte(u.ID), PublicKey: []byte("key"), Domain: "firstline.example", Name: "Phone"}))
	}
	w.must(w.DB.SetSignsApprovals(w.Context(), u.ID, on))
}

func offers(p channelstest.Post, label string) bool {
	return slices.ContainsFunc(p.Buttons, func(b channelstest.Button) bool { return b.Label == label })
}
