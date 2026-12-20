import { ApiError, ifMatch, sameSession, signedOutFirst, type Versioned } from '#lib/api/index.ts';
import type { Resource } from './resource.svelte.ts';

const NO_VERSION =
	"Something between this browser and Firstline removes the ETag header, so there's no telling whether someone else has changed the rules. Let that header through the proxy to save them here.";

/** Someone else saved the list first. By now it has been loaded again, and nothing of this change was saved. */
export class ListChanged extends ApiError {
	constructor(cause: unknown) {
		super(
			409,
			'Someone else changed the rules meanwhile, so nothing was saved. Look at them as they are now, then try again.',
			{},
			{ cause }
		);
	}
}

/**
 * Changes to a list of rules, which the server only takes as a whole. Each change says which version it was made
 * from, so it can't undo what somebody else has saved since: then it fails with `ListChanged`, and the list on the
 * page is the new one. Changes wait for each other, so quick clicks all count. Those still waiting when someone signs
 * out aren't sent.
 *
 *     const saved = ruleList(rules, (list, header) => versioned(api.PUT('…', { params: { header }, body: list })));
 *     await saved.change((list) => list.filter((rule) => rule.id !== id));
 */
export function ruleList<T, Sent>(
	rules: Resource<Versioned<T[]>>,
	put: (list: Sent[], header: { 'If-Match'?: string }) => Promise<Versioned<T[]>>
) {
	let last: Promise<unknown> = Promise.resolve();

	/** `edit` gets the list on the page, and may throw to refuse. `since` is the version it's based on, if not that one's. */
	function change(edit: (list: T[]) => Sent[], since?: string): Promise<Versioned<T[]>> {
		const stillSignedIn = sameSession();
		const next = last.then(async () => {
			if (!rules.data) await rules.refresh();
			if (!stillSignedIn()) throw signedOutFirst();
			if (!rules.data) throw rules.error ?? new ApiError(0, "The rules didn't load. Try again.");
			const version = since ?? rules.data.version;
			// Without a version the server replaces whatever is there, and nobody would notice what got lost.
			if (!version) throw new ApiError(0, NO_VERSION);
			const list = edit(rules.data.list);
			try {
				const saved = await put(list, ifMatch(version));
				rules.set(saved);
				return saved;
			} catch (error) {
				if (!(error instanceof ApiError) || error.status !== 409) throw error;
				await rules.refresh();
				// The server also refuses for other reasons, which it says itself.
				throw rules.data.version === version ? error : new ListChanged(error);
			}
		});
		last = next.catch(() => {});
		return next;
	}

	/**
	 * The same for something that stays open for a while, such as a form. It's based on the list as it is now,
	 * until the person has been told that there's a newer one.
	 */
	function begin() {
		let since = rules.data?.version;
		return async (edit: (list: T[]) => Sent[]) => {
			try {
				since = (await change(edit, since)).version;
			} catch (error) {
				if (error instanceof ListChanged) since = rules.data?.version;
				throw error;
			}
		};
	}

	return { change, begin };
}
