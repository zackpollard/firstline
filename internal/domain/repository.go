package domain

type Repository struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	URL           string   `json:"url"`
	Branch        string   `json:"branch"`
	Description   string   `json:"description"`
	Hidden        []string `json:"hidden"`
	Public        bool     `json:"public"` // no credential, because it needs none
	Managed       bool     `json:"managed"`
	CredentialEnc string   `json:"-"`
}
