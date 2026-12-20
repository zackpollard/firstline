import type { Incident } from '#lib/api/index.ts';
import { clockTime, duration, shortDate } from '#lib/format.ts';
import { word } from '#lib/words.ts';
import { reference, type StoryItem } from './story.ts';

/** Only the turns an incident took. A postmortem isn't a log. */
const turns = new Set(['opened', 'reopened', 'status', 'resolved']);

/** A first draft from what's known already: when things turned, and headings for what only people know. */
export function outline(incident: Incident, story: readonly StoryItem[]): string {
	const lines = story.flatMap((item) => {
		const time = clockTime(item.at);
		if (item.kind === 'event' && turns.has(item.entry.kind)) {
			const to = reference(item.entry, 'to');
			const status = item.entry.kind === 'status' && to in statuses ? statuses[to as keyof typeof statuses] : undefined;
			return [`- ${time} ${status ?? item.entry.title}`];
		}
		// Anything that changed something outside Firstline is worth a line. What only looked isn't.
		if (item.kind === 'call' && item.call.status === 'succeeded' && !['read', 'platform'].includes(item.call.class))
			return [`- ${time} Ran \`${item.call.tool}\``];
		return [];
	});
	const lasted = incident.resolvedAt ? Date.parse(incident.resolvedAt) - Date.parse(incident.activeSince) : undefined;
	const when = `It started on ${shortDate(incident.activeSince)} at ${clockTime(incident.activeSince)}${lasted === undefined ? '' : ` and lasted ${duration(lasted)}`}.`;
	const happened = [incident.summary.trim(), when].filter(Boolean).join(' ');
	return `## What happened\n\n${happened}\n\n## Timeline\n\n${lines.join('\n')}\n\n## Why it happened\n\n\n\n## What we change\n\n- `;
}

const statuses = {
	investigating: word('incidentStatus', 'investigating').label,
	identified: 'The cause was found',
	monitoring: 'It looked fixed'
};
