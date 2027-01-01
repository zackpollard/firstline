package watchdog

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/mail"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/goccy/go-yaml"

	"github.com/zackpollard/firstline/internal/config"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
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
	Actions     []action      `yaml:"actions"`
	SMTP        config.SMTP   `yaml:"smtp"`

	// skipped says which channels this version can't use, and which actions can't start here.
	skipped []error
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
		if err := read(*file, &cfg); err != nil {
			return cfg, err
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
		if err := cfg.fromVariables(env, lookup); err != nil {
			return cfg, err
		}
		if path := env("ACTIONS"); path != "" {
			if err := read(path, &cfg.Actions); err != nil {
				return cfg, err
			}
		}
	}
	return cfg, cfg.validate()
}

func read(path string, into any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := yaml.UnmarshalWithOptions(b, into, yaml.Strict()); err != nil {
		// The whole error quotes the file, which holds credentials.
		if e, ok := errors.AsType[yaml.Error](err); ok && e.GetToken() != nil {
			return fmt.Errorf("%s, line %d: %s", path, e.GetToken().Position.Line, e.GetMessage())
		}
		return fmt.Errorf("a duration in %s isn't written like 90s or 5m", path)
	}
	return nil
}

// fromVariables adds a channel of each kind whose first variable is set.
func (c *settings) fromVariables(env func(string) string, lookup func(string) (string, bool)) error {
	kinds := channels.Providers.List()
	slices.SortStableFunc(kinds, func(a, b integration.Entry[channels.Definition]) int {
		return cmp.Compare(a.Provider.Watch.Order, b.Provider.Watch.Order)
	})
	for _, e := range kinds {
		variables := e.Provider.Watch.Env
		if len(variables) == 0 || env(variables[0].Name) == "" {
			continue
		}
		var ch channels.WatchConfig
		for _, v := range variables {
			*v.Into(&ch) = env(v.Name)
		}
		if e.Has("smtp") {
			server, err := config.Load(func(k string) (string, bool) {
				if strings.HasPrefix(k, "FIRSTLINE_SMTP_") {
					return lookup(k)
				}
				return "", false
			})
			if err != nil {
				return err
			}
			c.SMTP = server.SMTP
		}
		c.Channels = append(c.Channels, channel{Kind: e.Kind, URL: ch.URL, Token: ch.Token, User: ch.User, ChatID: ch.ChatID, To: ch.To})
	}
	return nil
}

func validURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Hostname() != "" && u.User == nil && u.Fragment == "" && (u.Scheme == "https" || u.Scheme == "http")
}

func (c *settings) validate() error {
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
	var known []channel
	for i, ch := range c.Channels {
		if _, ok := channels.Providers.Lookup(ch.Kind); !ok && ch.Kind != "" {
			c.skipped = append(c.skipped, fmt.Errorf("channel %d: %w", i+1, &domain.UnknownKindError{Field: "kind", What: "paging channel", Kind: ch.Kind}))
			continue
		}
		known = append(known, ch)
		check := ch.adapter().Check
		if check == nil {
			return fmt.Errorf("channel %d (%s) needs a supported watchdog channel", i+1, ch.Kind)
		}
		cfg := ch.config()
		_, from := mail.ParseAddress(c.SMTP.From)
		cfg.SMTPReady = from == nil && c.SMTP.Enabled() && c.SMTP.Port > 0 && (c.SMTP.TLS == "starttls" || c.SMTP.TLS == "tls" || c.SMTP.TLS == "none")
		needs := check(cfg)
		if needs == "" {
			continue
		}
		return fmt.Errorf("channel %d (%s) needs %s", i+1, ch.Kind, needs)
	}
	// The others still work, but a watchdog that can't tell anyone is no use.
	if len(known) == 0 {
		return errors.Join(c.skipped...)
	}
	c.Channels = known
	return c.checkActions()
}
