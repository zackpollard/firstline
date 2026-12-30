import type { Db, User } from './db.ts';
import { pause, refuse } from './helpers.ts';
import type { Handlers } from './operations.ts';
import { Refusal, type World } from './world.ts';

type Row = Db['passkeys'][number];

/** Where they work, as the server has it from its settings: with HTTPS and a name, or on the same computer. */
const works = (origin: string) => {
	const { protocol, hostname } = new URL(origin);
	return hostname === 'localhost' || (protocol === 'https:' && !/^[\d.]+$|^\[/.test(hostname));
};

/** Whether somebody approves with their passkey, and where that works. */
export const signs = (world: World, { id, signsApprovals = false }: User, origin: string) => ({
	signsApprovals,
	signingInForce: signsApprovals && world.db.passkeys.some((it) => it.userId === id && it.domain === new URL(origin).hostname),
	...(works(origin) && { passkeyAddress: origin })
});

/**
 * Passkeys, for a browser that really makes one. Nothing is checked about what it answers: that's the server's part,
 * and nobody's account is in here.
 */
export function passkeys(
	world: World,
	needsFresh: () => void
): Pick<
	Handlers,
	| 'signInOptions'
	| 'askWhoItIs'
	| 'loginWithPasskey'
	| 'listPasskeys'
	| 'askForNewPasskey'
	| 'addPasskey'
	| 'renamePasskey'
	| 'removePasskey'
	| 'removePasskeys'
	| 'tryPasskey'
	| 'signApprovals'
> {
	const rows = () => world.db.passkeys;
	const by = (user: User) => ({ kind: 'user' as const, id: user.id });
	const challenge = () => btoa(String.fromCharCode(...crypto.getRandomValues(new Uint8Array(32))));
	const shown = (origin: string, { userId: _, ...row }: Row) => ({ ...row, works: row.domain === new URL(origin).hostname });
	const own = (user: User, id: string) => {
		const found = world.find(rows(), id);
		if (found.userId !== user.id) throw new Refusal(404, 'not found');
		return found;
	};
	const refused = () =>
		refuse('passkey', "this passkey doesn't sign anybody in here; sign in another way, and look at the passkeys in your profile");

	return {
		signInOptions: ({ origin }) => ({
			...{ setupNeeded: world.db.setupNeeded, password: true, oidc: true, oidcName: 'Harbour Lane' },
			passkeyAddress: works(origin) ? origin : '',
			passkeys: rows().some((it) => shown(origin, it).works)
		}),
		askWhoItIs: ({ origin }) => ({ challenge: challenge(), domain: new URL(origin).hostname }),
		loginWithPasskey: async ({ body }) => {
			await pause(300);
			const key = rows().find((it) => it.credential === body.key && it.userId === atob(body.user));
			const user = key && world.db.users.find((u) => u.id === key.userId && !u.disabled);
			if (!user) throw refused();
			delete world.signedInAt;
			Object.assign(key, { lastUsedAt: world.now() });
			return world.patch(world.db.users, user.id, { lastLoginAt: world.now() });
		},
		listPasskeys: ({ user, origin }) =>
			rows()
				.filter((it) => it.userId === user.id)
				.map((it) => shown(origin, it)),
		askForNewPasskey: ({ user, origin }) => {
			needsFresh();
			const { hostname } = new URL(origin);
			const theirs = rows().filter((it) => it.userId === user.id && it.domain === hostname);
			return {
				id: world.id('pkr'),
				userId: user.id,
				challenge: challenge(),
				domain: hostname,
				exclude: theirs.map((it) => it.credential)
			};
		},
		addPasskey: ({ body, user, origin }) => {
			// Its ID comes after the hash of the domain, a byte of flags, a counter, the maker and a length.
			const data = atob(body.authData);
			const length = data.charCodeAt(53) * 256 + data.charCodeAt(54);
			const row: Row = {
				...{ id: world.id('pky'), userId: user.id, name: body.name.trim() },
				...{ credential: btoa(data.slice(55, 55 + length)), domain: new URL(origin).hostname, works: true },
				...{ synced: (data.charCodeAt(32) & 16) > 0, createdAt: world.now(), lastUsedAt: null, phoneUsedAt: null }
			};
			rows().push(row);
			world.audit(by(user), 'passkey.add', 'passkey', row.id);
			return shown(origin, row);
		},
		renamePasskey: ({ path, body, user, origin }) => {
			own(user, path.id);
			const row = world.patch(rows(), path.id, { name: body.name.trim() });
			world.audit(by(user), 'passkey.rename', 'passkey', path.id);
			return shown(origin, row);
		},
		removePasskey: ({ path, user, origin }) => {
			needsFresh();
			own(user, path.id);
			const others = rows().some((it) => it.userId === user.id && it.id !== path.id && shown(origin, it).works);
			if (signs(world, user, origin).signingInForce && !others)
				throw new Refusal(409, 'Turn off “Ask for my passkey before I approve” first. This is your last passkey here.');
			world.audit(by(user), 'passkey.remove', 'passkey', path.id);
			world.remove(rows(), path.id);
			world.db.sessions = world.db.sessions.filter((s) => s.userId !== user.id || s.current);
		},
		removePasskeys: ({ path, user }) => {
			needsFresh();
			if (path.id === user.id) throw new Refusal(409, 'Remove your own passkeys in your profile.');
			world.find(world.db.users, path.id);
			forget(world, path.id, user);
		},
		// Whoever has one was asked for it on the way here.
		tryPasskey: ({ user, origin }) => {
			if (!rows().some((it) => it.userId === user.id && shown(origin, it).works))
				throw new Refusal(409, 'You have no passkey for this address yet. Add one first.');
		},
		signApprovals: ({ body, user, origin }) => {
			if (!rows().some((it) => it.userId === user.id && shown(origin, it).works)) {
				if (body.on) throw new Refusal(409, 'Add a passkey first.');
				needsFresh();
			}
			world.patch(world.db.users, user.id, { signsApprovals: body.on });
			world.audit(by(user), 'passkey.approvals', 'user', user.id, { on: body.on });
		}
	};
}

/** Takes all of somebody's passkeys away. */
export function forget(world: World, userId: string, by: User) {
	for (const { id } of world.db.passkeys.filter((it) => it.userId === userId)) {
		world.audit({ kind: 'user', id: by.id }, 'passkey.remove', 'passkey', id);
		world.remove(world.db.passkeys, id);
	}
	world.patch(world.db.users, userId, { signsApprovals: false });
}
