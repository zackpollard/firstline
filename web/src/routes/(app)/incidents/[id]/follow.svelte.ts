import { tick } from 'svelte';

/** How long after someone opens or closes something its change of size isn't taken for news. */
const HOLD_MS = 400;

/**
 * Keeps the end of a growing list in view while someone is reading there, and leaves them alone when
 * they've scrolled up. It works for a list that scrolls by itself and for one that's part of the page.
 */
export class Follow {
	/** The end is on screen, or nearly. */
	near = $state(false);
	/** How much came in since the end was last on screen. */
	unseen = $state(0);

	#scroller: HTMLElement | undefined;
	#marker: HTMLElement | undefined;
	#heldUntil = 0;

	/** For `{@attach follow.scroller}` on the element that scrolls on wide screens. */
	scroller = (node: HTMLElement) => {
		this.#scroller = node;
		// A pane of its own starts at the newest end. As part of the page, the top of the page comes first.
		if (this.#scrollsItself()) node.scrollTop = node.scrollHeight;
		return () => (this.#scroller = undefined);
	};

	/** For the element around the entries. When it grows and the end was in view, the end stays in view. */
	content = (node: HTMLElement) => {
		let height = node.offsetHeight;
		const sizes = new ResizeObserver(() => {
			const grew = node.offsetHeight - height;
			height = node.offsetHeight;
			if (grew === 0 || !this.near || performance.now() < this.#heldUntil) return;
			// At the top of a page someone is reading what's there, even if a short list ends on the same screen.
			if (this.#scrollsItself() || scrollY > 0) this.#scrollBy(grew);
		});
		sizes.observe(node);
		return () => sizes.disconnect();
	};

	/** For an element at the very end. Its height is how close to the end still counts as being there. */
	marker = (node: HTMLElement) => {
		this.#marker = node;
		const observer = new IntersectionObserver((entries) => {
			this.near = entries.at(-1)!.isIntersecting;
			if (this.near) this.unseen = 0;
		});
		observer.observe(node);
		return () => {
			observer.disconnect();
			this.#marker = undefined;
		};
	};

	/** Counts what came in, for people who are reading further up. */
	arrived(count: number) {
		if (!this.near && count > 0) this.unseen += count;
	}

	/** Someone is opening or closing an entry, so the list may change size without anything new in it. */
	hold = () => {
		this.#heldUntil = performance.now() + HOLD_MS;
	};

	toEnd(smooth = true) {
		const behavior = smooth && !matchMedia('(prefers-reduced-motion: reduce)').matches ? 'smooth' : 'instant';
		if (this.#scrollsItself()) this.#scroller!.scrollTo({ top: this.#scroller!.scrollHeight, behavior });
		else this.#marker?.scrollIntoView({ block: 'center', behavior });
	}

	/** Adds to the start of the list, and keeps `anchor` where it is on the screen. */
	async keeping(anchor: Element | null, change: () => void) {
		this.hold();
		const before = anchor?.getBoundingClientRect().top;
		change();
		await tick();
		const after = anchor?.getBoundingClientRect().top;
		if (before !== undefined && after !== undefined) this.#scrollBy(after - before);
	}

	#scrollBy(top: number) {
		(this.#scrollsItself() ? this.#scroller! : window).scrollBy({ top, behavior: 'instant' });
	}

	#scrollsItself() {
		return this.#scroller !== undefined && getComputedStyle(this.#scroller).overflowY === 'auto';
	}
}
