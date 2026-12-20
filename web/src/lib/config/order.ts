interface Placed {
	id: string;
	position: number;
}

/**
 * The positions to write after moving one item up or down among its neighbours. Items that end up where
 * they were aren't in it. Nothing at all when the item is already at that end.
 */
export function moved<T extends Placed>(list: readonly T[], id: string, by: -1 | 1): { item: T; position: number }[] {
	const from = list.findIndex((item) => item.id === id);
	const to = from + by;
	if (from === -1 || to < 0 || to >= list.length) return [];
	const next = [...list];
	[next[from], next[to]] = [next[to]!, next[from]!];
	// The places stay and the items swap. Two items in the same place, which is how they start, are spread out.
	let last = -Infinity;
	const places = list.map((item) => (last = Math.max(item.position, last + 1)));
	return next.flatMap((item, i) => (item.position === places[i] ? [] : [{ item, position: places[i]! }]));
}

/** The position after everything else. */
export function lastPosition(list: readonly Placed[]): number {
	return list.length ? Math.max(...list.map((item) => item.position)) + 1 : 0;
}
