import { createSubscriber } from 'svelte/reactivity';
import { ApiError } from '#lib/api/index.ts';
import { matches, type EventPattern, type LiveEvent } from './events.ts';
import { live } from './live.svelte.ts';

export interface ResourceOptions<T> {
	/** Events that make the data out of date. It's loaded again after one. */
	on?: readonly EventPattern[];
	/** Narrows `on`, usually to one incident: `(e) => e.incidentId === id`. */
	when?: (event: LiveEvent) => boolean;
	/** Applies an event without loading anything. Return undefined to load again instead. */
	patch?: (data: T, event: LiveEvent) => T | undefined;
	/** The shortest time between two loads caused by events. */
	every?: number;
	/**
	 * Loads again once the data is this old. Only for what the server publishes no event about: a monitor that's fine
	 * says so every minute, and an event each time would be a row in the database each time.
	 */
	maxAge?: number;
}

const SETTLE_MS = 150;
const RETRY_MS = [3_000, 10_000, 30_000];

/** Data from the API that keeps itself current. Make one with `resource` or `shared`. */
export class Resource<T> {
	/** The last good data. It stays while a newer copy loads, and when that load fails. */
	data = $state.raw<T>();
	/** Why the last load failed. Undefined once one succeeds. */
	error = $state.raw<ApiError>();
	loading = $state(false);

	#load: (signal: AbortSignal) => Promise<T>;
	#options: ResourceOptions<T>;
	#current: AbortController | undefined;
	#timer: ReturnType<typeof setTimeout> | undefined;
	#due = 0;
	#loadedAt = 0;
	#followed = false;
	#outdated = false;
	#failures = 0;

	constructor(load: (signal: AbortSignal) => Promise<T>, options: ResourceOptions<T> = {}) {
		this.#load = load;
		this.#options = options;
	}

	/** True until there's either data or an error to show. */
	get pending() {
		return this.data === undefined && this.error === undefined;
	}

	/** Loads now. A newer call replaces an older one that's still running. Never rejects. */
	async refresh(): Promise<void> {
		this.#current?.abort();
		const current = (this.#current = new AbortController());
		clearTimeout(this.#timer);
		this.#timer = undefined;
		this.#outdated = false;
		this.loading = true;
		this.#loadedAt = Date.now();
		try {
			const data = await this.#load(current.signal);
			if (current.signal.aborted) return;
			this.data = data;
			this.error = undefined;
			this.#failures = 0;
		} catch (error) {
			if (current.signal.aborted) return;
			if (!(error instanceof ApiError)) console.error(error);
			this.error = error instanceof ApiError ? error : new ApiError(0, 'Something went wrong loading this.');
			if (this.error.status === 0 || this.error.status >= 500) this.#retry();
		}
		this.loading = false;
		if (this.#outdated) this.#refreshIn(SETTLE_MS);
		else if (this.#followed && this.#options.maxAge) this.#refreshIn(this.#options.maxAge);
	}

	/** No event says that a server got better, so it has to be asked. */
	#retry() {
		if (this.#followed) this.#refreshIn(RETRY_MS[Math.min(this.#failures++, RETRY_MS.length - 1)]!);
	}

	/**
	 * Puts in what a write returned, so the screen doesn't wait for the next load. That comes soon after all the same:
	 * a slow answer can be older than what someone else has saved since, and their event may have been and gone.
	 */
	set(data: T) {
		this.#current?.abort();
		this.loading = false;
		this.error = undefined;
		this.data = data;
		if (this.#followed) this.#refreshIn(SETTLE_MS);
	}

	/** Follows live updates until the returned function is called. */
	follow(): () => void {
		this.#followed = true;
		const stopEvents = live.onEvent((event) => this.#heard(event));
		const stopConnections = live.onConnect(() => this.#refreshIn(0));
		return () => {
			stopEvents();
			stopConnections();
			this.#followed = false;
			clearTimeout(this.#timer);
			this.#timer = undefined;
			this.#current?.abort();
			this.loading = false;
		};
	}

	#heard(event: LiveEvent) {
		const { on = [], when, patch, every = 0 } = this.#options;
		if (!matches(event, on) || (when && !when(event))) return;
		if (patch && this.data !== undefined) {
			const patched = patch(this.data, event);
			if (patched !== undefined) {
				this.data = patched;
				if (!this.loading) return;
				// The load that's under way may have started before this event, and would undo it.
			}
		}
		// One change often publishes several events, so wait for them to settle.
		const soonest = this.#loadedAt + every - Date.now();
		this.#refreshIn(Math.max(SETTLE_MS, soonest));
	}

	#refreshIn(ms: number) {
		const due = Date.now() + ms;
		if (this.#timer && this.#due <= due) return;
		clearTimeout(this.#timer);
		this.#due = due;
		this.#timer = setTimeout(() => {
			this.#timer = undefined;
			// Replacing a load that's still running would let a steady stream of events on a slow
			// connection keep it from ever finishing. So it finishes, and another one follows.
			if (this.loading) this.#outdated = true;
			else void this.refresh();
		}, ms);
	}
}

/**
 * Data for one component, loaded when it mounts and kept current until it's destroyed.
 * Call it while the component initialises.
 *
 * Reactive values that `load` reads before its first `await` are tracked. When one changes, the
 * old data is cleared and loaded again. With `keep`, it stays up meanwhile, which suits filters.
 *
 *     const planned = resource(
 *       (signal) => call(api.GET('/api/v1/maintenance/{id}', { params: { path: { id } }, signal })),
 *       { on: ['maintenance.changed'], when: (e) => e.objectId === id }
 *     );
 */
export function resource<T>(
	load: (signal: AbortSignal) => Promise<T>,
	options: ResourceOptions<T> & { keep?: boolean } = {}
): Resource<T> {
	const it = new Resource(load, options);
	let first = true;
	$effect(() => {
		if (!first && !options.keep) {
			it.data = undefined;
			it.error = undefined;
		}
		first = false;
		void it.refresh(); // `load` runs up to its first await in here, so what it reads is tracked.
	});
	$effect(() => it.follow());
	return it;
}

/**
 * One copy of some data for the whole app. It loads when something on screen first reads it, and
 * stops following updates when nothing does.
 */
export class SharedResource<T> {
	#it: Resource<T>;
	#watch: () => void;

	constructor(load: (signal: AbortSignal) => Promise<T>, options: ResourceOptions<T> = {}) {
		this.#it = new Resource(load, options);
		this.#watch = createSubscriber(() => {
			// Not at once: the first read may be inside a $derived, where state can't change.
			queueMicrotask(() => void this.#it.refresh());
			return this.#it.follow();
		});
	}

	get data() {
		this.#watch();
		return this.#it.data;
	}
	get error() {
		this.#watch();
		return this.#it.error;
	}
	get loading() {
		this.#watch();
		return this.#it.loading;
	}
	get pending() {
		this.#watch();
		return this.#it.pending;
	}

	refresh = () => this.#it.refresh();
	set = (data: T) => this.#it.set(data);

	/** Forgets everything, when someone signs out. */
	clear() {
		this.#it.data = undefined;
		this.#it.error = undefined;
	}
}
