import { vi } from 'vitest';
import type { LiveEvent } from '#lib/data/events.ts';
import { session } from '#lib/session.svelte.ts';
import { createDemo } from './demo/server.ts';

/** An EventSource that does what a test tells it to. */
export class FakeEventSource extends EventTarget {
	static readonly CONNECTING = 0;
	static readonly OPEN = 1;
	static readonly CLOSED = 2;
	static all: FakeEventSource[] = [];
	static get last() {
		return FakeEventSource.all.at(-1)!;
	}

	readyState = FakeEventSource.CONNECTING;
	onopen: (() => void) | null = null;
	onerror: (() => void) | null = null;
	onmessage: ((event: MessageEvent<string>) => void) | null = null;

	constructor(readonly url: string) {
		super();
		FakeEventSource.all.push(this);
	}

	open() {
		this.readyState = FakeEventSource.OPEN;
		this.onopen?.();
	}
	/** Drops the connection. The browser tries again by itself unless the server refused. */
	fail({ refused = false } = {}) {
		this.readyState = refused ? FakeEventSource.CLOSED : FakeEventSource.CONNECTING;
		this.onerror?.();
	}
	send(event: LiveEvent) {
		this.dispatchEvent(new MessageEvent(event.type, { data: JSON.stringify(event) }));
	}
	close() {
		this.readyState = FakeEventSource.CLOSED;
	}
}

let latest: ReturnType<typeof createDemo> | undefined;

/** Runs the demo's API behind `fetch` and signs someone in. */
export async function signInToDemo(userId = 'usr_priya') {
	const demo = (latest = createDemo());
	vi.stubGlobal('fetch', (input: Request | string, init?: RequestInit) => {
		const request = new Request(input, init);
		request.headers.set('cookie', `firstline_demo=${userId}`);
		return demo.fetch(withCookie(request, userId));
	});
	await session.load(fetch);
	FakeEventSource.last.open();
	// A tool that an earlier test started can still end. Its event would make this demo's next one look old.
	demo.world.subscribe(undefined, (event) => demo === latest && FakeEventSource.last.send(event));
	return demo;
}

/** `Cookie` is a header that scripts can't set, so it's put on a copy whose headers answer for it. */
function withCookie(request: Request, userId: string): Request {
	const headers = new Headers(request.headers);
	const get = headers.get.bind(headers);
	headers.get = (name) => (name.toLowerCase() === 'cookie' ? `firstline_demo=${userId}` : get(name));
	return new Proxy(request, {
		get(target, name) {
			if (name === 'headers') return headers;
			const value: unknown = Reflect.get(target, name, target);
			return typeof value === 'function' ? value.bind(target) : value;
		}
	});
}
