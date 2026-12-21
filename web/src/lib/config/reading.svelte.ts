import { untrack } from 'svelte';
import { ApiError, type Memory } from '#lib/api/index.ts';
import { visible } from '#lib/format.ts';
import { sameText } from './memory.ts';

/**
 * What a memory said when someone began to read it. A live update can put other text in its place, and what they
 * confirm or retire after that would be something they never read.
 */
export class Reading {
	#now: () => Memory;
	#read = $state.raw() as Memory;

	constructor(now: () => Memory) {
		this.#now = now;
		this.#read = untrack(now);
	}

	get changed(): boolean {
		return !sameText(this.#now(), this.#read);
	}

	/** The memory to act on. Refuses once after a change, and from then on takes the new text as read. */
	take(): Memory {
		const now = this.#now();
		if (!this.changed) return now;
		this.#read = now;
		throw new ApiError(409, `“${visible(now.title)}” changed while you were reading. Read it again first.`);
	}
}
