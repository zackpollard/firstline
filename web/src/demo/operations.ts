import integrations from '../lib/config/integrations.json' with { type: 'json' };
import { memoryOperations } from './memories.ts';
import { configOperations } from './configOperations.ts';
import type { operations, User } from './db.ts';
import { pause, refuse, secret } from './helpers.ts';
import { forget, passkeys, signs } from './passkeys.ts';
import { people } from './people.ts';
import { catalogOf, fieldsOfPlugin, pluginOperations } from './plugins.ts';
import { room } from './room.ts';
import { changeSettings } from './settings.ts';
import { suggestions } from './suggestions.ts';
import { uptimeOf } from './uptime.ts';
import { Refusal, type World } from './world.ts';

export type Operation = keyof operations;

type Result<O extends Operation> = operations[O]['responses'] extends { 200: { content: { 'application/json': infer B } } }
	? B
	: void;
type BodyOf<O extends Operation> = operations[O] extends { requestBody: { content: { 'application/json': infer B } } }
	? B
	: OptionalBody<NonNullable<operations[O]['requestBody']>>;
type OptionalBody<R> = [R] extends [never]
	? undefined
	: R extends { content: { 'application/json': infer B } }
		? B | undefined
		: undefined;
type PathOf<O extends Operation> = operations[O]['parameters'] extends { path: infer P } ? P : Record<string, never>;
type QueryOf<O extends Operation> = NonNullable<operations[O]['parameters']['query']>;

export interface Request<O extends Operation> {
	path: PathOf<O>;
	query: QueryOf<O>;
	body: BodyOf<O>;
	/** Who is signed in. Operations that need nobody don't look at it. */
	user: User;
	/** The address in the browser. */
	origin: string;
}

/** One handler for every operation in the API, so the type check fails when the API grows. */
export type Handlers = { [O in Operation]: (request: Request<O>) => Result<O> | Promise<Result<O>> };

/** What the world can't do by itself: carry on the story after someone decides something. */
export interface Story {
	approved(callId: string): void;
	rejected(callId: string, comment: string): void;
	answered(questionId: string): void;
	spokenTo(incidentId: string): void;
	opened(incidentId: string): void;
}

export const SETUP_TOKEN = 'firstline-demo';
export const PASSWORD = 'firstline-demo';

