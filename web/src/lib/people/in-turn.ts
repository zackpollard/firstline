/**
 * Changes to a list that's saved as a whole, one after another. Each starts from the newest copy on
 * the server, so quick clicks and other people's edits don't undo each other.
 *
 *     const rules = inTurn({ load: latestRules, save: putRules });
 *     await rules.change((list) => list.filter((rule) => rule.id !== id));
 */
export function inTurn<T>({ load, save }: { load: () => Promise<T[]>; save: (list: T[]) => Promise<unknown> }) {
	let last: Promise<unknown> = Promise.resolve();
	return {
		/** `edit` may throw to refuse, when what it was about is gone. Resolves once it's saved. */
		change(edit: (list: T[]) => T[]): Promise<void> {
			const next = last.then(async () => {
				await save(edit(await load()));
			});
			last = next.catch(() => {});
			return next;
		}
	};
}
