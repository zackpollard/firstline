package statuspage

import (
	"context"
	"encoding/xml"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

const (
	rssName    = "feed.rss"
	atomName   = "feed.atom"
	feedLength = 50
)

// feedItem is one piece of news: an update, or the announcement of a maintenance window.
type feedItem struct {
	Title   string
	Link    string // also its identity, so it never changes
	At      time.Time
	Changed time.Time
	HTML    string
}

// news lists what happened lately, newest first.
func (s *Service) news(ctx context.Context, b base) ([]feedItem, error) {
	// Each of these has at least one item, so this many incidents always fill the feed.
	incidents, err := s.Store.LatestPublicIncidents(ctx, feedLength)
	if err != nil {
		return nil, err
	}
	incidentViews, err := s.incidentsWithUpdates(ctx, b, incidents)
	if err != nil {
		return nil, err
	}
	windows, err := s.Store.PublicMaintenances(ctx)
	if err != nil {
		return nil, err
	}
	windowViews, err := s.maintenanceWithUpdates(ctx, b, windows)
	if err != nil {
		return nil, err
	}

	var items []feedItem
	add := func(page, title string, updates []updateView) {
		for _, u := range updates {
			item := feedItem{
				Title: u.Word + ": " + title, Link: s.absolute(page) + "#" + u.ID,
				At: u.At.time(), Changed: u.At.time(), HTML: string(u.Body),
			}
			if u.Edited != nil {
				item.Changed = u.Edited.time()
			}
			items = append(items, item)
		}
	}
	for _, v := range incidentViews {
		add(v.Page, v.Title, v.Updates)
	}
	for i, v := range windowViews {
		add(v.Page, v.Title, v.Updates)
		items = append(items, feedItem{
			Title: maintenanceWords[domain.MaintenanceScheduled] + ": " + v.Title, Link: s.absolute(v.Page),
			// In whole seconds like the updates, which then stay ahead when work starts at once.
			At: windows[i].CreatedAt.Truncate(time.Second), Changed: windows[i].UpdatedAt, HTML: "<p>" + v.Window + "</p>" + string(v.Description),
		})
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].At.After(items[j].At) })
	return items[:min(len(items), feedLength)], nil
}

// absolute addresses the page readers use, for use away from it.
func (s *Service) absolute(page string) string {
	base := s.BaseURL
	if s.PublishedURL != nil {
		base = s.PublishedURL
	}
	return strings.TrimRight(base.String(), "/") + "/" + page
}

func (m moment) time() time.Time {
	t, _ := time.Parse(time.RFC3339, m.ISO) // written by base.moment
	return t
}

type rssFeed struct {
	XMLName xml.Name   `xml:"rss"`
	Version string     `xml:"version,attr"`
	Atom    string     `xml:"xmlns:atom,attr"`
	Channel rssChannel `xml:"channel"`
}

type rssChannel struct {
	Built       string    `xml:"lastBuildDate,omitempty"`
	Title       string    `xml:"title"`
	Link        string    `xml:"link"`
	Self        atomLink  `xml:"atom:link"`
	Description string    `xml:"description"`
	Language    string    `xml:"language"`
	Items       []rssItem `xml:"item"`
}

type rssItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	GUID        string `xml:"guid"`
	Published   string `xml:"pubDate"`
	Description string `xml:"description,omitempty"`
}

func (s *Service) rssContent(ctx context.Context, b base) (content, error) {
	items, err := s.news(ctx, b)
	if err != nil {
		return content{}, err
	}
	feed := rssFeed{Version: "2.0", Atom: atomNamespace, Channel: rssChannel{
		Title: b.site.Title, Link: s.absolute(""), Description: feedDescription(b.site), Language: "en",
		Self: atomLink{Rel: "self", Type: "application/rss+xml", Href: s.absolute(rssName)},
	}}
	if b.static {
		feed.Channel.Built = b.now.UTC().Format(http.TimeFormat)
	}
	for _, i := range items {
		feed.Channel.Items = append(feed.Channel.Items, rssItem{
			Title: i.Title, Link: i.Link, GUID: i.Link, Published: i.At.UTC().Format(http.TimeFormat), Description: i.HTML,
		})
	}
	return xmlContent("application/rss+xml; charset=utf-8", feed)
}

func feedDescription(s site) string {
	if s.Description != "" {
		return s.Description
	}
	return "Incidents and maintenance from " + s.Title
}

const atomNamespace = "http://www.w3.org/2005/Atom"

type atomFeed struct {
	XMLName  xml.Name    `xml:"http://www.w3.org/2005/Atom feed"`
	Title    string      `xml:"title"`
	Subtitle string      `xml:"subtitle,omitempty"`
	ID       string      `xml:"id"`
	Links    []atomLink  `xml:"link"`
	Updated  string      `xml:"updated"`
	Author   string      `xml:"author>name"`
	Entries  []atomEntry `xml:"entry"`
}

type atomLink struct {
	Rel  string `xml:"rel,attr,omitempty"`
	Type string `xml:"type,attr,omitempty"`
	Href string `xml:"href,attr"`
}

type atomEntry struct {
	Title     string    `xml:"title"`
	ID        string    `xml:"id"`
	Link      atomLink  `xml:"link"`
	Published string    `xml:"published"`
	Updated   string    `xml:"updated"`
	Content   *atomText `xml:"content,omitempty"`
}

type atomText struct {
	Type string `xml:"type,attr"`
	Text string `xml:",chardata"`
}

func (s *Service) atomContent(ctx context.Context, b base) (content, error) {
	items, err := s.news(ctx, b)
	if err != nil {
		return content{}, err
	}
	feed := atomFeed{
		Title: b.site.Title, Subtitle: b.site.Description, ID: s.absolute(""), Author: b.site.Title,
		Links: []atomLink{{Rel: "self", Type: "application/atom+xml", Href: s.absolute(atomName)}, {Rel: "alternate", Type: "text/html", Href: s.absolute("")}},
	}
	changed := time.Unix(0, 0)
	for _, i := range items {
		e := atomEntry{
			Title: i.Title, ID: i.Link, Link: atomLink{Rel: "alternate", Type: "text/html", Href: i.Link},
			Published: i.At.UTC().Format(time.RFC3339), Updated: i.Changed.UTC().Format(time.RFC3339),
		}
		if i.HTML != "" {
			e.Content = &atomText{Type: "html", Text: i.HTML}
		}
		if i.Changed.After(changed) {
			changed = i.Changed
		}
		feed.Entries = append(feed.Entries, e)
	}
	if b.static {
		changed = b.now
	}
	feed.Updated = changed.UTC().Format(time.RFC3339)
	return xmlContent("application/atom+xml; charset=utf-8", feed)
}

func xmlContent(media string, feed any) (content, error) {
	body, err := xml.Marshal(feed)
	if err != nil {
		return content{}, err
	}
	return fixed(media, append([]byte(xml.Header), body...)), nil
}
