package domain

type Repository struct {
	GitHubApp     bool            `json:"githubApp,omitempty"`
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	URL           string          `json:"url"`
	Branch        string          `json:"branch"`
	Description   string          `json:"description"`
	Hidden        []string        `json:"hidden"`
	Public        bool            `json:"public"` // no credential, because it needs none
	Managed       bool            `json:"managed"`
	Changes       *ChangeSettings `json:"changes,omitempty"`
	TokenEnc      string          `json:"-"`
	CredentialEnc string          `json:"-"`
}

func (v Repository) UsesGitHubApp() bool {
	return v.GitHubApp || v.Changes != nil && v.Changes.GitHubApp
}

type ChangeSettings struct {
	GitHubApp bool     `json:"githubApp,omitempty"`
	Branch    string   `json:"branch"`
	Workflow  string   `json:"workflow"`
	Paths     []string `json:"paths"`
}

// RepositoryChange is safe for the incident room. Only the API fills Diff.
type RepositoryChange struct {
	ID         string   `json:"id"`
	Repository string   `json:"repository"`
	Title      string   `json:"title"`
	Reason     string   `json:"reason"`
	Checks     string   `json:"checks"`
	Files      []string `json:"files"`
	State      string   `json:"state" enum:"waiting,starting,running,merged,refused,failed,unknown,withdrawn"`
	Sentence   string   `json:"sentence"`
	Warning    string   `json:"warning,omitempty" doc:"What to know before approving, such as that this changes which version runs"`
	ApprovedBy string   `json:"approvedBy,omitempty"`
	RunURL     string   `json:"runUrl,omitempty"`
	PullURL    string   `json:"pullUrl,omitempty"`
	Commit     string   `json:"commit,omitempty"`
	Diff       string   `json:"diff,omitempty" doc:"Exact Git patch. Only returned to signed-in admins."`
}

// ChangePatch is sealed as a unit, including the file images needed for undo.
type ChangePatch struct {
	Version, Diff, Edits string
	Address, Branch      string // where it goes, and so where an undo may go
	Undo                 string // the merged change that this one exactly reverses
	Files                map[string]ChangeFile
}
type ChangeFile struct {
	Before, After string
	Mode          uint32
}
