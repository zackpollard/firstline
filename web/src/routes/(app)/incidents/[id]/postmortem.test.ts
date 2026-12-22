import { expect, it } from 'vitest';
import type { Incident } from '#lib/api/index.ts';
import { outline } from './postmortem.ts';
import type { StoryItem } from './story.ts';

const incident = {
	summary: 'A disk filled up.',
	openedAt: '2026-12-20T03:00:00Z',
	activeSince: '2026-12-20T03:15:00Z', // it came back once
	resolvedAt: '2026-12-20T03:20:00Z'
} as Incident;
const event = (kind: string, title: string, data: object = {}) =>
	({ kind: 'event', id: title, at: '2026-12-20T03:00:00Z', entry: { kind, title, data } }) as unknown as StoryItem;
const call = (tool: string, cls: string, status = 'succeeded') =>
	({ kind: 'call', id: tool, at: '2026-12-20T03:10:00Z', call: { tool, class: cls, status } }) as unknown as StoryItem;

it('keeps the turns and the actions that changed something', () => {
	const text = outline(incident, [
		event('opened', 'Opened: Photos is down'),
		event('alert', 'A check failed'),
		event('status', 'Status changed from investigating to identified', { to: 'identified' }),
		call('docker_logs', 'read'),
		call('docker_restart', 'operate'),
		call('compose_up', 'write', 'failed'),
		event('resolved', 'Incident resolved')
	]);
	expect(text).toMatch(/^## What happened\n\nA disk filled up\. It started on .+ and lasted 20m\.\n\n## Timeline/);
	expect(text.match(/^- .+$/gm)?.map((line) => line.replace(/^- \S+( [AP]M)? /, ''))).toEqual([
		'Opened: Photos is down',
		'The cause was found',
		'Ran `docker_restart`',
		'Incident resolved'
	]);
	expect(text).toMatch(/## Why it happened\n\n\n\n## What we change/);
});
