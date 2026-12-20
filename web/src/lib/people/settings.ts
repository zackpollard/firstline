import { api, ApiError, call, type Settings } from '#lib/api/index.ts';
import { shared } from '#lib/data/index.ts';
import { spokenDuration } from '#lib/format.ts';
import { session } from '#lib/session.svelte.ts';

/** Saves part of one section. What's left out stays as it is on the server. */
export async function saveSettings<S extends keyof Settings>(section: S, changes: Partial<Settings[S]>): Promise<void> {
	shared.settings.set(await call(api.PUT('/api/v1/settings/{section}', { params: { path: { section } }, body: changes })));
}

/** Why a settings form can't be used, for the `blocked` of a `Form`. */
export const adminsOnly = () => (session.can('admin') ? false : 'Only an admin can change this');

/**
 * Puts the server's limits on lengths of time in the words of the form. It counts in seconds or
 * minutes, whatever unit someone picked, so "between 0 and 86400" would say nothing to them.
 */
export async function withSpokenLimits(secondsEach: number, save: () => Promise<void>): Promise<void> {
	try {
		await save();
	} catch (error) {
		if (!(error instanceof ApiError)) throw error;
		const spoken = (text: string) =>
			text.replace(/^This must be between (\d+) and (\d+)\.$/, (_, low: string, high: string) => {
				const most = spokenDuration(Number(high) * secondsEach);
				return Number(low)
					? `Choose between ${spokenDuration(Number(low) * secondsEach)} and ${most}.`
					: `Choose ${most} at most.`;
			});
		const fields = Object.fromEntries(Object.entries(error.fields).map(([name, text]) => [name, spoken(text)]));
		throw new ApiError(error.status, spoken(error.message), fields, { cause: error });
	}
}
