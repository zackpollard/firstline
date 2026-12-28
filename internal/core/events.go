// Package core holds the interfaces Firstline's services use to call each other.
package core

// Event types published to the outbox. Live updates and wake-ups key on these.
const (
	EventIncidentOpened    = "incident.opened"
	EventIncidentUpdated   = "incident.updated"
	EventIncidentMerged    = "incident.merged"
	EventIncidentResolved  = "incident.resolved"
	EventIncidentReopened  = "incident.reopened"
	EventTimelineAppended  = "timeline.appended"
	EventUpdatePosted      = "update.posted"
	EventComponentStatus   = "component.status"
	EventComponentsChanged = "components.changed"
	EventCheckChanged      = "check.changed"
	EventMaintenance       = "maintenance.changed"
	EventPageChanged       = "page.changed"
	EventRunChanged        = "run.changed"
	EventMessage           = "message.added"
	EventToolCallChanged   = "toolcall.changed"
	EventQuestionChanged   = "question.changed"
	EventRunnerChanged     = "runner.changed"
	EventRunnerCall        = "runner.call"
	EventRunnerResult      = "runner.result"
	EventMemoryChanged     = "memory.changed"
	EventSettingsChanged   = "settings.changed"
)
