package domain

import (
	"regexp"
	"time"
)

// PluginID is the form of a plugin's ID. The kind of each provider that it brings starts with it.
var PluginID = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)

// Plugin is a file that somebody installed. What was agreed to is sealed, with the digest of the
// file, so nobody who can only write to the database can put another file in its place.
type Plugin struct {
	ID       string
	Version  string
	SHA256   string
	File     string
	GrantEnc string
	Origin   string // "upload", an address, or a file beside the config files
	// The one before the last update, for going back once.
	BeforeFile     string
	BeforeGrantEnc string
	Enabled        bool
	Managed        bool
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// InstalledPlugin is a Plugin in a list, which leaves out its files because they can be large.
type InstalledPlugin struct {
	ID        string
	SHA256    string
	GrantEnc  string
	Enabled   bool
	Managed   bool
	UpdatedAt time.Time
}

// PluginItem is something that was copied out of a plugin's file.
type PluginItem struct {
	PluginID     string
	Kind         string
	Name         string
	ItemID       string
	SHA256       string // what was copied. The item is somebody's own once it differs
	SourceSHA256 string // the item in the file that somebody last decided about
	Previous     string // the item before the last update, as JSON
}

// FromPlugin says where a copied item came from. Config files that take an item over end that.
type FromPlugin struct {
	Plugin string `json:"plugin,omitempty" doc:"The ID of the plugin it came from"`
	Paused bool   `json:"paused,omitempty" doc:"That plugin is switched off, and this with it"`
}
