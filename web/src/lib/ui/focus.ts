/**
 * Moves the focus on after the button that had it disappeared, so a keyboard doesn't start over at the top
 * of the page. Does nothing if the person has gone somewhere else meanwhile. Call it from an effect, which
 * runs once the page has changed.
 */
export function focusIfLost(next: () => HTMLElement | null | undefined) {
	const { activeElement } = document;
	if (activeElement && activeElement !== document.body) return;
	next()?.focus({ preventScroll: true });
}
