/**
 * Marks a row that scrolls sideways with where there's more of it, so `fade-more` can fade that end.
 * Without it a row that happens to end between two items looks complete.
 */
export function moreBeside(row: HTMLElement) {
	const look = () => {
		const start = row.scrollLeft > 1;
		const end = row.scrollLeft + row.clientWidth < row.scrollWidth - 1;
		row.dataset['more'] = start ? (end ? 'both' : 'start') : end ? 'end' : 'none';
	};
	look();
	row.addEventListener('scroll', look, { passive: true });
	const resized = typeof ResizeObserver === 'undefined' ? undefined : new ResizeObserver(look);
	resized?.observe(row);
	for (const item of row.children) resized?.observe(item);
	return () => {
		row.removeEventListener('scroll', look);
		resized?.disconnect();
	};
}
