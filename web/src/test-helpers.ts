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

/**
 * A browser with a device for passkeys that says yes to everything, until `says` is an error. What it answers is only
 * good enough for the demo, which doesn't check it. Undo with `vi.unstubAllGlobals()` and `stop`.
 */
export function fakePasskeys(functions: object = {}) {
	const text = (bytes: Uint8Array) => bytes.slice().buffer;
	const device = {
		says: undefined as Error | undefined,
		/** Whether the prompt stays open until the page takes it away. */
		waits: false,
		attachment: 'platform',
		transports: ['internal'],
		/** The ID and the owner of each. */
		keys: [] as { id: Uint8Array; owner: Uint8Array }[],
		asked: [] as PublicKeyCredentialCreationOptions[],
		/** What each prompt for an existing one would have signed. */
		signed: [] as BufferSource[],
		/** Has the passkeys that the demo knows of somebody. */
		has(demo: ReturnType<typeof createDemo>, userId: string) {
			for (const { credential } of demo.world.db.passkeys.filter((it) => it.userId === userId))
				device.keys.push({
					id: Uint8Array.from(atob(credential), (c) => c.charCodeAt(0)),
					owner: new TextEncoder().encode(userId)
				});
		},
		stop: () => Reflect.deleteProperty(navigator, 'credentials')
	};
	const answer = (rawId: Uint8Array, response: object) => {
		if (device.says) throw device.says;
		return { rawId: text(rawId), authenticatorAttachment: device.attachment, response };
	};
	const clientDataJSON = text(new TextEncoder().encode('{}'));
	const create = async ({ publicKey }: { publicKey: PublicKeyCredentialCreationOptions }) => {
		device.asked.push(publicKey);
		const id = crypto.getRandomValues(new Uint8Array(16));
		const data = new Uint8Array(55 + 16);
		data.set([16], 32);
		data.set([0, 16], 53);
		data.set(id, 55);
		const made = answer(id, {
			clientDataJSON,
			getAuthenticatorData: () => text(data),
			getPublicKey: () => text(data),
			getTransports: () => device.transports
		});
		device.keys.push({ id, owner: new Uint8Array(publicKey.user.id as ArrayBuffer) });
		return made;
	};
	const get = async ({ publicKey, signal }: { publicKey: PublicKeyCredentialRequestOptions; signal?: AbortSignal }) => {
		device.signed.push(publicKey.challenge);
		if (device.waits) await new Promise((_, reject) => signal?.addEventListener('abort', () => reject(signal.reason as Error)));
		const allowed = publicKey.allowCredentials?.map((it) => String(new Uint8Array(it.id as ArrayBuffer)));
		const { id, owner } = device.keys.findLast((it) => !allowed || allowed.includes(String(it.id))) ?? {
			...{ id: new Uint8Array(16), owner: new Uint8Array(1) }
		};
		const response = { clientDataJSON, authenticatorData: clientDataJSON, signature: clientDataJSON, userHandle: text(owner) };
		return answer(id, response);
	};
	Object.defineProperty(navigator, 'credentials', { configurable: true, value: { create, get } });
	vi.stubGlobal('PublicKeyCredential', { isUserVerifyingPlatformAuthenticatorAvailable: async () => true, ...functions });
	return device;
}
