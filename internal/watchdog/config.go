package watchdog

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/mail"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/zackpollard/firstline/internal/config"
)

type settings struct {
	Core        string        `yaml:"core"`
	Token       string        `yaml:"token"`
	State       string        `yaml:"state"`
	Listen      string        `yaml:"listen"`
	Ping        string        `yaml:"ping"`
	Interval    time.Duration `yaml:"interval"`
	Timeout     time.Duration `yaml:"timeout"`
	After       time.Duration `yaml:"after"`
	PagingAfter time.Duration `yaml:"pagingAfter"`
	Repeat      time.Duration `yaml:"repeat"`
	Channels    []channel     `yaml:"channels"`
	SMTP        config.SMTP   `yaml:"smtp"`
}

type channel struct {
	Kind   string `yaml:"kind"`
	URL    string `yaml:"url"`
	Token  string `yaml:"token"`
	User   string `yaml:"user"`
	ChatID string `yaml:"chatId"`
	To     string `yaml:"to"`
}

func defaults() settings {
	return settings{
		State: "watchdog.json", Listen: ":8081",
		Interval: 15 * time.Second, Timeout: 10 * time.Second,
		After: 3 * time.Minute, PagingAfter: 5 * time.Minute, Repeat: 5 * time.Minute,
		SMTP: config.SMTP{TLS: "starttls", Port: 587},
	}
}

func load(args []string, lookup func(string) (string, bool)) (settings, error) {
	cfg := defaults()
	env := func(name string) string { v, _ := lookup("FIRSTLINE_WATCHDOG_" + name); return v }
	flags := flag.NewFlagSet("watchdog", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	file := flags.String("config", env("CONFIG"), "YAML configuration file")
	if flags.Parse(args) != nil || flags.NArg() != 0 {
		return cfg, errors.New("use firstline watchdog with an optional --config file")
	}
	if *file != "" {
		b, err := os.ReadFile(*file)
		if err != nil {
			return cfg, err
		}
		if err := yaml.UnmarshalWithOptions(b, &cfg, yaml.Strict()); err != nil {
			// The whole error quotes the file, which holds credentials.
			if e, ok := errors.AsType[yaml.Error](err); ok && e.GetToken() != nil {
				return cfg, fmt.Errorf("%s, line %d: %s", *file, e.GetToken().Position.Line, e.GetMessage())
			}
			return cfg, fmt.Errorf("a duration in %s isn't written like 90s or 5m", *file)
		}
	} else {
		cfg.Core, cfg.Token, cfg.Ping = env("CORE"), env("TOKEN"), env("PING")
		if cfg.Token == "" {
			cfg.Token, _ = lookup("FIRSTLINE_WATCH_TOKEN")
		}
		if v := env("STATE"); v != "" {
			cfg.State = v
		}
		if v := env("LISTEN"); v != "" {
			cfg.Listen = v
		}
		for name, p := range map[string]*time.Duration{"AFTER": &cfg.After, "PAGING_AFTER": &cfg.PagingAfter, "INTERVAL": &cfg.Interval, "TIMEOUT": &cfg.Timeout, "REPEAT": &cfg.Repeat} {
			if raw := env(name); raw != "" {
				d, err := time.ParseDuration(raw)
				if err != nil {
					return cfg, errors.New("FIRSTLINE_WATCHDOG_" + name + " must be a duration such as 90s or 5m")
				}
				*p = d
			}
		}
		if v := env("WEBHOOK"); v != "" {
			cfg.Channels = append(cfg.Channels, channel{Kind: "webhook", URL: v})
		}
		if v := env("NTFY"); v != "" {
			cfg.Channels = append(cfg.Channels, channel{Kind: "ntfy", URL: v, Token: env("NTFY_TOKEN")})
		}
		if v := env("PUSHOVER_TOKEN"); v != "" {
			cfg.Channels = append(cfg.Channels, channel{Kind: "pushover", Token: v, User: env("PUSHOVER_USER")})
		}
		if v := env("TELEGRAM_TOKEN"); v != "" {
			cfg.Channels = append(cfg.Channels, channel{Kind: "telegram", Token: v, ChatID: env("TELEGRAM_CHAT_ID")})
		}
		if v := env("EMAIL"); v != "" {
			c, err := config.Load(func(k string) (string, bool) {
				if strings.HasPrefix(k, "FIRSTLINE_SMTP_") {
					return lookup(k)
				}
				return "", false
			})
			if err != nil {
				return cfg, err
			}
			cfg.SMTP = c.SMTP
			cfg.Channels = append(cfg.Channels, channel{Kind: "email", To: v})
		}
	}
	return cfg, cfg.validate()
}

func validURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Hostname() != "" && u.User == nil && u.Fragment == "" && (u.Scheme == "https" || u.Scheme == "http")
}

func (c settings) validate() error {
	if !validURL(c.Core) || strings.Contains(c.Core, "?") {
		return errors.New("set core to Firstline's address, such as https://firstline.example.org")
	}
	if c.Token == "" || strings.ContainsAny(c.Token, "\r\n") {
		return errors.New("set token to the server's FIRSTLINE_WATCH_TOKEN, on one line")
	}
	if c.Listen == "" || c.State == "" {
		return errors.New("set the watchdog's listen address and state file")
	}
	if c.Ping != "" && !validURL(c.Ping) {
		return errors.New("invalid watchdog ping URL")
	}
	if min(c.Interval, c.Timeout, c.After, c.PagingAfter, c.Repeat) <= 0 {
		return errors.New("watchdog durations must be positive")
	}
	if len(c.Channels) == 0 {
		return errors.New("set at least one watchdog channel")
	}
	for i, ch := range c.Channels {
		var needs string
		switch ch.Kind {
		case "pushover":
			if ch.User != "" && ch.Token != "" {
				continue
			}
			needs = "a token and a user key"
		case "telegram":
			if _, err := strconv.ParseInt(ch.ChatID, 10, 64); err == nil && ch.Token != "" && !strings.ContainsAny(ch.Token, "/?#") {
				continue
			}
			needs = "a bot token and a numeric chatId"
		case "webhook", "ntfy":
			if validURL(ch.URL) {
				continue
			}
			needs = "an HTTP or HTTPS url without a user or fragment"
		case "email":
			_, from := mail.ParseAddress(c.SMTP.From)
			_, to := mail.ParseAddress(ch.To)
			if from == nil && to == nil && c.SMTP.Enabled() && c.SMTP.Port > 0 && (c.SMTP.TLS == "starttls" || c.SMTP.TLS == "tls" || c.SMTP.TLS == "none") {
				continue
			}
			needs = "an address in to, and smtp with host, port, from, and tls of starttls, tls or none"
		default:
			needs = "a kind of pushover, telegram, ntfy, webhook or email"
		}
		return fmt.Errorf("channel %d (%s) needs %s", i+1, ch.Kind, needs)
	}
	return nil
}
