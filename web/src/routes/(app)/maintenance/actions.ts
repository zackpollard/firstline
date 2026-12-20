import { api, call, type Check, type Maintenance } from '#lib/api/index.ts';
import { shared } from '#lib/data/index.ts';
import { atTime, endIfStartedNow } from '#lib/config/schedule.ts';
import { listed } from '#lib/format.ts';
import { confirm, toast } from '#lib/ui/index.ts';

const at = (window: Maintenance) => ({ params: { path: { id: window.id } } });
const bodyOf = ({ title, description, componentIds, startsAt, endsAt, public: shown }: Maintenance) => ({
	...{ title, description, componentIds, startsAt, endsAt, public: shown }
});
const refresh = () => Promise.all([shared.overview.refresh(), shared.components.refresh()]);

/** These ask first, because people outside notice. They resolve to whether it happened. */
/** `held` are the checks that are failing now and kept quiet by this window. */
export async function finishNow(window: Maintenance, held: readonly Check[] = []) {
	return done(
		await confirm({
			title: `Finish ${window.title} now?`,
			effects: [
				'Alerts count again at once.',
				...(held.length
					? [
							`${listed(held.map((c) => c.name))} ${held.length === 1 ? 'is' : 'are'} still failing. Unless that stops, ${held.length === 1 ? 'it opens' : 'they open'} an incident soon after.`
						]
					: []),
				...(window.public ? ["Visitors see that it's complete."] : [])
			],
			action: 'Finish it',
			run: () => call(api.POST('/api/v1/maintenance/{id}/complete', at(window)))
		}),
		`${window.title} is finished.`
	);
}

export async function callOff(window: Maintenance) {
	return done(
		await confirm({
			title: `Call off ${window.title}?`,
			body: `It won't start${window.public ? ', and the status page says that it was cancelled' : ''}. You can plan it again later.`,
			action: 'Call it off',
			danger: true,
			run: () => call(api.POST('/api/v1/maintenance/{id}/cancel', at(window)))
		}),
		`${window.title} is called off.`
	);
}

/** Gives work that's under way more time. */
export async function extend(window: Maintenance, minutes: number) {
	const endsAt = new Date(Math.max(Date.parse(window.endsAt), Date.now()) + minutes * 60_000).toISOString();
	await call(api.PUT('/api/v1/maintenance/{id}', { ...at(window), body: { ...bodyOf(window), endsAt } }));
	toast.ok(`It now ends ${atTime(endsAt)}.`);
	await refresh();
}

async function done(happened: boolean, says: string) {
	if (!happened) return false;
	toast.ok(says);
	await refresh();
	return true;
}

/** Starts planned work before its time. Without an end it runs for as long as it was planned to. */
export async function startNow(window: Maintenance, end?: string) {
	// The server starts anything whose start has come, so moving both ends is enough. Only if its clock is
	// behind this one does it still have to be told.
	const now = Date.now();
	const startsAt = new Date(now).toISOString();
	const endsAt = end ?? endIfStartedNow(window, now).toISOString();
	const moved = await call(api.PUT('/api/v1/maintenance/{id}', { ...at(window), body: { ...bodyOf(window), startsAt, endsAt } }));
	if (moved.status === 'scheduled') await call(api.POST('/api/v1/maintenance/{id}/start', at(window)));
	toast.ok(`${window.title} has started. It ends ${atTime(endsAt)}.`);
	await refresh();
}
