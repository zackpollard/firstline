import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { Alert } from './notification.ts';
import { put, settle } from './screen.ts';

const alert = (title: string, sentAt: string): Alert => ({
	title,
	body: '',
	url: '/app/incidents/9',
	ackUrl: `/ack/${title}`,
	sentAt,
	loud: true
});
const older = alert('Photos is down', '2026-12-24T03:00:00Z');
const newer = alert('Photos is still down', '2026-12-24T03:05:00Z');

/** A phone's screen that takes a moment for everything, as the real one does. */
function phone() {
	const shown = new Map<string, { title: string; data: unknown }>();
	const moment = () => new Promise((done) => setTimeout(done, 1));
	return {
		shown,
		titles: () => [...shown.values()].map((n) => n.title),
		getNotifications: async ({ tag }: { tag?: string } = {}) => {
			await moment();
			return (shown.has(tag!) ? [shown.get(tag!)!] : []) as unknown as Notification[];
		},
		showNotification: async (title: string, options?: NotificationOptions) => {
			await moment();
			shown.set(options!.tag!, { title, data: options!.data });
		}
	};
}

beforeEach(() => {
	const last = new Map<string, Promise<unknown>>();
	vi.stubGlobal('navigator', {
		locks: {
			request: (name: string, work: () => Promise<void>) => {
				const turn = (last.get(name) ?? Promise.resolve()).then(work);
				last.set(name, turn);
				return turn;
			}
		}
	});
});
afterEach(() => vi.unstubAllGlobals());

it('keeps the newer page when both arrive at once', async () => {
	const screen = phone();
	await Promise.all([put(screen, newer), put(screen, older)]);
	expect(screen.titles()).toEqual(['Photos is still down']);
});

it("doesn't put a failed press in the place of a page that came meanwhile", async () => {
	const screen = phone();
	await put(screen, newer);
	for (const does of ['again', 'show'] as const) await settle(screen, older, { does });
	expect(screen.titles()).toEqual(['Photos is still down']);
	screen.shown.clear();
	await settle(screen, older, { does: 'again' });
	expect(screen.titles()).toEqual(['Not acknowledged']);
	await put(screen, newer);
	await settle(screen, older, { does: 'acknowledged', text: 'Ada' });
	expect(screen.titles()).toEqual(['Acknowledged by Ada']);
});
