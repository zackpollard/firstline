package watchdog

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The watchdog's file can name a channel that this version doesn't have. It has to watch all
// the same, as long as it can still tell somebody.
func TestUnknownChannelsAreSkipped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "watch.yaml")
	none := func(string) (string, bool) { return "", false }
	const head = "core: https://firstline.example.org\ntoken: watchdog-token\nchannels:\n"
	const gone = "  - {kind: gone, url: 'https://example.org/private'}\n"
	const works = "  - {kind: webhook, url: 'https://example.org/pages'}\n"
	const want = `channel 1: this version of Firstline has no paging channel called "gone"`

	must(t, os.WriteFile(path, []byte(head+gone+works), 0600))
	cfg, err := load([]string{"--config", path}, none)
	must(t, err)
	if len(cfg.Channels) != 1 || cfg.Channels[0].Kind != "webhook" || len(cfg.skipped) != 1 || cfg.skipped[0].Error() != want {
		t.Fatal(cfg.Channels, cfg.skipped)
	}

	must(t, os.WriteFile(path, []byte(head+gone), 0600))
	if _, err := load([]string{"--config", path}, none); err == nil || err.Error() != want {
		t.Fatal("a watchdog that can't tell anyone:", err)
	}

	// A channel that exists but can't be used here is still a mistake.
	must(t, os.WriteFile(path, []byte(head+gone+works+"  - {kind: webpush}\n"), 0600))
	if _, err := load([]string{"--config", path}, none); err == nil || !strings.Contains(err.Error(), "channel 3 (webpush)") {
		t.Fatal(err)
	}
}

func TestVariablesAddChannelsInOrder(t *testing.T) {
	vars := map[string]string{
		"FIRSTLINE_WATCHDOG_CORE": "https://firstline.example.org", "FIRSTLINE_WATCHDOG_TOKEN": "test",
		"FIRSTLINE_WATCHDOG_WEBHOOK": "https://example.org/pages",
		"FIRSTLINE_WATCHDOG_NTFY":    "https://example.org/topic", "FIRSTLINE_WATCHDOG_NTFY_TOKEN": "a",
		"FIRSTLINE_WATCHDOG_PUSHOVER_TOKEN": "b", "FIRSTLINE_WATCHDOG_PUSHOVER_USER": "c",
		"FIRSTLINE_WATCHDOG_TELEGRAM_TOKEN": "1:d", "FIRSTLINE_WATCHDOG_TELEGRAM_CHAT_ID": "2",
		"FIRSTLINE_WATCHDOG_EMAIL": "me@example.org", "FIRSTLINE_SMTP_HOST": "mail.example.org", "FIRSTLINE_SMTP_FROM": "firstline@example.org",
	}
	cfg, err := load(nil, func(key string) (string, bool) { v, ok := vars[key]; return v, ok })
	must(t, err)
	want := []channel{
		{Kind: "webhook", URL: "https://example.org/pages"},
		{Kind: "ntfy", URL: "https://example.org/topic", Token: "a"},
		{Kind: "pushover", Token: "b", User: "c"},
		{Kind: "telegram", Token: "1:d", ChatID: "2"},
		{Kind: "email", To: "me@example.org"},
	}
	if !slices.Equal(cfg.Channels, want) || cfg.SMTP.Host != "mail.example.org" {
		t.Fatal(cfg.Channels, cfg.SMTP)
	}
}
