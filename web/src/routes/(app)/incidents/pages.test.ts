import { expect, it } from 'vitest';
import type { Incident } from '#lib/api/index.ts';
import { withPage, type Pages } from './pages.ts';

const rows = (...numbers: number[]) => numbers.map((number) => ({ id: `inc_${number}`, number, title: 'old' }) as Incident);
const shown = (pages: Pages) => pages.rows.map((i) => i.number);
const none: Pages = { key: '', rows: [], all: false };

it('keeps a row that a newer one pushed off the first page', () => {
	const first = withPage(none, '', rows(5, 4), 2);
	const both = withPage(first, '', rows(3, 2), 2);
	expect(shown(withPage(both, '', rows(6, 5), 2))).toEqual([6, 5, 4, 3, 2]);
});

it('takes the newest copy of a row', () => {
	const changed = [{ ...rows(5)[0]!, title: 'new' }, ...rows(4)];
	expect(withPage(withPage(none, '', rows(5, 4), 2), '', changed, 2).rows[0]!.title).toBe('new');
});

it('starts over with other filters, and knows when it has everything', () => {
	const all = withPage(withPage(none, '', rows(5, 4), 2), '', rows(3), 2);
	expect(all.all).toBe(true);
	expect(withPage(all, '', rows(6, 5), 2).all).toBe(true);
	expect(withPage(all, 'photos', rows(5, 2), 2)).toEqual({ key: 'photos', rows: rows(5, 2), all: false });
});
