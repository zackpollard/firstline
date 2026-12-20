/** What any of this needs of a component. */
export interface Linked {
	id: string;
	dependsOn: readonly string[];
}

/** `needs` goes towards what something depends on, `breaks` towards what goes down with it. */
export type Direction = 'needs' | 'breaks';

/** What each component is directly linked to, in the order of the list. IDs that don't exist are left out. */
export function linksOf<T extends Linked>(components: readonly T[], direction: Direction): Map<string, T[]> {
	const links = new Map<string, T[]>(components.map((c) => [c.id, []]));
	if (direction === 'breaks') {
		for (const c of components) for (const id of new Set(c.dependsOn)) links.get(id)?.push(c);
	} else {
		for (const c of components)
			links.set(
				c.id,
				components.filter((other) => c.dependsOn.includes(other.id))
			);
	}
	return links;
}

/** Everything reached from `id`, nearest first, without itself. */
export function reach<T extends Linked>(components: readonly T[], id: string, direction: Direction): T[] {
	return follow(linksOf(components, direction), [id]);
}

/** The same from several at once, without any of them. */
export function reachOfAll<T extends Linked>(components: readonly T[], ids: readonly string[], direction: Direction): T[] {
	return follow(linksOf(components, direction), ids);
}

function follow<T extends Linked>(links: Map<string, T[]>, from: readonly string[]): T[] {
	const seen = new Set(from);
	const found: T[] = [];
	const queue = [...from];
	for (let id = queue.shift(); id !== undefined; id = queue.shift()) {
		for (const next of links.get(id) ?? []) {
			if (seen.has(next.id)) continue;
			seen.add(next.id);
			found.push(next);
			queue.push(next.id);
		}
	}
	return found;
}

export interface Branch<T> {
	component: T;
	children: Branch<T>[];
	/** What else it directly needs, besides the component it's listed under. Only when going down. */
	also: T[];
	/** Its own branches are already listed further up, so they're left out here. */
	repeated: boolean;
}

/** What hangs off `id`, as an indented list. Anything reachable two ways shows up twice, but opens up only once. */
export function branches<T extends Linked>(components: readonly T[], id: string, direction: Direction): Branch<T>[] {
	const links = linksOf(components, direction);
	const needs = direction === 'breaks' ? linksOf(components, 'needs') : undefined;
	const opened = new Set([id]);
	const grow = (from: string, path: ReadonlySet<string>): Branch<T>[] =>
		(links.get(from) ?? [])
			.filter((c) => !path.has(c.id))
			.map((component) => {
				const repeated = opened.has(component.id) && !!links.get(component.id)?.length;
				opened.add(component.id);
				return {
					component,
					repeated,
					also: (needs?.get(component.id) ?? []).filter((c) => c.id !== from),
					children: repeated ? [] : grow(component.id, new Set([...path, component.id]))
				};
			});
	return grow(id, new Set([id]));
}

export interface Root<T> {
	component: T;
	/** How many others are reached from it, directly or not. */
	count: number;
	branches: Branch<T>[];
}

/**
 * Every component in one outline. Going down, it starts at what needs nothing else, with the one that
 * takes the most with it first. Going up, it starts at what nothing else needs.
 */
export function outline<T extends Linked>(components: readonly T[], direction: Direction): { roots: Root<T>[]; alone: T[] } {
	const links = linksOf(components, direction);
	const back = linksOf(components, direction === 'breaks' ? 'needs' : 'breaks');
	const has = (c: T, map: Map<string, T[]>) => !!map.get(c.id)?.length;
	const root = (component: T): Root<T> => ({
		component,
		count: follow(links, [component.id]).length,
		branches: branches(components, component.id, direction)
	});
	const roots = components
		.filter((c) => has(c, links) && !has(c, back))
		.map(root)
		.toSorted((a, b) => b.count - a.count);

	// The server refuses circles, but an outline that silently left some out would be worse than an odd one.
	const listed = new Set(
		follow(
			links,
			roots.map((r) => r.component.id)
		).map((c) => c.id)
	);
	for (const r of roots) listed.add(r.component.id);
	for (const c of components) {
		if (listed.has(c.id) || !has(c, links)) continue;
		const found = root(c);
		roots.push(found);
		for (const reached of [c, ...follow(links, [c.id])]) listed.add(reached.id);
	}
	return { roots, alone: components.filter((c) => !has(c, links) && !has(c, back)) };
}
