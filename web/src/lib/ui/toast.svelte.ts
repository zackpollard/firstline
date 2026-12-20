import { ApiError, explain } from '#lib/api/index.ts';

export interface Toast {
	id: number;
	tone: 'ok' | 'bad';
	text: string;
	action?: { label: string; run: () => void };
}

const SHOWN_MS = 6_000;
let nextId = 1;

class Toasts {
	list = $state.raw<Toast[]>([]);

	/** Says that something worked, in the past tense: "Rule saved." */
	ok(text: string, action?: Toast['action']) {
		this.#show({ id: nextId++, tone: 'ok', text, ...(action && { action }) });
	}

	/** Shows what went wrong. It stays until it's closed. Takes anything thrown, or plain text. */
	error(problem: unknown) {
		if (problem instanceof ApiError && problem.status === 401) return; // Already on the way to the login page.
		const text = typeof problem === 'string' ? problem : explain(problem);
		if (this.list.some((t) => t.tone === 'bad' && t.text === text)) return;
		this.#show({ id: nextId++, tone: 'bad', text });
	}

	close(id: number) {
		this.list = this.list.filter((t) => t.id !== id);
	}

	#show(toast: Toast) {
		// On a phone they cover what's being worked on, so good news gives way to newer news, unless it can be undone.
		const kept = toast.tone === 'ok' ? this.list.filter((t) => t.tone === 'bad' || t.action) : this.list;
		this.list = [...kept, toast].slice(-3);
		if (toast.tone === 'ok') setTimeout(() => this.close(toast.id), SHOWN_MS);
	}
}

export const toast = new Toasts();
