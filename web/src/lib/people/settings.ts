import { api, ApiError, call, sameSession, signedOutFirst, type Settings } from '#lib/api/index.ts';
import { shared } from '#lib/data/index.ts';
import { spokenDuration } from '#lib/format.ts';
import { session } from '#lib/session.svelte.ts';
import { confirm, invalid, type Confirmation } from '#lib/ui/index.ts';

export type SettingsSection = Exclude<keyof Settings, 'managed'>;
/** What to change in a section. An emptied number field is null, and isn't saved. */
type Changes<S extends SettingsSection> = { [K in keyof Settings[S]]?: Settings[S][K] | null };

let last: Promise<unknown> = Promise.resolve();

/**
 * Saves part of one section and leaves the rest as it is. The server only takes a section as a whole, and what's
 * missing goes back to its default. So this reads what's there now and sends all of it back with the changes in
 * it. Pass only what someone changed: anything else undoes what others did since the page was loaded.
 *
 * Saves wait for each other, or the second of two quick ones would start from before the first. Those still waiting
 * when someone signs out aren't sent.
 */
export function saveSettings<S extends SettingsSection>(
	section: S,
	changes: Changes<S> | ((now: Settings[S]) => Changes<S>)
): Promise<void> {
	const stillSignedIn = sameSession();
	const saved = last.then(async () => {
		if (!stillSignedIn()) throw signedOutFirst();
		const now = (await call(api.GET('/api/v1/settings')))[section];
		const next = typeof changes === 'function' ? changes(now) : changes;
		refuseEmpty(next);
		if (!stillSignedIn()) throw signedOutFirst();
		const all = await call(api.PUT('/api/v1/settings/{section}', { params: { path: { section } }, body: { ...now, ...next } }));
		if (stillSignedIn()) shared.settings.set(all);
	});
	last = saved.catch(() => {});
	return saved;
}

/** The server takes an empty number for "the default", which nobody asked for. */
function refuseEmpty(changes: object) {
	const empty = Object.entries(changes).find(([, value]) => value === null)?.[0];
	if (empty) throw invalid(empty, 'Fill this in.');
}

/** Stops a save that someone has to agree to first. Nothing has been sent by then. */
class Unasked extends Error {
	constructor(readonly question: Confirmation) {
		super(question.title);
	}
}

/**
 * Like `saveSettings`, for changes that some people would rather not make once they know what follows. `ask` gets the
 * section as the server has it just before it's replaced, not as the page shows it, and returns what to ask, if
 * anything. If the answer would be about something else by the time it's given, it asks again. Resolves to whether it
 * was saved.
 */
export async function saveOnceAgreed<S extends SettingsSection>(
	section: S,
	changes: Changes<S>,
	ask: (now: Settings[S]) => Confirmation | undefined
): Promise<boolean> {
	refuseEmpty(changes);
	let agreed = '';
	/** Returns the question that's in the way, if there is one. */
	const attempt = async () => {
		try {
			await saveSettings(section, (now) => {
				const question = ask(now);
				if (question && JSON.stringify(question) !== agreed) throw new Unasked(question);
				return changes;
			});
			return undefined;
		} catch (error) {
			if (error instanceof Unasked) return error.question;
			throw error;
		}
	};
	let open = await attempt();
	while (open) {
		const question = open;
		agreed = JSON.stringify(question);
		const yes = await confirm({ ...question, run: async () => (open = await attempt()) });
		if (!yes) return false;
	}
	return true;
}

/**
 * A list as someone left it, with what others did to it meanwhile: what they added stays, what they took out stays out.
 * `was` is the list this person started from.
 */
export function mergedList(now: readonly string[], was: readonly string[], mine: readonly string[]): string[] {
	const removed = was.filter((item) => !mine.includes(item));
	const added = mine.filter((item) => !was.includes(item) && !now.includes(item));
	return [...now.filter((item) => !removed.includes(item)), ...added];
}

/** Whether config files own a section, so nobody can change it here. */
export const fromFiles = (section: SettingsSection): boolean => shared.settings.data?.managed[section] === true;

/** Why a settings form can't be used, for the `blocked` of a `Form`. */
export const cantSave = (section: SettingsSection): string | false =>
	fromFiles(section) ? 'This comes from your config files' : adminsOnly();

/** Why someone who isn't an admin can't do something. */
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
