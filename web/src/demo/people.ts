import { glob } from '../lib/glob.ts';
import { hoursAt, minutesOf } from '../lib/people/hours.ts';
import { countsTogether, standsIn } from '../lib/people/rules.ts';
import { turnAt } from '../lib/people/schedule.ts';
import { asksForTheRest } from '../lib/requests/runners.ts';
import { withApproval } from './approval.ts';
import type { EscalationPolicy, OnCallNow, PolicyRule, ToolSpec, User } from './db.ts';
import { channelKinds, chatApp, fieldsAsked, summaryOf } from './people-channels.ts';
import { free, pause, refuse, secret, sha256 } from './helpers.ts';
import { unlisted } from './listed.ts';
import type { Handlers } from './operations.ts';
import { proposalTool, platformTools, runbackup, runnerTools, storageTools } from './tools.ts';
import { Refusal, type World } from './world.ts';

export interface Call {
	tool: string;
	mode: string;
	runner?: string | undefined;
	args?: Record<string, unknown> | undefined;
	incidentId?: string | undefined;
}

/** The policy engine: first match wins, then the limit, then observe mode. The sentences are the server's. */
export function judge(world: World, { tool: name, mode, runner, args = {}, incidentId }: Call) {
	const spec = name === proposalTool.name ? proposalTool : allTools().find((t) => t.name === name);
	if (!spec) throw refuse('tool', "isn't a tool the responder has now");
	const slugs = incidentId
		? world.incident(incidentId).components.map((c) => world.find(world.db.components, c.componentId).slug)
		: [];
	const acts = spec.class !== 'platform' && spec.class !== 'read';
	const target = spec.targetArg && args[spec.targetArg] ? ` of ${String(args[spec.targetArg])}` : '';
	const what = `${name}${target}${runner ? ` on ${runner}` : ''}`;
	const rule = world.db.policyRules.find(
		(r) =>
			r.enabled &&
			(!r.tools.length || r.tools.some((g) => glob(g, name))) &&
			(!r.classes.length || r.classes.includes(spec.class)) &&
			(!r.runners.length || (!!runner && r.runners.some((g) => glob(g, runner)))) &&
			(!r.components.length || r.components.some((g) => slugs.some((slug) => glob(g, slug)))) &&
			Object.entries(r.args).every(([arg, pattern]) =>
				// An empty pattern means that the argument isn't given, or is empty.
				arg in args ? new RegExp(`^(?:${pattern})$`, 's').test(String(args[arg])) : !pattern
			)
	);
	const notListed = unlisted(
		spec,
		args,
		world.db.runners.find((r) => r.name === runner)
	);
	if (!rule) {
		if (notListed) return { effect: 'ask', why: notListed, ruleId: '' };
		const why = acts ? `No rule covers ${what}, so a person has to approve it.` : 'No rule covers this, and looking is allowed.';
		return { effect: acts ? 'ask' : 'allow', why, ruleId: '' };
	}
	const effect = (mode === 'autonomous' && rule.autonomousEffect) || rule.effect;
	if (effect === 'allow' && !standsIn(rule, name)) {
		const why =
			name === proposalTool.name ? 'A signed-in admin must approve this exact change.' : 'A person must approve each command.';
		return { effect: 'ask', why, ruleId: rule.id };
	}
	if (effect === 'allow' && notListed && !saysExactly(rule, spec)) return { effect: 'ask', why: notListed, ruleId: rule.id };
	if (mode === 'observe' && acts && effect === 'allow') {
		const why = 'The responder is in observe mode, so a person approves every action first.';
		return { effect: 'ask', why, ruleId: rule.id };
	}
	const verb = { allow: 'allows', ask: 'needs a person to approve', deny: "doesn't allow" }[effect];
	// The rule stood in for a person, so it's named even if it has a reason.
	if (effect === 'allow' && (notListed || countsTogether({ tools: [name] })))
		return { effect, why: `The rule “${rule.name}” allows ${what} without asking.`, ruleId: rule.id };
	return { effect, why: rule.reason || `The rule “${rule.name}” ${verb} ${what}.`, ruleId: rule.id };
}

