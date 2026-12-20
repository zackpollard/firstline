package statuspage

import (
	"html/template"
	"strings"
)

// The public view model. Everything a visitor can see passes through these types,
// and they hold only plain values: no domain types, so nothing internal rides along.

// State words are those of component status, plus this one for pages with no status.
const stateNone = "none"

// moment is a time for people, and for the script that adds "4 minutes ago".
type moment struct {
	ISO  string
	Text string
}

// signalView is the coloured field at the top of every page.
type signalView struct {
	State    string
	Kicker   string
	Headline string
	Names    string // who is affected, when the headline only counts them
	Lead     string
	Updated  *moment
	More     string // page with the details
}

type frontView struct {
	Incidents   []incidentView
	Maintenance []maintenanceView
	Groups      []groupView
	Recent      []entryView
	HasUptime   bool
	DaysPerBar  int
}

// groupView is a named group, or the ungrouped components when Name is empty.
type groupView struct {
	Name       string
	Folds      bool
	Open       bool
	Summary    string
	Components []componentView
}

type componentView struct {
	ID          string
	Name        string
	Description string
	State       string
	Word        string
	Since       moment
	Uptime      *uptimeView
}

type uptimeView struct {
	Percent  *float64
	Days     int
	Caption  string
	Summary  string // what the bars show, for people who can't see them
	Width    int
	Bars     []barsView
	Problems []problemView
	Earlier  int // problem days left out of Problems
}

// BadDays counts the days worth asking about.
func (v uptimeView) BadDays() int { return len(v.Problems) + v.Earlier }

// barsView is an SVG path that draws all the bars of one state, or one bad bar with a label.
type barsView struct {
	State string
	Path  string
	Label string
}

type problemView struct {
	Date      string
	Text      string
	Incidents []incidentLink
}

type incidentLink struct {
	Number int64
	Page   string
}

type incidentView struct {
	Number     int64
	Page       string
	Title      string
	Status     string
	Word       string
	State      string
	Affects    []string
	Steps      []stepView
	Opened     moment
	Resolved   *moment
	Lasted     string
	Updates    []updateView
	Postmortem template.HTML

	hiddenImpact bool     // someone set an impact that no status on the page shows
	affecting    []string // IDs of the public components it affects now
}

// stepView is one stage between opening and resolving.
type stepView struct {
	Word    string
	Done    bool
	Current bool
}

type updateView struct {
	ID       string
	Status   string
	Word     string
	At       moment
	Edited   *moment
	Markdown string
	Body     template.HTML
}

type maintenanceView struct {
	ID          string
	Page        string
	Title       string
	Markdown    string
	Description template.HTML
	Status      string
	Word        string
	Window      string
	Starts      moment
	Ends        moment
	Affects     []string
	Updates     []updateView
}

type historyView struct {
	Entries []entryView
	Older   *monthLink
	Newer   *monthLink
}

// entryView is one line of the history: an incident or a maintenance window.
type entryView struct {
	Page   string
	Title  string
	State  string
	Word   string
	When   moment
	Lasted string
}

type monthLink struct {
	Page string
	Name string
}

// Others names everything affected, unless the title already does.
func (v incidentView) Others() string {
	if len(v.affecting) == 0 {
		return unlessNamed(v.Title, "Affected", v.Affects)
	}
	return unlessNamed(v.Title, "Affects", v.Affects)
}

func (v maintenanceView) Others() string { return unlessNamed(v.Title, "Affects", v.Affects) }

func unlessNamed(title, verb string, names []string) string {
	for _, name := range names {
		if !strings.Contains(title, name) {
			return verb + " " + strings.Join(names, ", ")
		}
	}
	return ""
}

// frontUpdates is how many updates an incident shows on the front page.
const frontUpdates = 5

// Newest returns the updates to show on the front page.
func (v incidentView) Newest() []updateView { return v.Updates[:min(len(v.Updates), frontUpdates)] }

// Earlier counts the updates that are only on the incident's own page.
func (v incidentView) Earlier() int { return len(v.Updates) - len(v.Newest()) }
