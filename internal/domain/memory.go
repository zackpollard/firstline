package domain

import "time"

type Contradiction struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Incoming  bool   `json:"incoming"`
	Confirmed bool   `json:"-"`
}

type Memory struct {
	ID             string          `json:"id"`
	Title          string          `json:"title"`
	Body           string          `json:"body"`
	Kind           string          `json:"kind" enum:"fact,cause,fix,caution"`
	Components     []string        `json:"components"`
	Status         string          `json:"status" enum:"unconfirmed,confirmed,retired"`
	Author         Actor           `json:"author"`
	AuthorName     string          `json:"authorName"`
	IncidentID     *string         `json:"incidentId"`
	ConfirmedBy    *Actor          `json:"confirmedBy"`
	ConfirmedAt    *time.Time      `json:"confirmedAt"`
	WrittenAt      time.Time       `json:"writtenAt"`
	CreatedAt      time.Time       `json:"createdAt"`
	UpdatedAt      time.Time       `json:"updatedAt"`
	LastUsedAt     *time.Time      `json:"lastUsedAt"`
	UseCount       int64           `json:"useCount"`
	Version        int64           `json:"version"`
	Contradictions []Contradiction `json:"contradictions,omitempty" doc:"Active memories this one contradicts, or that contradict it when incoming is true."`
}

type MemoryTarget struct {
	TargetID string `json:"targetId" doc:"ID of a memory, incident or runbook"`
	Relation string `json:"relation" enum:"relates_to,explains,fixed_by,contradicts,supersedes"`
}

// NewMemoryLink is a link to add.
type NewMemoryLink struct {
	MemoryTarget
	Version int64 `json:"version,omitempty" minimum:"1" doc:"With supersedes: the version you read of the memory this retires. Tokens have to give it"`
}

type MemoryLink struct {
	FromID string `json:"fromId"`
	MemoryTarget
}

type MemoryEdit struct {
	Version     int64           `json:"version" minimum:"1"`
	Title       *string         `json:"title,omitempty" minLength:"1" maxLength:"200"`
	Body        *string         `json:"body,omitempty" minLength:"1" maxLength:"4000"`
	Kind        *string         `json:"kind,omitempty" enum:"fact,cause,fix,caution"`
	Components  *[]string       `json:"components,omitempty" maxItems:"50"`
	AddLinks    []NewMemoryLink `json:"addLinks,omitempty"`
	RemoveLinks []MemoryTarget  `json:"removeLinks,omitempty"`
	Retire      bool            `json:"retire,omitempty"`
}
