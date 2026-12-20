import type { Incident } from '#lib/api/index.ts';

/** Resolved incidents loaded so far, for one set of filters. */
export interface Pages {
	/** The filters they were loaded with. */
	key: string;
	rows: Incident[];
	/** There are no older ones. */
	all: boolean;
}

/**
 * Takes in another page. Rows stay when the first page moves on without them, because older pages are
 * asked for by number and would never bring them back.
 */
export function withPage(pages: Pages, key: string, page: readonly Incident[], size: number): Pages {
	const all = page.length < size;
	if (key !== pages.key) return { key, rows: [...page], all };
	const newest = new Map([...pages.rows, ...page].map((incident) => [incident.id, incident]));
	return { key, rows: [...newest.values()].toSorted((a, b) => b.number - a.number), all: pages.all || all };
}
