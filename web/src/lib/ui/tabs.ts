/** Shared by `Tabs` and `LinkTabs`, so the two look the same. */
export const tabStyle = [
	'-mb-px inline-flex min-h-10 items-center gap-2 border-b-3 border-transparent pt-1 font-semibold whitespace-nowrap text-ink-2 hover:text-ink pointer-coarse:min-h-12',
	'data-[state=active]:border-ink data-[state=active]:text-ink aria-[current=page]:border-ink aria-[current=page]:text-ink',
	'focus-visible:outline-offset-[-3px]'
].join(' ');
