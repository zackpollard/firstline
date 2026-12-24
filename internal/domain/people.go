package domain

import "time"

type Role string

const (
	RoleViewer    Role = "viewer"
	RoleResponder Role = "responder"
	RoleAdmin     Role = "admin"
)

var roleRank = map[Role]int{RoleViewer: 1, RoleResponder: 2, RoleAdmin: 3}

func (r Role) Valid() bool { return roleRank[r] > 0 }

// Can reports whether r includes everything other may do.
func (r Role) Can(other Role) bool { return roleRank[r] >= roleRank[other] }

// HoursWindow is a weekly stretch of working time in the user's time zone.
// End "24:00" means midnight. A window whose end is not after its start runs into the next day.
type HoursWindow struct {
	Days  []int  `json:"days" doc:"0 is Sunday"`
	Start string `json:"start" example:"09:00"`
	End   string `json:"end" example:"22:00"`
}

// ManagedFields records which optional profile fields the file supplies.
type ManagedFields struct {
	Name     bool `json:"name"`
	Timezone bool `json:"timezone"`
	Hours    bool `json:"hours"`
}

type User struct {
	ID            string        `json:"id"`
	Email         string        `json:"email"`
	Name          string        `json:"name"`
	Role          Role          `json:"role" enum:"viewer,responder,admin"`
	PasswordHash  string        `json:"-"`
	OIDCSubject   *string       `json:"-"`
	HasPassword   bool          `json:"hasPassword"`
	SSOLinked     bool          `json:"ssoLinked"`
	RoleFromSSO   bool          `json:"roleFromSso" doc:"The role follows the sign-on provider until someone changes it here"`
	Timezone      string        `json:"timezone"`
	Hours         []HoursWindow `json:"hours" doc:"Empty means always available"`
	Disabled      bool          `json:"disabled"`
	Managed       bool          `json:"managed"`
	ManagedFields ManagedFields `json:"managedFields"`
	CreatedAt     time.Time     `json:"createdAt"`
	UpdatedAt     time.Time     `json:"updatedAt"`
	LastLoginAt   *time.Time    `json:"lastLoginAt"`
}

// SessionMax is how long a sign-in lasts at most, however often it's used.
const SessionMax = 90 * 24 * time.Hour

type Session struct {
	Current    bool      `json:"current"`
	ID         string    `json:"id"`
	TokenHash  string    `json:"-"`
	UserID     string    `json:"userId"`
	UserAgent  string    `json:"userAgent"`
	CreatedAt  time.Time `json:"createdAt"`
	LastSeenAt time.Time `json:"lastSeenAt"`
	ExpiresAt  time.Time `json:"expiresAt"`
	// WarnedAt is when the person last heard that it's about to end.
	WarnedAt *time.Time `json:"-"`
}

// TokenScope limits what an API token can do.
type TokenScope string

const (
	ScopeRead    TokenScope = "read"
	ScopeChanges TokenScope = "changes" // record deploys and other changes
	ScopeAgent   TokenScope = "agent"   // use /mcp
	ScopeAdmin   TokenScope = "admin"
)

func (s TokenScope) Valid() bool {
	return s == ScopeRead || s == ScopeChanges || s == ScopeAgent || s == ScopeAdmin
}

type APIToken struct {
	Blocked    string     `json:"blocked,omitempty" doc:"Why this token cannot be used"`
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	TokenHash  string     `json:"-"`
	Hint       string     `json:"hint"`
	Scope      TokenScope `json:"scope" enum:"read,changes,agent,admin"`
	CreatedBy  *string    `json:"createdBy"`
	CreatedAt  time.Time  `json:"createdAt"`
	ExpiresAt  *time.Time `json:"expiresAt"`
	LastUsedAt *time.Time `json:"lastUsedAt"`
}