export function handlers(world: World, story: Story): Handlers {
	const me = (user: User) => ({ kind: 'user' as const, id: user.id });
	const stamp = () => ({ createdAt: world.now(), updatedAt: world.now() });
	const settingsChanged = (user: User, action: string, kind: string, id: string) => {
		world.audit(me(user), action, kind, id);
		world.publish('settings.changed', null, id, { kind });
	};

	const freshUntil = () => (world.signedInAt ?? Date.now()) + 10 * 60_000;
	/** Whatever lets somebody sign in takes a recent sign-in. */
	function needsFresh() {
		if (freshUntil() <= Date.now() && !world.confirmed)
			throw new Refusal(403, 'this needs a sign-in from the last ten minutes, so sign in again', undefined, {
				signInAgain: true
			});
	}

	function saveRepository({ body, user }: Request<'createRepository'> | Request<'updateRepository'>, id?: string) {
		const rows = world.db.repositories;
		const old = id ? world.editable(rows, id) : undefined;
		const { credential, name, url, branch, description = '', hidden = [], public: open = false } = body;
		if (!/^[a-z0-9]+(-[a-z0-9]+)*$/.test(name) || name.length > 64)
			throw refuse('name', 'Use lowercase letters, numbers and hyphens.');
		if (rows.some((r) => r.id !== id && r.name === name)) throw refuse('name', 'This name is already in use.');
		if (!URL.canParse(url)) throw refuse('url', 'Enter an HTTPS or SSH address.');
		const address = new URL(url);
		if (
			!['https:', 'ssh:'].includes(address.protocol) ||
			!address.hostname ||
			address.pathname.length < 2 ||
			address.password ||
			(address.protocol === 'https:' && address.username) ||
			address.search ||
			address.hash
		)
			throw refuse('url', 'Use an HTTPS or SSH address without a password, query or fragment.');
		if (!branch) throw refuse('branch', 'Enter a branch.');
		if (open && (credential || address.protocol !== 'https:'))
			throw refuse('public', 'only an HTTPS repository without a credential can be public');
		if (!credential && !open && (!old || old.public || old.url !== url))
			throw refuse('credential', 'Enter a credential for this address.');
		const values = { name, url, branch, description, hidden, public: open, managed: false };
		if (body.changes) {
			const { branch, workflow, paths, token } = body.changes;
			if (!body.changes.githubApp && !token && (!old?.changes || old.changes.githubApp || old.url !== url))
				throw refuse('changes.token', 'Enter a workflow token for this address.');
			if (!branch || !workflow || !paths.length) throw refuse('changes.paths', 'Enter a branch, workflow and at least one path.');
		}
		const repo: (typeof rows)[number] = id ? world.patch(rows, id, values) : { id: world.id('repo'), ...values };
		if (body.changes) {
			const { branch, workflow, paths } = body.changes;
			repo.changes = { branch, workflow, paths, ...(body.changes.githubApp && { githubApp: true }) };
		} else delete repo.changes;
		if (credential?.githubApp) repo.githubApp = true;
		else if (credential || open) delete repo.githubApp;
		if (!id) rows.push(repo);
		settingsChanged(user, id ? 'update' : 'create', 'repository', repo.id);
		return repo;
	}
	const paging = people(world);
	const config = configOperations(world);
	const nothing = { path: undefined as never, query: undefined as never, body: undefined, origin: '' };

	return {
		// Components, signals, maintenance and runbooks
		...config,
		...memoryOperations(world),
		...pluginOperations(world, {
			create: async (body, user) => (await config.createMonitor({ ...nothing, body, user })).monitor,
			update: (id, body, user) => config.updateMonitor({ ...nothing, path: { id }, body, user }),
			remove: (id, user) => config.deleteMonitor({ ...nothing, path: { id }, user })
		}),

		...paging,

		// The overview, incidents and their rooms
		...room(world, story, (user) => paging.getOnCall({ ...nothing, user })),
		...suggestions(world),

		// Sign-in ---------------------------------------------------------------
		...passkeys(world, needsFresh),
		login: async ({ body }) => {
			await pause(300);
			const user = world.db.users.find((u) => u.email === body.email.trim().toLowerCase() && u.hasPassword && !u.disabled);
			if (!user || body.password !== PASSWORD) throw refuse('password', "that email and password don't match an account");
			delete world.signedInAt;
			return world.patch(world.db.users, user.id, { lastLoginAt: world.now() });
		},
		logout: () => {},
		setup: async ({ body }) => {
			await pause(300);
			if (body.token !== SETUP_TOKEN)
				throw refuse('token', "isn't the setup token. It's in the server's log, unless FIRSTLINE_SETUP_TOKEN sets it.");
			world.db.setupNeeded = false;
			return world.patch(world.db.users, 'usr_priya', { name: body.name, email: body.email, timezone: body.timezone ?? 'UTC' });
		},
		getMe: ({ user, origin }) => ({
			user,
			freshUntil: new Date(freshUntil()).toISOString(),
			version: 'demo',
			statusTitle: world.db.settings.statusPage.title,
			// A published copy, which has a path here.
			statusUrl: 'https://pages.harbourlane.example/status',
			signInEnds: new Date(Date.now() + 61 * 86_400_000).toISOString(),
			...signs(world, user, origin)
		}),
		changePassword: ({ body, user }) => {
			if (!user.hasPassword) needsFresh();
			else if (body.current !== PASSWORD) throw refuse('current', "isn't your password");
			world.patch(world.db.users, user.id, { hasPassword: true });
		},
		listSessions: ({ user }) => world.db.sessions.filter((s) => s.userId === user.id),
		endSession: ({ path }) => world.remove(world.db.sessions, path.id),

		listUsers: ({ user, origin }) =>
			world.db.users.map(({ signsApprovals, ...u }) => {
				const count = world.db.passkeys.filter((k) => k.userId === u.id && k.domain === new URL(origin).hostname).length;
				return {
					...u,
					...(user.role === 'admin' && { ...(count && { passkeys: count }), ...(signsApprovals && { signsApprovals }) })
				};
			}),
		createUser: ({ body, user }) => {
			needsFresh();
			if (world.db.users.some((u) => u.email === body.email)) throw refuse('email', 'already has an account');
			const made: User = {
				id: world.id('usr'),
				name: body.name,
				email: body.email,
				role: body.role,
				hasPassword: !!body.password,
				ssoLinked: false,
				timezone: body.timezone ?? 'UTC',
				hours: [],
				disabled: false,
				roleFromSso: false,
				managed: false,
				managedFields: { name: false, timezone: false, hours: false },
				lastLoginAt: null,
				...stamp()
			};
			world.db.users.push(made);
			settingsChanged(user, 'user.create', 'user', made.id);
			return made;
		},
		updateUser: ({ path, body, user }) => {
			const old = world.find(world.db.users, path.id);
			// Files own the account itself, and of its name, time zone and hours what they mention. Never its password.
			const { password: _, removePasskeys, name, timezone, hours, ...account } = body;
			const files = old.managedFields;
			const taken =
				Object.keys(account).length > 0 ||
				(files.name && name !== undefined) ||
				(files.timezone && timezone !== undefined) ||
				(files.hours && hours !== undefined);
			if (old.managed && taken) world.editable(world.db.users, path.id);
			const { password, removePasskeys: __, ...rest } = body;
			if (removePasskeys && !password) throw refuse('removePasskeys', 'goes with a new password');
			if (password && path.id === user.id) throw refuse('password', 'change your own password in your profile');
			if (password || Object.keys(account).length) needsFresh();
			if (path.id === 'usr_priya' && (body.disabled || (body.role && body.role !== 'admin')))
				throw new Refusal(409, 'this is the last admin who can sign in');
			const next = world.patch(world.db.users, path.id, {
				...rest,
				...(password && { hasPassword: true }),
				...(body.role && body.role !== old.role && { roleFromSso: false })
			});
			if (removePasskeys) forget(world, path.id, user);
			settingsChanged(user, 'user.update', 'user', path.id);
			if (next.disabled) world.releaseOwned(path.id, 'disabled');
			return next;
		},
		deleteUser: ({ path, user }) => {
			if (path.id === 'usr_priya') throw new Refusal(409, 'this is the last admin who can sign in');
			const person = world.editable(world.db.users, path.id);
			const uses = [
				...world.db.rotas.filter((r) => r.members.includes(person.id)).map((r) => `rota ${r.name}`),
				...world.db.escalation
					.filter((p) => p.steps.some((s) => s.targets.some((t) => t.id === person.id)))
					.map((p) => `escalation policy ${p.name}`)
			];
			if (uses.length) throw new Refusal(409, `Remove ${person.name} from ${uses.join(', ')} before deleting their account.`);
			world.remove(world.db.users, path.id);
			settingsChanged(user, 'user.delete', 'user', path.id);
			world.releaseOwned(path.id, 'deleted');
		},
		unlinkSso: ({ path }) => {
			needsFresh();
			world.editable(world.db.users, path.id);
			return world.patch(world.db.users, path.id, { ssoLinked: false, roleFromSso: false });
		},
		listTokens: () =>
			world.db.tokens.map((token) => {
				const maker = world.db.users.find((u) => u.id === token.createdBy);
				const blocked = !maker
					? 'The account that created this token was deleted.'
					: maker.disabled
						? 'The account that created this token is disabled.'
						: maker.role !== 'admin'
							? 'The account that created this token is no longer an admin.'
							: undefined;
				return { ...token, createdBy: maker ? token.createdBy : null, ...(blocked && { blocked }) };
			}),
		createToken: ({ body, user }) => {
			const value = secret('flt');
			const token = {
				id: world.id('tok'),
				name: body.name,
				scope: body.scope,
				hint: value.slice(-3),
				createdBy: user.id,
				createdAt: world.now(),
				expiresAt: body.expiresAt ?? null,
				lastUsedAt: null
			};
			world.db.tokens.unshift(token);
			settingsChanged(user, 'token.create', 'token', token.id);
			return { token, secret: value };
		},
		revokeToken: ({ path }) => world.remove(world.db.tokens, path.id),

		listUptime: ({ query }) => world.db.components.map((c) => uptimeOf(world.db, c, query.days ?? 90, Date.now())),

		// Runners, policy and the responder --------------------------------------------------
		listRunners: () => world.db.runners,
		revokeRunner: ({ path, user }) => {
			world.patch(world.db.runners, path.id, { revokedAt: world.now(), online: false });
			world.audit(me(user), 'runner.revoke', 'runner', path.id);
			world.publish('runner.changed', null, path.id);
		},
		deleteRunner: ({ path, user }) => {
			world.remove(world.db.runners, path.id);
			world.audit(me(user), 'runner.delete', 'runner', path.id);
			world.publish('runner.changed', null, path.id);
		},
		listRunnerTokens: () => world.db.runnerTokens,
		listPolicyRules: () => world.db.policyRules,
		getRequests: () => catalogOf(world),
		putRequests: ({ body }) => {
			for (const s of body.secretStores)
				for (const f of integrations.stores.find((k) => k.kind === s.kind)?.fields ?? fieldsOfPlugin(world, s.kind))
					if (f.type === 'secret') delete s.config[f.name];
			const { installed: _, ...catalog } = body;
			world.db.catalog = catalog;
			return catalogOf(world);
		},
		testSecretStore: () => ['BACKUP_PASSWORD', 'BACKUP_REPORT_URL', 'DEPLOY_READ', 'QUEUE_READ'].map((key) => ({ key })),
		tryRequest: ({ path }) => ({
			output:
				'HTTP 200 in 38 ms\n' +
				({ 'queue-length': 'Waiting: 127', 'photos-jobs': '{"Imports":4,"Thumbnails":127}\nOther fields left out.' }[path.name] ??
					'Status: complete')
		}),
		getGitHubApp: () => world.db.githubApp,
		checkGitHubApp: () => ({
			account: 'harbour',
			permissions: { metadata: 'read', contents: 'read', actions: 'write' },
			repositories: ['harbour/deploy', 'harbour/status'],
			selection: 'selected'
		}),
		disconnectGitHubApp: () => (world.db.githubApp = { ...world.db.githubApp, id: 0, installation: 0, slug: '' }),
		startGitHubApp: () => {
			throw refuse('github', 'Creating an app is unavailable in the demo.');
		},
		convertGitHubApp: () => (world.db.githubApp = { ...world.db.githubApp, id: 24, slug: 'firstline-demo', installation: 0 }),
		installGitHubApp: () => (world.db.githubApp = { ...world.db.githubApp, installation: 307 }),
		listRepositories: () => world.db.repositories,
		getRepository: ({ path }) => world.find(world.db.repositories, path.id),
		createRepository: (req) => saveRepository(req),
		updateRepository: (req) => saveRepository(req, req.path.id),
		deleteRepository: ({ path, user }) => {
			world.editable(world.db.repositories, path.id);
			world.remove(world.db.repositories, path.id);
			settingsChanged(user, 'delete', 'repository', path.id);
		},
		testRepository: async ({ path }) => {
			const repo = world.find(world.db.repositories, path.id);
			await pause(450);
			if (repo.branch === 'missing') throw new Refusal(422, 'The branch “missing” was not found. Check the branch name.');
		},
		listMcpServers: () => world.db.mcpServers,
		deleteMcpServer: ({ path }) => {
			world.editable(world.db.mcpServers, path.id);
			world.remove(world.db.mcpServers, path.id);
			world.publish('settings.changed');
		},
		// Administration ------------------------------------------------------------------------
		getSettings: () => world.db.settings,
		updateSettings: ({ path, body, user }) => {
			world.db.settings = changeSettings(world.db.settings, path.section, body as object);
			settingsChanged(user, `settings.${path.section}`, 'settings', path.section);
			return world.db.settings;
		},
		listSecrets: () => world.db.secrets.toSorted(),
		getPublishStatus: () => world.db.publishStatus,
		listSubscriptions: () => world.db.subscriptions,
		deleteSubscription: ({ path }) => world.remove(world.db.subscriptions, path.id),
		createWebhook: ({ body }) => {
			const subscription = {
				id: world.id('sub'),
				kind: 'webhook' as const,
				target: body.url,
				components: body.components ?? [],
				internal: body.internal ?? false,
				confirmedAt: world.now(),
				createdAt: world.now()
			};
			world.db.subscriptions.unshift(subscription);
			return { subscription, secret: secret('whs') };
		},
		listAudit: ({ query }) => world.db.audit.filter((e) => !query.before || e.seq < query.before).slice(0, query.limit ?? 100)
	};
}
