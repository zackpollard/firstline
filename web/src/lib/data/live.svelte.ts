import { api } from '#lib/api/index.ts';
import { eventTypes, type LiveEvent } from './events.ts';

/** How long a drop may last before anyone is told. Short ones heal before they matter. */
const GRACE_MS = 4_000;
const RETRY_MS = [1_000, 2_000, 5_000, 10_000, 30_000];
/** A phone that slept longer than this may hold a connection that looks open and isn't. */
const STALE_AFTER_MS = 45_000;

type Listener = (event: LiveEvent) => void;

/**
 * The stream of live updates behind every screen.
 *
 * The browser reconnects by itself after a dropped connection and asks for what it missed with
 * Last-Event-ID. It can't when it hasn't had an event yet, when the server no longer has them all,
 * or after an HTTP error, which ends the stream for good and needs a new one. Nothing here can tell
 * those cases apart, so whatever is on screen is loaded again after every connection.
 */
class Live {
	/** True once updates have been missing for long enough to matter. */
	lost = $state(false);
	/** When the server was last known to be connected. */
	lastConnected = $state<Date>();

	#source: EventSource | undefined;
	#listeners = new Set<Listener>();
	#reloaders = new Set<() => void>();
	#lastSeq = 0;
	#failures = 0;
	#grace: ReturnType<typeof setTimeout> | undefined;
	#retry: ReturnType<typeof setTimeout> | undefined;
	#hiddenAt = 0;
	#stopListening: AbortController | undefined;

	start() {
		if (this.#stopListening) return;
		const stop = new AbortController();
		this.#stopListening = stop;
		document.addEventListener('visibilitychange', () => this.#visibilityChanged(), { signal: stop.signal });
		addEventListener('online', () => this.reconnect(), { signal: stop.signal });
		addEventListener('offline', () => this.#markLost(), { signal: stop.signal });
		this.#open();
	}

	stop() {
		this.#stopListening?.abort();
		this.#stopListening = undefined;
		this.#close();
		clearTimeout(this.#grace);
		this.#grace = undefined;
		this.#failures = 0;
		this.#lastSeq = 0;
		this.lost = false;
	}

	/** Opens a new connection now. */
	reconnect() {
		if (!this.#stopListening) return;
		this.#close();
		this.#startGrace();
		this.#open();
	}

	/** Calls `listener` for every event, until the returned function is called. */
	onEvent(listener: Listener): () => void {
		this.#listeners.add(listener);
		return () => this.#listeners.delete(listener);
	}

	/** Calls `reload` after every connection, because events may have been missed before it. */
	onConnect(reload: () => void): () => void {
		this.#reloaders.add(reload);
		return () => this.#reloaders.delete(reload);
	}

	#open() {
		const source = new EventSource('/api/v1/stream');
		this.#source = source;
		source.onopen = () => {
			clearTimeout(this.#grace);
			this.#grace = undefined;
			this.#failures = 0;
			this.lost = false;
			this.lastConnected = new Date();
			this.#lastSeq = 0; // A server with a new database counts from the start.
			for (const reload of this.#reloaders) reload();
		};
		source.onerror = () => {
			this.#startGrace();
			if (source.readyState === EventSource.CLOSED) this.#retryLater();
		};
		// The server may name its events or leave them unnamed; both end up here.
		source.onmessage = (message) => this.#receive(message);
		for (const type of eventTypes) source.addEventListener(type, (message) => this.#receive(message));
	}

	#close() {
		this.#source?.close();
		this.#source = undefined;
		clearTimeout(this.#retry);
	}

	#receive(message: MessageEvent<string>) {
		const event = JSON.parse(message.data) as LiveEvent;
		if (event.seq <= this.#lastSeq) return;
		this.#lastSeq = event.seq;
		this.lastConnected = new Date();
		for (const listener of this.#listeners) listener(event);
	}

	#retryLater() {
		clearTimeout(this.#retry);
		const wait = RETRY_MS[Math.min(this.#failures, RETRY_MS.length - 1)];
		this.#failures += 1;
		this.#retry = setTimeout(() => {
			this.#close();
			this.#open();
		}, wait);
		// EventSource hides the status. If the session ended, this request signs the person out.
		void api.GET('/api/v1/me').catch(() => {});
	}

	#startGrace() {
		if (this.lost) return;
		this.#grace ??= setTimeout(() => this.#markLost(), GRACE_MS);
	}

	#markLost() {
		clearTimeout(this.#grace);
		this.#grace = undefined;
		this.lost = true;
	}

	#visibilityChanged() {
		if (document.visibilityState === 'hidden') {
			this.#hiddenAt = Date.now();
			return;
		}
		if (this.#hiddenAt && Date.now() - this.#hiddenAt > STALE_AFTER_MS) this.reconnect();
		this.#hiddenAt = 0;
	}
}

export const live = new Live();
