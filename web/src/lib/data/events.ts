/** Event types from internal/core/events.go. A test keeps the two lists the same. */
export const eventTypes = [
	'incident.opened',
	'incident.updated',
	'incident.merged',
	'incident.resolved',
	'incident.reopened',
	'timeline.appended',
	'update.posted',
	'component.status',
	'components.changed',
	'check.changed',
	'maintenance.changed',
	'page.changed',
	'run.changed',
	'message.added',
	'toolcall.changed',
	'question.changed',
	'runner.changed',
	'runner.call',
	'runner.result',
	'memory.changed',
	'settings.changed'
] as const;

export type EventType = (typeof eventTypes)[number];

/** An event type, or every type in a family: `incident.*`. */
export type EventPattern = EventType | `${EventType extends `${infer Family}.${string}` ? Family : never}.*`;

export interface LiveEvent {
	seq: number;
	type: EventType;
	incidentId?: string;
	objectId?: string;
	data?: unknown;
}

export function matches(event: LiveEvent, patterns: readonly EventPattern[]): boolean {
	return patterns.some((p) => (p.endsWith('.*') ? event.type.startsWith(p.slice(0, -1)) : event.type === p));
}
