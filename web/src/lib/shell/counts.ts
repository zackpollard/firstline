import { shared } from '#lib/data/index.ts';
import { plural } from '#lib/format.ts';
import type { NavItem } from './nav.ts';

/** The number beside an item in the navigation, and what it counts. Nothing when it's zero. */
export function navCount(id: NavItem['id']): { count: number; says: string } | undefined {
	if (id === 'memory') {
		const count = shared.memoryCount.data;
		return count ? { count, says: `${count} not confirmed yet` } : undefined;
	}
	const overview = shared.overview.data;
	if (id === 'incidents' && overview?.incidents.length) {
		return { count: overview.incidents.length, says: `${overview.incidents.length} open` };
	}
	if (id === 'signals' && overview?.unmapped) {
		return { count: overview.unmapped, says: `${plural(overview.unmapped, 'check')} without a component` };
	}
	return undefined;
}