/** Whether a rule names the tool, the hosts and what it acts on. Only then it counts for what a host doesn't list. */
const saysExactly = (rule: PolicyRule, { name, targetArg }: Pick<ToolSpec, 'name' | 'targetArg'>) =>
	rule.tools.includes(name) &&
	!rule.tools.some((tool) => /[*?[]/.test(tool)) &&
	!rule.classes.length &&
	rule.runners.length > 0 &&
	(!targetArg || targetArg in rule.args);

function allTools(): ToolSpec[] {
	return [...platformTools, ...runnerTools, runbackup, ...storageTools];
}

type Operations =
	| 'updateMe'
	| 'getOnCall'
	| 'createRota'
	| 'updateRota'
	| 'deleteRota'
	| 'addRotaOverride'
	| 'deleteRotaOverride'
	| 'createEscalation'
	| 'updateEscalation'
	| 'deleteEscalation'
	| 'linkChat'
	| 'findChatRooms'
	| 'startPairing'
	| 'cancelPairing'
	| 'listChannelKinds'
	| 'getWebPushKey'
	| 'listChannels'
	| 'createChannel'
	| 'updateChannel'
	| 'deleteChannel'
	| 'testChannel'
	| 'sendPasskeyLink'
	| 'planNightTest'
	| 'cancelNightTest'
	| 'createRunnerToken'
	| 'withdrawRunnerToken'
	| 'replacePolicyRules'
	| 'testPolicy'
	| 'listToolCalls'
	| 'listTools'
	| 'getResponder'
	| 'installClaudeCode'
	| 'testResponder'
	| 'createMcpServer'
	| 'updateMcpServer'
	| 'listMcpServerTools'
	| 'putSecret'
	| 'deleteSecret'
	| 'publishNow';

/** The half of the API that's about people, paging and what the responder may do. */
export function people(world: World): Pick<Handlers, Operations> {
	const me = (user: User) => ({ kind: 'user' as const, id: user.id });
	const stamp = () => ({ createdAt: world.now(), updatedAt: world.now() });
	const changed = (user: User, action: string, kind: string, id: string, data: object = {}) => {
		world.audit(me(user), action, kind, id, data);
		world.publish('settings.changed', null, id, { kind });
	};

	// On call -----------------------------------------------------------------

	const reaching = (policy: EscalationPolicy): OnCallNow => {
		const now = Date.now();
		const { users, rotas, rotaOverrides, channels } = world.db;
		const steps = policy.steps.map((step) => {
			const seen = new Set<string>();
			return {
				people: step.targets.flatMap((target) => {
					const rota = target.kind === 'rota' ? rotas.find((r) => r.id === target.id) : undefined;
					const userId = target.kind === 'rota' ? rota && turnAt(rota, rotaOverrides, now)?.userId : target.id;
					const person = users.find((u) => u.id === userId && !u.disabled);
					if (!person || seen.has(person.id)) return [];
					seen.add(person.id);
					const hours = hoursAt(person.hours, person.timezone, now);
					return [
						{
							userId: person.id,
							viaRotaId: rota?.id ?? null,
							inHours: hours.open,
							nextHours: hours.open || hours.changes === null ? null : new Date(hours.changes).toISOString(),
							channels: channels.filter((c) => c.userId === person.id && c.enabled && !c.urgentOnly).length,
							urgentChannels: channels.filter((c) => c.userId === person.id && c.enabled).length
						}
					];
				})
			};
		});
		const everyone = steps.flatMap((step) => step.people);
		const back = everyone.flatMap((person) => person.nextHours ?? []).sort()[0];
		return { policyId: policy.id, heldUntil: everyone.some((person) => person.inHours) ? null : (back ?? null), steps };
	};

	const checkRota = (body: { timezone: string; members: string[] }) => {
		try {
			new Intl.DateTimeFormat('en', { timeZone: body.timezone });
		} catch {
			throw refuse('timezone', 'use a known time zone');
		}
	};
	const checkPolicy = (body: { steps: { waitMinutes: number; targets: unknown[] }[] }) => {
		if (body.steps.some((step) => step.waitMinutes < 1 || !step.targets.length))
			throw refuse('steps', 'each step needs a target and a positive wait in minutes');
	};
	const onlyDefault = (isDefault: boolean | undefined) => {
		if (!isDefault) return;
		if (world.db.escalation.some((p) => p.isDefault && p.managed))
			throw new Refusal(409, 'this comes from your config files, so change it there');
		world.db.escalation = world.db.escalation.map((p) => ({ ...p, isDefault: false }));
	};

	// Channels ----------------------------------------------------------------

	const mine = (user: User, ownerId: string) => {
		if (user.role !== 'admin' && user.id !== ownerId) throw new Refusal(403, 'not allowed');
	};
	const asked = (kind: string, given: Record<string, string>) => {
		const fields = fieldsAsked(kind, given);
		if (!fields) throw refuse('config', 'use the settings of only one way to connect it');
		return fields;
	};
	const checkConfig = (kind: string, config: unknown) => {
		if (kind === 'webpush') return;
		const given = (config ?? {}) as Record<string, string>;
		for (const field of asked(kind, given)) {
			const value = given[field.name]?.trim() ?? '';
			if (field.required && !value) throw refuse(field.name, 'is required');
			if (value && field.type === 'phone' && !/^\+[1-9]\d{6,14}$/.test(value))
				throw refuse(field.name, 'include the country code starting with +');
			if (value && field.type === 'url' && !/^https?:\/\/\S+$/.test(value))
				throw refuse(field.name, 'use an HTTP or HTTPS address without credentials');
			if (value && field.type === 'email' && !/^\S+@\S+$/.test(value)) throw refuse(field.name, 'use a valid email address');
		}
		if (kind === 'ntfy' && !/^[\w-]{1,64}$/.test(given['topic'] ?? ''))
			throw refuse('topic', 'use letters, digits, underscores or hyphens');
		if (kind === 'ntfy' && given['token'] && given['username']) throw refuse('config', 'use a token or a username and password');
	};
	function chatSettings(kind: string, config: unknown) {
		const given = (config ?? {}) as Record<string, string>;
		const options = asked(kind, given)
			.filter((f) => f.type === 'boolean')
			.map((f) => [f.name, given[f.name] ?? f.default ?? 'false']);
		return options.length ? { chatOptions: Object.fromEntries(options) as Record<string, string> } : {};
	}
	/** When whoever opened the link to a bot has done there what it asks for. */
	let linkedAt = 0;

	// The responder -----------------------------------------------------------

	const setEngine = (name: string | undefined, changes: object) => {
		world.db.responder = {
			...world.db.responder,
			engines: world.db.responder.engines.map((e) => (!name || e.name === name ? { ...e, ...changes } : e))
		};
		world.publish('settings.changed', null, 'responder', { kind: 'responder' });
	};
	const checkMcp = (body: { slug: string; url: string }) => {
		if (body.slug.startsWith('script')) throw refuse('slug', "can't start with script, which is how runners' scripts are named");
		if (!/^https?:\/\/\S+$/.test(body.url)) throw refuse('url', 'must be an http or https address');
	};

	return {
		updateMe: ({ user, body }) => {
			for (const window of body.hours ?? []) {
				if (!window.days.length) throw refuse('hours', 'choose at least one day for each window');
				if (minutesOf(window.start) === undefined || minutesOf(window.end) === undefined)
					throw refuse('hours', 'use HH:MM times, with 24:00 allowed only as an end time');
			}
			const files = user.managedFields;
			if (
				(files.name && body.name !== undefined) ||
				(files.timezone && body.timezone !== undefined) ||
				(files.hours && body.hours)
			)
				throw new Refusal(409, 'this comes from your config files, so change it there');
			const next = world.patch(world.db.users, user.id, body);
			changed(user, 'user.update', 'user', user.id);
			return next;
		},

		getOnCall: () => {
			const { rotas, rotaOverrides, escalation, users } = world.db;
			const admins = users.filter((u) => u.role === 'admin' && !u.disabled).map((u) => ({ kind: 'user' as const, id: u.id }));
			const now = escalation.map(reaching);
			if (!escalation.some((p) => p.isDefault)) {
				const every = { ...stamp(), id: '', slug: '', name: '', isDefault: true, repeat: 2, managed: false };
				now.unshift(reaching({ ...every, steps: [{ targets: admins, waitMinutes: 5 }] }));
			}
			return { rotas, overrides: rotaOverrides.filter((o) => o.endsAt > world.now()), policies: escalation, now };
		},
		createRota: ({ body, user }) => {
			checkRota(body);
			const made = { ...body, id: world.id('rot'), slug: free(world.db.rotas, body.slug), managed: false, ...stamp() };
			world.db.rotas.push(made);
			changed(user, 'rota.put', 'rota', made.id);
			return made;
		},
		updateRota: ({ path, body, user }) => {
			world.editable(world.db.rotas, path.id);
			checkRota(body);
			free(world.db.rotas, body.slug, path.id);
			const next = world.patch(world.db.rotas, path.id, body);
			changed(user, 'rota.put', 'rota', path.id);
			return next;
		},
		deleteRota: ({ path, user }) => {
			const rota = world.editable(world.db.rotas, path.id);
			const uses = world.db.escalation.filter((p) => p.steps.some((s) => s.targets.some((t) => t.id === path.id)));
			if (uses.length)
				throw new Refusal(409, `Take ${rota.name} out of the escalation policy ${uses.map((p) => p.name).join(', ')} first.`);
			world.remove(world.db.rotas, path.id);
			world.db.rotaOverrides = world.db.rotaOverrides.filter((o) => o.rotaId !== path.id);
			changed(user, 'rota.delete', 'rota', path.id);
		},
		addRotaOverride: ({ path, body, user }) => {
			if (body.endsAt <= body.startsAt) throw refuse('endsAt', 'must be after the start');
			world.editable(world.db.rotas, path.id);
			const made = { ...body, id: world.id('ovr'), rotaId: path.id, createdAt: world.now() };
			world.db.rotaOverrides.push(made);
			world.db.rotaOverrides.sort((a, b) => a.startsAt.localeCompare(b.startsAt));
			changed(user, 'rota_override.add', 'rota_override', made.id);
			return made;
		},
		deleteRotaOverride: ({ path, user }) => {
			world.remove(world.db.rotaOverrides, path.id);
			changed(user, 'rota_override.delete', 'rota_override', path.id);
		},
		createEscalation: ({ body, user }) => {
			checkPolicy(body);
			free(world.db.escalation, body.slug);
			onlyDefault(body.isDefault);
			const made = { ...body, id: world.id('esc'), isDefault: body.isDefault ?? false, managed: false, ...stamp() };
			world.db.escalation.push(made);
			changed(user, 'escalation.put', 'escalation', made.id);
			return made;
		},
		updateEscalation: ({ path, body, user }) => {
			world.editable(world.db.escalation, path.id);
			checkPolicy(body);
			free(world.db.escalation, body.slug, path.id);
			onlyDefault(body.isDefault);
			const next = world.patch(world.db.escalation, path.id, { ...body, isDefault: body.isDefault ?? false });
			changed(user, 'escalation.put', 'escalation', path.id);
			return next;
		},
		deleteEscalation: ({ path, user }) => {
			world.editable(world.db.escalation, path.id);
			const using = world.db.components.filter((c) => c.escalationPolicyId === path.id).map((c) => c.name);
			if (using.length) throw new Refusal(409, `Change the escalation policy for ${using.join(', ')} first.`);
			if (world.db.pages.some((p) => p.policyId === path.id && (p.status === 'active' || p.status === 'held')))
				throw new Refusal(409, 'A live page uses this escalation policy. Acknowledge the page first.');
			world.remove(world.db.escalation, path.id);
			changed(user, 'escalation.delete', 'escalation', path.id);
		},

		linkChat: ({ body }) => {
			const chat = chatApp(body.kind);
			if (body.code) return { link: '', text: '', code: '', account: Date.now() > linkedAt ? chat.account : '' };
			linkedAt = Date.now() + (chat.sends ? 5_000 : 0); // so there's time to see what to send
			const code = secret('link').replace('_', '');
			return { link: 'https://example.invalid/start', text: chat.sends ? code : '', code, account: '' };
		},
		findChatRooms: ({ body }) => {
			const { rooms, add } = chatApp(body.kind);
			return { rooms: [...rooms], add };
		},
		startPairing: () => ({
			link: 'firstline://pair?code=demo&server=https%3A%2F%2Ffirstline.example.com&v=1',
			expiresAt: new Date(Date.now() + 600_000).toISOString()
		}),
		cancelPairing: () => undefined,
		listChannelKinds: () => channelKinds,
		getWebPushKey: () => ({ key: 'BEl62iUYgUivxIkv69yViEuiBIa-Ib9-SkvMeAtA3LFgDzkrxZJjSgSnfckjBJuBkr3qBUYIHBQFLXYp5Nksh8U' }),
		listChannels: ({ path, user }) => {
			mine(user, path.id);
			return world.db.channels.filter((c) => c.userId === path.id).toSorted((a, b) => a.position - b.position);
		},
		createChannel: async ({ path, body, user }) => {
			mine(user, path.id);
			checkConfig(body.kind, body.config);
			const { endpoint } = (body.config ?? {}) as { endpoint?: string };
			const made = {
				...{ id: world.id('chn'), userId: path.id, kind: body.kind, name: body.name, summary: summaryOf(body.kind, body.config) },
				...{ position: body.position ?? 0, urgentOnly: body.urgentOnly ?? false, enabled: body.enabled ?? true },
				...{ managed: false, testedAt: null, lastError: '', ...stamp() },
				...chatSettings(body.kind, body.config),
				...(body.kind === 'webpush' && endpoint && { endpointHash: await sha256(endpoint) })
			};
			world.db.channels.push(made);
			changed(user, 'channel.put', 'channel', made.id);
			return made;
		},
		updateChannel: ({ path, body, user }) => {
			const { config, linkCode, ...rest } = body;
			const found = world.find(world.db.channels, path.id);
			// Who a group is linked to isn't in the config files, so that can change.
			const channel = found.managed && linkCode && !config ? found : world.editable(world.db.channels, path.id);
			mine(user, channel.userId);
			if (linkCode) {
				if (user.id !== channel.userId) throw new Refusal(403, 'not allowed');
				delete channel.unlinked;
				if (channel.managed) {
					changed(user, 'channel.put', 'channel', path.id);
					return channel;
				}
			}
			const switches = config && channel.chatOptions && Object.keys(config).every((k) => k in channel.chatOptions!);
			if (config && !switches) checkConfig(channel.kind, config);
			const fresh = config
				? {
						...{ lastError: '', summary: switches ? channel.summary : summaryOf(channel.kind, config), testedAt: null },
						// Switches alone leave the others as they are.
						...chatSettings(channel.kind, switches ? { ...channel.chatOptions, ...config } : config)
					}
				: {};
			const next = world.patch(world.db.channels, path.id, { ...rest, ...fresh });
			changed(user, 'channel.put', 'channel', path.id);
			return next;
		},
		deleteChannel: ({ path, user }) => {
			const channel = world.editable(world.db.channels, path.id);
			mine(user, channel.userId);
			world.remove(world.db.channels, path.id);
			changed(user, 'channel.delete', 'channel', path.id);
		},
		testChannel: async ({ path, user }) => {
			const channel = world.find(world.db.channels, path.id);
			mine(user, channel.userId);
			await pause(900);
			world.patch(world.db.channels, path.id, { testedAt: world.now() });
			if (channel.lastError) throw refuse('channel', channel.lastError);
		},
		sendPasskeyLink: ({ path, user }) => mine(user, world.find(world.db.channels, path.id).userId),
		planNightTest: ({ path, user }) => {
			const channel = world.find(world.db.channels, path.id);
			mine(user, channel.userId);
			const later = world.patch(world.db.channels, path.id, {
				nightTestAt: new Date(Date.now() + 2 * 3_600_000).toISOString()
			});
			world.publish('settings.changed', null, path.id);
			return later;
		},
		cancelNightTest: ({ path, user }) => {
			const channel = world.find(world.db.channels, path.id);
			mine(user, channel.userId);
			delete channel.nightTestAt;
			world.publish('settings.changed', null, path.id);
		},

		// Runners, policy and the responder -------------------------------------

		createRunnerToken: ({ body, user }) => {
			if (world.db.runners.some((r) => r.name === body.name)) throw refuse('name', 'is taken by another runner');
			const value = secret('flr');
			const token = {
				...{ id: world.id('rtk'), name: body.name, labels: body.labels ?? {}, runnerId: null, createdBy: user.id },
				...{ createdAt: world.now(), expiresAt: new Date(Date.now() + (body.ttlMinutes ?? 60) * 60_000).toISOString() },
				usedAt: null
			};
			world.db.runnerTokens.unshift(token);
			world.audit(me(user), 'runner.token', 'runner_token', token.id);
			setTimeout(() => {
				const left = world.db.runnerTokens.find((t) => t.id === token.id);
				if (!left || left.usedAt || left.expiresAt <= world.now()) return;
				if (world.db.runners.some((r) => r.name === body.name)) return;
				const id = world.id('run');
				world.db.runners.push({
					...{
						id,
						name: body.name,
						labels: token.labels,
						tools: runnerTools.filter((t) => t.class === 'read'),
						version: '0.4.0'
					},
					...{ os: 'linux', arch: 'amd64', online: true, connectedAt: world.now(), lastSeenAt: world.now() },
					...{ revokedAt: null, createdAt: world.now() }
				});
				world.patch(world.db.runnerTokens, token.id, { usedAt: world.now(), runnerId: id });
				world.audit({ kind: 'system' }, 'runner.enroll', 'runner', id);
				world.publish('runner.changed', null, id);
			}, 9_000);
			return {
				token,
				secret: value,
				command: `docker run -d --name firstline-runner --restart unless-stopped \\\n  -v /var/run/docker.sock:/var/run/docker.sock \\\n  -v firstline-runner:/data \\\n  -e FIRSTLINE_RUNNER_URL=https://firstline.harbourlane.example \\\n  -e FIRSTLINE_RUNNER_TOKEN=${value} \\\n  ghcr.io/zackpollard/firstline:0.27.0 runner`
			};
		},
		withdrawRunnerToken: ({ path, user }) => {
			if (world.find(world.db.runnerTokens, path.id).usedAt)
				throw new Refusal(409, 'A runner has already used this enrolment token.');
			world.remove(world.db.runnerTokens, path.id);
			world.audit(me(user), 'runner_token.withdraw', 'runner_token', path.id);
			world.publish('runner.changed');
		},
		replacePolicyRules: ({ body, user }) => {
			const before = world.db.policyRules;
			if (before.some((r) => r.managed)) throw new Refusal(409, 'this comes from your config files, so change it there');
			world.db.policyRules = (body ?? []).map((r, position) => {
				for (const pattern of Object.values(r.args ?? {})) {
					try {
						new RegExp(pattern);
					} catch {
						throw refuse('args', `${pattern} isn't a pattern that can be read`);
					}
				}
				return {
					...{ tools: [], runners: [], components: [], args: {}, autonomousEffect: null, maxPerIncident: null, reason: '' },
					...{ enabled: true, ...r, classes: (r.classes ?? []) as ToolSpec['class'][] },
					...{ id: before.some((old) => old.id === r.id) ? r.id! : world.id('pol'), position, managed: false, ...stamp() }
				};
			});
			changed(user, 'policy.replace', 'policy', '');
			return world.db.policyRules;
		},
		testPolicy: ({ body }) => {
			const { runner, reason: _, incident: __, ...args } = (body.args ?? {}) as Record<string, unknown>;
			return judge(world, { ...body, args, runner: runner ? String(runner) : undefined });
		},
		listToolCalls: ({ query }) => {
			const before = query.before ? new Date(query.before).toISOString() : '9';
			const calls = world.db.toolCalls.toSorted((a, b) => b.requestedAt.localeCompare(a.requestedAt));
			return calls
				.filter((c) => c.requestedAt < before)
				.slice(0, query.limit ?? 100)
				.map((c) => withApproval(c, world.db.runners));
		},
		listTools: () => {
			const online = world.db.runners.filter((r) => r.online);
			// The server adds which host to ask, from the runners that are connected and offer the tool.
			return allTools().flatMap((spec) => {
				const { properties, required } = spec.schema as { properties: object; required: string[] };
				const acts = spec.class !== 'read' && spec.class !== 'platform';
				const asks =
					runnerTools.includes(spec) && online.some((r) => asksForTheRest(r) && r.tools.some((t) => t.name === spec.name));
				const added = {
					...(acts && {
						reason: { type: 'string', minLength: 1, maxLength: 1000, description: 'Why this is the right thing to do now' }
					}),
					...(!acts &&
						asks && {
							reason: {
								...{ type: 'string', minLength: 1, maxLength: 1000 },
								description: "Only for something that isn't on the host's list: why you need it."
							}
						}),
					incident: { type: 'integer', minimum: 1, description: 'The number of the incident this is for' }
				};
				const withAdded = (extra: object = {}) => ({
					...spec,
					schema: {
						...(spec.schema as object),
						properties: { ...extra, ...properties, ...added },
						required: [...Object.keys(extra), ...required, ...(acts ? ['reason', 'incident'] : [])]
					}
				});
				if (platformTools.includes(spec) || storageTools.includes(spec)) return [withAdded()];
				const on = online.filter((r) => r.tools.some((t) => t.name === spec.name)).map((r) => r.name);
				if (!on.length) return [];
				return [withAdded({ runner: { type: 'string', enum: on, description: 'The host to run it on' } })];
			});
		},

		getResponder: () => {
			if (world.db.responder.offAt) return world.db.responder;
			const { engine: name, enabled } = world.db.settings.responder;
			const engine = world.db.responder.engines.find((e) => e.name === name);
			const problem = !enabled
				? 'The responder is turned off in the settings.'
				: !engine
					? `This version of Firstline has no engine called ${name}.`
					: engine.installing
						? `${engine.title} is being installed.`
						: !engine.installed
							? `${engine.title} isn't installed.`
							: !engine.signedIn
								? `${engine.title} isn't signed in.`
								: '';
			return { ...world.db.responder, ready: !problem, ...(problem && { problem }) };
		},
		installClaudeCode: ({ user }) => {
			if (world.db.responder.engines.some((e) => e.installing)) throw new Refusal(409, "it's already being installed");
			world.audit(me(user), 'responder.install', 'engine', 'claude-code');
			const lines = [
				'Setting up Claude Code 2.1.353 in /data/claude',
				'Fetching the installer from claude.ai',
				'Downloading claude 2.1.353 for linux-x64',
				'  42 MB of 187 MB',
				'  118 MB of 187 MB',
				'  187 MB of 187 MB',
				'Checking the download',
				'Claude Code 2.1.353 is installed.'
			];
			lines.forEach((_, i) =>
				setTimeout(() => {
					const done = i === lines.length - 1;
					setEngine('claude-code', {
						installing: !done,
						installLog: `${lines.slice(0, i + 1).join('\n')}\n`,
						...(done && { installed: true, version: '2.1.353' })
					});
				}, i * 1_100)
			);
		},
		testResponder: async () => {
			await pause(1_800);
			const engine = world.db.responder.engines.find((e) => e.name === world.db.settings.responder.engine)!;
			if (!engine.installed || !engine.signedIn) throw new Refusal(422, `${engine.title} isn't ready yet.`);
			return { reply: "I'm here and ready to take incidents." };
		},

		createMcpServer: ({ body, user }) => {
			checkMcp(body);
			const { headers: _, ...rest } = body;
			const made = {
				...rest,
				...{ id: world.id('mcp'), slug: free(world.db.mcpServers, body.slug), readTools: body.readTools ?? [] },
				...{ enabled: body.enabled ?? true, managed: false, lastError: '', ...stamp() }
			};
			world.db.mcpServers.push(made);
			changed(user, 'mcp.put', 'mcp_server', made.id);
			return made;
		},
		updateMcpServer: ({ path, body, user }) => {
			const old = world.editable(world.db.mcpServers, path.id);
			checkMcp(body);
			free(world.db.mcpServers, body.slug, path.id);
			const { headers, ...rest } = body;
			if (!headers && new URL(old.url).host !== new URL(body.url).host)
				throw refuse('headers', 'were given for another address, so enter them again');
			const next = world.patch(world.db.mcpServers, path.id, { ...rest, lastError: '' });
			changed(user, 'mcp.put', 'mcp_server', path.id);
			return next;
		},
		listMcpServerTools: async ({ path }) => {
			await pause(500);
			const server = world.find(world.db.mcpServers, path.id);
			if (server.slug === 'storage') return storageTools;
			throw new Refusal(422, `${server.name} can't be used: ${server.lastError || 'nothing answers at that address'}`);
		},

		putSecret: ({ path, user }) => {
			world.db.secrets = [...new Set([...world.db.secrets, path.name])];
			if (path.name === 'anthropic_api_key') setEngine(undefined, { signedIn: true, signInMethod: 'api_key' });
			changed(user, 'secret.put', 'secret', path.name);
		},
		deleteSecret: ({ path, user }) => {
			if (!world.db.secrets.includes(path.name)) throw new Refusal(404, 'not found');
			if (path.name === 'smtp_password') throw refuse('name', 'is set in the environment, so change it there');
			world.db.secrets = world.db.secrets.filter((name) => name !== path.name);
			if (path.name === 'anthropic_api_key') setEngine(undefined, { signedIn: false, signInMethod: '' });
			changed(user, 'secret.delete', 'secret', path.name);
		},
		publishNow: async ({ user }) => {
			await pause(900);
			world.db.publishStatus = world.db.settings.publish.targets
				.filter((t) => t.enabled)
				.map(({ id, secretName, kind }) => {
					const missing = kind !== 'directory' && !world.db.secrets.includes(secretName ?? '');
					const before = world.db.publishStatus.find((s) => s.targetId === id);
					const error = missing ? `there's no stored secret called ${secretName || 'nothing'}` : '';
					return {
						targetId: id,
						lastAttempt: world.now(),
						lastSuccess: error ? (before?.lastSuccess ?? null) : world.now(),
						lastError: error
					};
				});
			world.publish('settings.changed', null, 'publish', { kind: 'publish', by: user.id });
		}
	};
}

/** Takes the responder back to before anyone set it up, for trying that out. */
export function forgetResponder(world: World) {
	world.db.secrets = world.db.secrets.filter((name) => name !== 'anthropic_api_key');
	world.db.responder = {
		...world.db.responder,
		engines: world.db.responder.engines.map((e) => ({
			...e,
			...{ installed: e.name !== 'claude-code', installing: false, signedIn: false, signInMethod: '' },
			...(e.name === 'claude-code' && { installLog: '', version: '' })
		}))
	};
	world.publish('settings.changed', null, 'responder');
}
