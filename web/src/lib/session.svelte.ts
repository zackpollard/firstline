import { goto } from '$app/navigation';
import { resolve } from '$app/paths';
import { api, call, newSession, whenSignedOut, type Me, type User } from './api/index.ts';
import { live } from './data/live.svelte.ts';
import { clearShared } from './data/shared.svelte.ts';

export type Role = User['role'];

const rank: Record<Role, number> = { viewer: 1, responder: 2, admin: 3 };

/** With less than this left, somebody would fill in a form only to have it refused. */
const TIME_FOR_A_FORM = 2 * 60_000;

/** Who is signed in, and what they may do. The server has the last word; this only shapes the screen. */
class Session {
	#me = $state.raw<Me>();
	/** How far this device's clock is ahead of the server's. */
	#ahead = 0;
	#leaving = false;

	/** The signed-in person and the install's details. Only read it inside the app's pages. */
	get me(): Me {
		if (!this.#me) throw new Error('The session was read before signing in.');
		return this.#me;
	}

	get user() {
		return this.me.user;
	}

	can(role: Role): boolean {
		return this.#me !== undefined && rank[this.#me.user.role] >= rank[role];
	}

	/** Loads the session and starts live updates. Throws an ApiError with status 401 when signed out. */
	async load(fetch: typeof globalThis.fetch): Promise<Me> {
		if (!this.#me) newSession();
		const { data, response } = await api.GET('/api/v1/me', { fetch });
		this.#ahead = Date.now() - (Date.parse(response.headers.get('Date') ?? '') || Date.now());
		this.#me = data as Me; // It throws when it fails.
		live.start();
		return this.#me;
	}

	async signOut() {
		await call(api.POST('/api/v1/auth/logout'));
		await this.#leave(resolve('login'));
	}

	/**
	 * For a sign-in that's about to end. It stays until there's a new one, so going back works. A page with changes can
	 * refuse to be left, and then nothing may have happened. That's why the browser loads the next page itself.
	 */
	signInAgain = () => location.assign(loginPath(location));

	/** Called when the server says the session is over. Comes back to the same page after signing in. */
	expired() {
		if (!this.#me) return; // Never signed in: the layout's load redirects instead.
		void this.#leave(loginPath(location));
	}

	/** Whether the sign-in is recent enough for what lets somebody sign in, such as a password or a new account. */
	get fresh(): boolean {
		return Date.parse(this.me.freshUntil ?? '') - (Date.now() - this.#ahead) > TIME_FOR_A_FORM;
	}

	/** Whether they can go ahead with that now. Who confirms with a passkey is asked for it instead of a sign-in. */
	get trusted(): boolean {
		return this.fresh || this.me.signingInForce;
	}

	/**
	 * Goes to sign in once more, for something on this page that takes a recent sign-in. Afterwards the page has `place`
	 * behind the `#`, to go on where it was.
	 */
	signInFor(place = '') {
		void this.#leave(loginPath(location, place));
	}

	async #leave(to: string) {
		if (this.#leaving) return;
		this.#leaving = true;
		newSession(); // What was still waiting to be sent is for nobody else to send.
		live.stop();
		try {
			await goto(to);
		} catch {
			location.assign(to); // Another navigation got in the way. A full page load always works.
		}
		// Only now, because the pages that were still on screen read these.
		clearShared();
		this.#me = undefined;
		this.#leaving = false;
	}
}

export const session = new Session();
whenSignedOut(() => session.expired());

/**
 * The login page, remembering where to go afterwards, down to the place on the page that a message linked to. With
 * `again` it's for somebody who is signed in and has to do it once more, and goes on to that place.
 */
export function loginPath(from: { pathname: string; search: string }, again?: string) {
	// A load function can't read the hash of the address that it gets. This one has it, if it's the same page.
	const same = from.pathname === location.pathname && from.search === location.search;
	const next = from.pathname + from.search + (again ?? (same ? location.hash : ''));
	const query = String(
		new URLSearchParams({ ...(next !== resolve('') && { next }), ...(again !== undefined && { again: '1' }) })
	);
	return `${resolve('login')}${query && `?${query}`}` as const;
}

/** A place inside the console to go to after signing in. Anything else is the overview. */
export function safeNext(raw: string | null): string {
	const home = resolve('');
	if (!raw) return home;
	const url = new URL(raw, location.origin);
	const inside = url.origin === location.origin && url.pathname.startsWith(home);
	return inside ? url.pathname + url.search + url.hash : home;
}
