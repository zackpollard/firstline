import { madeByUs } from '../lib/config/checks.ts';
import { argumentText, escapePattern } from '../lib/needs/collect.ts';
import { patternProblem } from '../lib/room/grant.ts';
import { holdsOpen } from '../lib/room/incident.ts';
import { likelyCause } from '../lib/room/affected.ts';
import { forbiddenPhrase, joinNames } from '../lib/room/public.ts';
import { needsAdmin, roomCall, withApproval } from './approval.ts';
import type { Actor, Incident, OnCall, Page, PageBody, PageDelivery, PageReason, User } from './db.ts';
import { pause, refuse } from './helpers.ts';
import { unlisted } from './listed.ts';
import type { Handlers, Story } from './operations.ts';
import { judge } from './people.ts';
import { openSuggestions, suggestionsOf } from './suggestions.ts';
import { platformTools, runbackup, runnerTools, storageTools } from './tools.ts';
import { reckon, Refusal, type World } from './world.ts';

type Operations =
	| 'getOverview'
	| 'getWaiting'
	| 'listIncidents'
	| 'openIncident'
	| 'getIncident'
	| 'updateIncident'
	| 'setIncidentStatus'
	| 'mergeIncidents'
	| 'separateIncident'
	| 'reopenIncident'
	| 'setIncidentOwner'
	| 'setIncidentComponent'
	| 'postUpdate'
	| 'editUpdate'
	| 'addNote'
	| 'setPostmortem'
	| 'getTimeline'
	| 'getRoom'
	| 'correctOutcome'
	| 'listRepositoryChanges'
	| 'listMessages'
	| 'sendMessage'
	| 'startRun'
	| 'stopRun'
	| 'answerQuestion'
	| 'getToolCall'
	| 'decideToolCall'
	| 'deleteGrant'
	| 'runTool'
	| 'pageSomeone'
	| 'ackPage';

const ranks = { minor: 1, major: 2, critical: 3 };

/** Incidents and what happens in their rooms, with the server's rules and in its words. */
export function room(world: World, story: Story, onCall: (user: User) => OnCall | Promise<OnCall>): Pick<Handlers, Operations> {
	const me = (user: User) => ({ kind: 'user' as const, id: user.id });

	function proposals(id: string, user: User) {
		return world.db.proposals
			.filter((p) => world.db.toolCalls.some((c) => c.id === p.id && c.incidentId === id))
			.map(({ diff, ...change }) => (user.role === 'admin' && diff ? { ...change, diff } : change));
	}
	/** The last word on it since it last opened. */
	const practiced = (id: string) => {
		const { activeSince } = world.incident(id);
		const marks = world.db.timeline.filter((e) => e.incidentId === id && e.createdAt >= activeSince);
		return marks.map((e) => (e.data as { practice?: boolean }).practice).findLast((v) => v !== undefined) === true;
	};
	const waiting = () => ({
		approvals: world.db.toolCalls.filter((c) => c.status === 'pending_approval').map((c) => withApproval(c, world.db.runners)),
		questions: world.db.questions.filter((q) => q.status === 'open'),
		suggestions: openSuggestions(world.db),
		// The newest page of each open incident, unless someone has it, with the messages of the round that's going on.
		pages: world.db.incidents
			.filter((i) => i.status !== 'resolved')
			.flatMap((i) => {
				const page = world.latestPage(i);
				if (!page || !['held', 'active', 'exhausted'].includes(page.status)) return [];
				const { deliveries = [], ...rest } = page;
				const now = deliveries.filter((d) => d.round === page.round);
				return [{ ...rest, ...(now.length && { deliveries: now }) }];
			})
	});
	const open = (id: string, refusal: string) => {
		const incident = world.incident(id);
		if (incident.status === 'resolved') throw new Refusal(409, refusal);
		return incident;
	};
	const firstUpdate = (incident: Incident) => {
		const names = incident.components.flatMap((part) => {
			const component = world.find(world.db.components, part.componentId);
			return component.public && part.impact !== 'none' ? [component.name] : [];
		});
		return `We're investigating a problem${names.length ? ` with ${joinNames(names)}` : ''}.`;
	};
	// Text written while an incident is internal becomes a note, and never goes public.
	const tellPublic = (by: Actor, incident: Incident, body: string) => {
		if (incident.public) world.postUpdate(by, incident, body);
		else world.note(incident.id, 'note', by, 'Internal note', body);
	};

	/** Nobody may write a word that must never go public, people included. */
	const sayable = (field: string, text: string | undefined) => {
		const word = text && forbiddenPhrase(text, world.db.settings.statusPage.neverSay);
		if (word) throw refuse(field, `it contains "${word}", which must never go public`);
	};
	/** A new page goes through the policy of what's most likely the cause, or the default one. */
	const policyFor = (incident: Incident, now: OnCall): string => {
		const cause = world.db.components.find((c) => c.id === likelyCause(incident.components)?.componentId);
		return cause?.escalationPolicyId ?? now.policies.find((p) => p.isDefault)?.id ?? '';
	};

	const inMinutes = (count: number) => new Date(Date.now() + count * 60_000).toISOString();
	/** Sends a page to whoever the first step of its policy reaches that has anybody now. The next one's turn is later. */
	const send = (page: Page, now: OnCall): Page => {
		const waits = now.policies.find((p) => p.id === page.policyId)?.steps ?? [];
		for (const [step] of now.now.find((n) => n.policyId === page.policyId)?.steps.entries() ?? []) {
			const sent = messages(page, now, step);
			if (!sent.length) continue;
			const deliveries = [...(page.deliveries ?? []), ...sent];
			return { ...page, step, nextAt: inMinutes(waits[step]?.waitMinutes ?? 5), deliveries };
		}
		// That round told nobody, so the next one comes after a pause.
		return { ...page, step: 0, round: page.round + 1, nextAt: inMinutes(2) };
	};
	const messages = (page: Page, now: OnCall, step: number): PageDelivery[] => {
		const people = (now.now.find((n) => n.policyId === page.policyId)?.steps[step]?.people ?? []).filter(
			(p) => page.urgency === 'urgent' || (p.channels > 0 && p.inHours)
		);
		return [...new Set(people.map((p) => p.userId))].flatMap((userId) =>
			world.db.channels
				.filter((c) => c.userId === userId && c.enabled && (page.urgency === 'urgent' || !c.urgentOnly))
				.map((channel) => ({
					id: world.id('dlv'),
					pageId: page.id,
					userId,
					channelId: channel.id,
					channelKind: channel.kind,
					step,
					round: page.round,
					status: channel.lastError ? ('failed' as const) : ('sent' as const),
					attempts: channel.lastError ? 4 : 1,
					nextAttemptAt: null,
					error: channel.lastError,
					createdAt: world.now(),
					sentAt: channel.lastError ? null : world.now(),
					arrivedAt: null,
					ackedAt: null
				}))
		);
	};

	async function pageFor(incident: Incident, user: User, body: PageBody, requests?: PageReason[]) {
		const reasons: PageReason[] = requests ?? [{ kind: 'requested', text: body.text, at: world.now() }];
		const now = await onCall(user);
		const last = requests
			? world.latestPage(incident)
			: world.db.pages.find((p) => p.incidentId === incident.id && (p.status === 'active' || p.status === 'held'));
		let live = last?.status === 'active' || last?.status === 'held' ? last : undefined;
		let exhausted = last?.status === 'exhausted' ? last : undefined;
		if (requests && live && (live.deliveries?.length || live.policyId !== policyFor(incident, now))) {
			exhausted = world.patch(world.db.pages, live.id, { status: 'exhausted', endedAt: world.now(), nextAt: null });
			live = undefined;
		}
		const urgent = body.urgent || (live ?? exhausted)?.urgency === 'urgent';
		const policyId = live?.policyId ?? policyFor(incident, now);
		const held = now.now.find((n) => n.policyId === policyId)?.heldUntil ?? null;
		let page: Page = live
			? {
					...live,
					reasons: [...live.reasons, ...reasons],
					...(requests && { body: live.body + '\n' + body.text }),
					urgency: urgent ? 'urgent' : 'normal',
					updatedAt: world.now()
				}
			: {
					...{ id: world.id('pag'), incidentId: incident.id, policyId },
					urgency: urgent ? 'urgent' : 'normal',
					status: urgent || !held ? 'active' : 'held',
					...{
						title: incident.title,
						body: exhausted ? exhausted.body + '\n' + body.text : body.text,
						reasons: [...(exhausted?.reasons ?? []), ...reasons],
						step: 0,
						round: 0,
						roundsLeft: 2,
						leadUserId: null
					},
					nextAt: held,
					...{ ackedAt: null, ackedBy: null, remindedAt: null, endedAt: null, deliveries: [] },
					...{ createdAt: world.now(), updatedAt: world.now() }
				};
		const restarts = live !== undefined && urgent && live.urgency !== 'urgent';
		if (restarts) page = { ...page, status: 'active', round: page.round + 1, step: 0 };
		const title = body.urgent ? 'Someone is needed urgently' : 'Someone is needed';
		world.note(incident.id, 'page', requests ? world.system : me(user), title, body.text, { pageId: page.id });
		if (page.status === 'active' && (!live || restarts)) page = send(page, now);
		if (requests && !live) world.db.pages.unshift(page);
		else world.db.pages = live ? world.db.pages.map((p) => (p.id === page.id ? page : p)) : [...world.db.pages, page];
		world.publish('page.changed', incident.id, page.id);
		return page;
	}

	return {
		correctOutcome: ({ path, body }) => {
			if (path.id !== world.db.attempt.callId) throw new Refusal(404, 'No attempt for this call.');
			world.db.attempt.outcome = body.outcome;
			world.db.attempt.reason = 'Corrected by a person';
		},
		getOverview: ({ user }) => ({
			learned: world.db.experience[0]?.lines ?? [],
			configProblem: user.role === 'admin' ? world.db.configProblem : '',
			status: world.overallStatus(),
			components: world.db.components,
			groups: world.db.groups,
			incidents: world.db.incidents.filter((i) => i.status !== 'resolved'),
			recent: world.db.incidents
				.filter((i) => i.resolvedAt && Date.now() - Date.parse(i.resolvedAt) < 7 * 86_400_000)
				.slice(0, 10),
			maintenance: world.db.maintenance.filter((m) => m.status === 'active' || m.status === 'scheduled'),
			liveRuns: world.db.runs.filter((r) => !r.endedAt),
			waiting: waiting(),
			unmapped:
				world.db.settings.correlation.unmapped === 'ignore'
					? 0
					: world.db.checks.filter((c) => !c.componentId && !c.muted && !madeByUs(c) && (c.impact ?? c.reportedImpact) !== 'none')
							.length,
			responder: world.db.responder
		}),
		getWaiting: waiting,

		// Incidents ---------------------------------------------------------------
		listIncidents: ({ query }) => {
			const words = query.search?.toLowerCase() ?? '';
			return world.db.incidents
				.filter((i) => !query.status || (query.status === 'open') === (i.status !== 'resolved'))
				.filter((i) => !query.componentId || i.components.some((c) => c.componentId === query.componentId))
				.filter((i) => !words || `#${i.number} ${i.title} ${i.summary}`.toLowerCase().includes(words))
				.filter((i) => !query.before || i.number < query.before)
				.toSorted((a, b) => b.number - a.number)
				.slice(0, query.limit ?? 50);
		},
		openIncident: ({ body, user }) => {
			sayable('publicTitle', body.publicTitle);
			if (body.public ?? body.components?.some((c) => world.find(world.db.components, c.componentId).public))
				sayable('body', body.update);
			const incident = world.openIncident(me(user), {
				title: body.title,
				...(body.publicTitle && { publicTitle: body.publicTitle }),
				severity: body.severity,
				public: body.public,
				parts: (body.components ?? []).map((c) => [c.componentId, c.impact])
			});
			if (body.update) tellPublic(me(user), incident, body.update);
			else if (incident.public) world.postUpdate(world.system, incident, firstUpdate(incident));
			return world.incident(incident.id);
		},
		getIncident: ({ path }) => {
			const incident = world.incident(path.id);
			const checkLinks = world.db.checkLinks.filter((l) => l.incidentId === incident.id);
			const checks = checkLinks.map((l) => world.find(world.db.checks, l.checkId));
			const slugs = incident.components.map((c) => world.find(world.db.components, c.componentId).slug);
			return {
				incident,
				checkLinks,
				checks,
				updates: world.db.updates
					.filter((u) => u.incidentId === incident.id)
					.toSorted((a, b) => b.createdAt.localeCompare(a.createdAt)),
				runbooks: world.db.runbooks.filter((r) => r.components.some((slug) => slugs.includes(slug)))
			};
		},
		updateIncident: ({ path, body, user }) => {
			const incident = world.incident(path.id);
			const by = me(user);
			if (body.title !== undefined && !body.title.trim()) throw refuse('title', 'is required');
			sayable('publicTitle', body.publicTitle ?? (body.public && !incident.public ? incident.publicTitle : ''));
			const texts = [
				['Title', 'title'],
				['Public title', 'publicTitle'],
				['Summary', 'summary']
			] as const;
			for (const [label, name] of texts) {
				const to = body[name];
				if (to !== undefined && to !== incident[name])
					world.note(incident.id, 'settings', by, `${label} changed`, '', { from: incident[name], to });
			}
			if (body.holdResolve !== undefined && body.holdResolve !== incident.holdResolve)
				world.note(incident.id, 'settings', by, `Automatic resolution ${body.holdResolve ? 'paused' : 'resumed'}`);
			if (body.severity && body.severity !== incident.severity) {
				const verb = ranks[body.severity] > ranks[incident.severity] ? 'raised' : 'lowered';
				world.note(incident.id, 'severity', by, `Severity ${verb} from ${incident.severity} to ${body.severity}`, '', {
					from: incident.severity,
					to: body.severity
				});
			}
			const next = world.touch(incident, {
				...body,
				...(body.title !== undefined && incident.automatic && { titleLocked: true }),
				...(body.severity && { severityLocked: true }),
				...(body.public !== undefined && { publicLocked: true }),
				...(body.public === false && { postmortemPublic: false })
			});
			if (body.public === false && incident.postmortemPublic)
				world.note(incident.id, 'postmortem', by, 'Postmortem made internal');
			if (body.public !== undefined && body.public !== incident.public) {
				world.note(incident.id, 'settings', by, `Incident made ${body.public ? 'public' : 'internal'}`);
				const told = world.db.updates.some((u) => u.incidentId === incident.id);
				if (body.public && incident.automatic && !told) world.postUpdate(world.system, next, firstUpdate(next));
			}
			return world.incident(next.id);
		},
		setIncidentStatus: ({ path, body, user }) => {
			const incident = open(path.id, 'the incident is resolved; reopen it to change its status');
			const firing = world.db.checks.filter((c) => c.incidentId === incident.id && holdsOpen(c));
			const wrong = body.clearChecks ?? [];
			if (body.status === 'resolved' && firing.length) {
				const left = firing.filter((c) => !wrong.includes(c.id));
				if (left.length)
					throw new Refusal(409, `it can't be resolved while checks are firing: ${left.map((c) => c.name).join(', ')}`);
				for (const check of firing)
					world.note(incident.id, 'recovery', me(user), `Check “${check.name}” was marked as incorrect`, '', {
						checkId: check.id
					});
			}
			if (incident.public) sayable('body', body.update);
			const next = world.setStatus(me(user), incident, body.status, body.reason, wrong);
			if (body.update) tellPublic(me(user), next, body.update);
			return world.incident(next.id);
		},
		mergeIncidents: async ({ path, body, user }) => {
			const source = world.incident(path.id);
			const keeper = world.incident(String(body.into));
			if (!body.reason.trim()) throw refuse('reason', 'is required');
			if (practiced(source.id) !== practiced(keeper.id))
				throw new Refusal(409, "A practice run can't be merged with a real incident.");
			const page = world.latestPage(source);
			const merged = world.merge(me(user), source, keeper, body.reason);
			if (page && ['active', 'held', 'exhausted'].includes(page.status)) {
				const requests = page.reasons
					.filter(({ kind }) => ['requested', 'handover', 'responder_unavailable'].includes(kind))
					.map(({ kind, text }) => ({ kind, text: `From #${source.number} ${source.title}: ${text}`, at: world.now() }));
				if (requests.length)
					await pageFor(
						merged,
						user,
						{ text: requests.map((r) => r.text).join('\n'), urgent: page.urgency === 'urgent' },
						requests
					);
			}
			return world.incident(keeper.id);
		},
		separateIncident: ({ path, body, user }) => {
			if (!body.reason.trim()) throw refuse('reason', 'is required');
			const practice = practiced(path.id);
			const next = world.separate(me(user), world.incident(path.id), body.reason);
			if (practice) world.note(next.id, 'note', me(user), 'This is still a practice run', '', { practice });
			if (next.public) world.postUpdate(world.system, next, "We're now looking into this separately.");
			if (next.automatic && world.db.responder.ready) story.opened(next.id);
			return world.incident(next.id);
		},
		reopenIncident: ({ path, body, user }) => {
			const incident = world.incident(path.id);
			if (incident.status !== 'resolved') throw new Refusal(409, 'the incident is already open');
			world.note(incident.id, 'reopened', me(user), 'Incident reopened', body.body);
			const restored = world.restoreImpacts(me(user), incident);
			const next = world.touch(incident, {
				components: restored,
				status: 'investigating',
				resolvedAt: null,
				stableSince: null,
				activeSince: world.now()
			});
			world.recompute();
			world.publish('incident.reopened', incident.id, incident.id);
			if (next.public) world.postUpdate(world.system, next, "This has come back and we're looking into it again.");
			if (next.automatic && world.db.responder.ready) story.opened(next.id);
			return world.incident(next.id);
		},
		setIncidentOwner: ({ path, body, user }) => {
			const incident = world.incident(path.id);
			const [ownerKind, ownerId, title] =
				body.owner === 'me'
					? (['user', user.id, 'A person took ownership'] as const)
					: body.owner === 'agent'
						? (['agent', '', 'Ownership given to the responder'] as const)
						: (['none', '', 'Ownership released'] as const);
			if (incident.ownerKind === ownerKind && incident.ownerId === ownerId) return incident;
			world.note(incident.id, 'owner', me(user), title, '', { from: incident.ownerKind, to: ownerKind, ownerId });
			return world.touch(incident, {
				ownerKind,
				ownerId,
				...(ownerKind === 'user' && { acknowledgedAt: incident.acknowledgedAt ?? world.now() })
			});
		},
		setIncidentComponent: ({ path, body, user }) => {
			const incident = open(path.id, 'the incident is resolved; reopen it before changing what it affects');
			const component = world.find(world.db.components, path.componentId);
			const before = incident.components.find((c) => c.componentId === component.id);
			const manualImpact = body.impact === 'none' ? null : body.impact;
			if (manualImpact === (before?.manualImpact ?? null)) return incident;
			const blank = {
				...{ componentId: component.id, impact: 'none' as const, checkImpact: 'none' as const, manualImpact: null },
				...{ worstImpact: 'none' as const, root: false, addedAt: world.now(), recoveredAt: null }
			};
			const part = reckon(before ?? blank, { manualImpact }, world.now());
			const title = !before
				? `${component.name} is affected`
				: part.impact === 'none'
					? `${component.name} recovered`
					: before.impact !== part.impact
						? `${component.name} impact changed from ${before.impact} to ${part.impact}`
						: manualImpact
							? `${component.name} impact set to ${manualImpact} by hand`
							: `Hand-set impact cleared for ${component.name}`;
			world.note(incident.id, 'component', me(user), title, '', { componentId: component.id, to: part.impact });
			const next = world.touch(incident, {
				components: before
					? incident.components.map((c) => (c.componentId === component.id ? part : c))
					: [...incident.components, part]
			});
			world.recompute();
			return next;
		},
		postUpdate: ({ path, body, user }) => {
			if (!body.body.trim()) throw refuse('body', 'is required');
			sayable('body', body.body);
			return world.postUpdate(me(user), world.incident(path.id), body.body);
		},
		editUpdate: ({ path, body, user }) => {
			if (!body.body.trim()) throw refuse('body', 'is required');
			const before = world.find(world.db.updates, path.id);
			if (before.body === body.body) return before;
			sayable('body', body.body);
			const next = world.patch(world.db.updates, path.id, { body: body.body, editedAt: world.now() });
			if (next.incidentId)
				world.note(next.incidentId, 'update', me(user), 'Public update edited', body.body, { updateId: next.id });
			world.publish('update.posted', next.incidentId, next.id, { edited: true });
			return next;
		},
		addNote: ({ path, body, user }) => world.note(world.incident(path.id).id, 'note', me(user), 'Note', body.body),
		setPostmortem: ({ path, body, user }) => {
			const incident = world.incident(path.id);
			if (body.public && !incident.public) throw new Refusal(409, 'Make the incident public before publishing its postmortem.');
			if (incident.postmortem === body.body && incident.postmortemPublic === body.public) return incident;
			if (body.public) sayable('postmortem', body.body);
			const title = body.public === incident.postmortemPublic ? 'edited' : body.public ? 'published' : 'made internal';
			world.note(incident.id, 'postmortem', me(user), `Postmortem ${title}`);
			return world.touch(incident, { postmortem: body.body, postmortemPublic: body.public });
		},
		getTimeline: ({ path, query }) => {
			const { id } = world.incident(path.id);
			return world.db.timeline.filter((e) => e.incidentId === id && e.seq > (query.after ?? 0)).slice(0, query.limit ?? 500);
		},

		// The incident room -------------------------------------------------------
		listRepositoryChanges: ({ path, user }) => proposals(world.incident(path.id).id, user),
		getRoom: ({ path, user }) => {
			const { id } = world.incident(path.id);
			const of = <T extends { incidentId: string | null }>(list: T[]) => list.filter((item) => item.incidentId === id);
			return {
				...(id === 'inc_141'
					? {
							attempts: [world.db.attempt],
							lesson:
								'The gateway was missing its network. A person restored it with docker network connect edge gateway. Restarting alone left it disconnected.'
						}
					: {}),
				practice: practiced(id),
				changes: proposals(id, user),
				messages: of(world.db.messages),
				toolCalls: of(world.db.toolCalls).map((c) => roomCall(withApproval(c, world.db.runners))),
				questions: of(world.db.questions),
				runs: of(world.db.runs),
				pages: of(world.db.pages),
				grants: of(world.db.grants),
				suggestions: suggestionsOf(world.db, id)
			};
		},
		listMessages: ({ path, query }) => {
			const { id } = world.incident(path.id);
			return world.db.messages.filter((m) => m.incidentId === id && m.seq > (query.after ?? 0)).slice(0, query.limit ?? 500);
		},
		sendMessage: ({ path, body, user }) => {
			const { id } = world.incident(path.id);
			if (!body.body.trim()) throw refuse('body', 'is empty');
			const message = world.say(id, 'in', 'human', body.body, user.id);
			world.note(id, 'message', me(user), 'Message to the responder', body.body, { messageId: message.id });
			story.spokenTo(id);
		},
		startRun: ({ path, user }) => {
			const incident = open(path.id, 'the incident is resolved');
			if (world.db.runs.some((r) => r.incidentId === incident.id && !r.endedAt))
				throw new Refusal(409, 'the responder is already on this incident');
			if (!world.db.settings.responder.enabled) throw new Refusal(422, 'The responder is turned off in the settings.');
			if (!world.db.responder.ready)
				throw new Refusal(422, `The responder can't start: ${world.db.responder.problem ?? "it isn't set up"}`);
			world.note(incident.id, 'responder', me(user), 'The responder was put on the incident');
			story.opened(incident.id);
			return world.db.runs.find((r) => r.incidentId === incident.id && !r.endedAt)!;
		},
		stopRun: ({ path, user }) => {
			const incident = world.incident(path.id);
			if (!world.db.runs.some((r) => r.incidentId === incident.id && !r.endedAt)) throw new Refusal(404, 'not found');
			world.setRun(incident.id, { status: 'stopped', endedAt: world.now() });
			for (const call of world.db.toolCalls)
				if (call.incidentId === incident.id && call.status === 'pending_approval')
					world.setCall(call.id, { status: 'cancelled', finishedAt: world.now() });
			for (const question of world.db.questions) {
				if (question.incidentId !== incident.id || question.status !== 'open' || question.quiet) continue;
				world.patch(world.db.questions, question.id, { status: 'withdrawn' });
				world.publish('question.changed', incident.id, question.id);
			}
			world.note(incident.id, 'responder', me(user), 'The responder was stopped', 'stopped from the console');
		},
		answerQuestion: ({ path, body, user }) => {
			const question = world.find(world.db.questions, path.id);
			if (question.status !== 'open') throw new Refusal(409, 'someone already answered this');
			world.patch(world.db.questions, question.id, {
				status: 'answered',
				answer: body.answer,
				answeredBy: user.id,
				answeredAt: world.now()
			});
			world.note(question.incidentId, 'answer', me(user), "Answered the responder's question", body.answer, {
				questionId: question.id
			});
			world.publish('question.changed', question.incidentId, question.id);
			world.say(question.incidentId, 'in', 'answer', body.answer, user.id);
			story.answered(question.id);
		},
		getToolCall: ({ path }) => withApproval(world.find(world.db.toolCalls, path.id), world.db.runners),
		decideToolCall: ({ path, body, user }) => {
			const call = world.find(world.db.toolCalls, path.id);
			if (call.tool === 'propose_change' && (user.role !== 'admin' || body.grant))
				throw new Refusal(403, 'An admin can decide this change once.');
			if (needsAdmin(call) && body.approve && user.role !== 'admin') throw new Refusal(403, 'Only an admin can approve this.');
			if (call.once && body.grant) throw refuse('grant', 'approve one command at a time');
			if (call.status === 'expired') throw new Refusal(409, 'This approval request expired before anyone decided.');
			if (call.status !== 'pending_approval') {
				const by = world.db.users.find((u) => u.id === call.decidedBy)?.name;
				const did = call.status === 'rejected' ? 'rejected' : 'approved';
				throw new Refusal(
					409,
					by ? `${by} already ${did} this call.` : `This call is no longer waiting for approval. Its status is ${call.status}.`
				);
			}
			const refuseIf = (why: string | false) => {
				if (why) throw new Refusal(409, `This call can't go ahead because ${why}.`);
			};
			if (body.approve) {
				const host = world.db.runners.find((r) => r.id === call.runnerId && r.online && !r.revokedAt);
				refuseIf(!!call.runnerId && !host && `the runner isn't connected or no longer offers ${call.tool}`);
				const asked = { tool: call.tool, mode: world.db.settings.responder.mode, ...(host && { runner: host.name }) };
				refuseIf(judge(world, asked).effect === 'deny' && "policy doesn't allow it any more");
			}
			if (body.approve && body.grant) checkGrant(call.args, body.grant);

			const decided = world.setCall(call.id, {
				status: body.approve ? 'approved' : 'rejected',
				decidedAt: world.now(),
				decidedBy: user.id,
				...(!body.approve && { finishedAt: world.now() })
			});
			if (call.incidentId) {
				const on = call.runnerId ? ` on ${world.find(world.db.runners, call.runnerId).name}` : '';
				const allowed = body.approve && body.grant ? 'Calls like this are allowed for the rest of the incident.' : '';
				world.note(
					call.incidentId,
					'approval',
					me(user),
					`${body.approve ? 'Approved' : 'Rejected'} ${call.tool}${on}${world.confirmed ? ` with their passkey "${world.confirmed}"` : ''}`,
					[body.comment, allowed].filter(Boolean).join('\n'),
					{ toolCallId: call.id }
				);
				if (body.approve && body.grant)
					world.db.grants.push({
						id: world.id('grt'),
						incidentId: call.incidentId,
						tool: call.tool,
						runnerId: call.runnerId,
						args: wholeGrant(call.args, body.grant),
						createdBy: user.id,
						createdAt: world.now()
					});
			}
			if (call.tool === 'propose_change' && !body.approve) return decided;
			if (body.approve) story.approved(call.id);
			else story.rejected(call.id, body.comment ?? '');
			return decided;
		},
		deleteGrant: ({ path }) => world.remove(world.db.grants, path.id),
		runTool: async ({ path, body, user }) => {
			const incident = world.incident(path.id);
			const spec = [...platformTools, ...runnerTools, runbackup, ...storageTools].find((t) => t.name === path.tool);
			if (!spec) throw refuse('tool', `"${path.tool}" doesn't exist, or nothing that offers it is connected now`);
			const { runner, reason, incident: _, ...args } = (body.args ?? {}) as Record<string, unknown>;
			const acts = spec.class !== 'platform' && spec.class !== 'read';
			const offers = world.db.runners.filter((r) => r.online && r.tools.some((t) => t.name === spec.name));
			const host = offers.find((r) => r.name === runner);
			if ((runnerTools.includes(spec) || spec === runbackup) && !host)
				throw refuse('runner', `is required; ${spec.name} is available on ${offers.map((r) => r.name).join(', ')}`);
			if (acts && !reason) throw refuse('reason', 'is required');
			const notListed = unlisted(spec, args, host);
			if (notListed && !reason)
				throw refuse('reason', `is required, because ${notListed.replace(/, so .*/, '')}. Say why you need it.`);
			const own = host?.tools.find((t) => t.name === spec.name) ?? spec;
			const { required } = own.schema as { required: string[] };
			for (const name of required) if (!(name in args)) throw refuse(name, 'is required');

			const verdict = judge(world, {
				...{ tool: spec.name, mode: world.db.settings.responder.mode, args, incidentId: incident.id },
				...(host && { runner: host.name })
			});
			if (verdict.effect === 'deny') {
				return world.addCall(incident.id, me(user), spec.name, host?.id ?? null, args, {
					...{ decision: 'deny', decisionWhy: verdict.why, ruleId: verdict.ruleId, reason: String(reason ?? '') },
					...{ status: 'denied', startedAt: null, deadlineAt: null, finishedAt: world.now() }
				});
			}
			const call = world.addCall(incident.id, me(user), spec.name, host?.id ?? null, args, {
				...{ reason: String(reason ?? ''), decisionWhy: 'You ran it yourself, so nobody else had to approve it.' },
				ruleId: verdict.ruleId
			});
			if (spec.name === 'mark_practice') {
				const practice = args.practice !== false;
				const title = practice ? 'This was a practice run' : "This wasn't a practice run";
				world.note(incident.id, 'note', me(user), title, '', { toolCallId: call.id, practice });
				return world.setCall(call.id, { status: 'succeeded', finishedAt: world.now() });
			}
			await pause(900);
			// What it said the last time, so the output looks like this tool's.
			const before = world.db.toolCalls.findLast((c) => c.tool === spec.name && c.output && c.id !== call.id);
			return world.setCall(call.id, {
				status: 'succeeded',
				output: before?.output ?? 'Done.\n',
				finishedAt: world.now()
			});
		},
		pageSomeone: ({ path, body, user }) => pageFor(world.incident(path.id), user, body),
		ackPage: ({ path, user }) => {
			const page = world.find(world.db.pages, path.id);
			const incident = world.incident(page.incidentId);
			const to = incident.mergedInto;
			if (to) throw new Refusal(409, `Merged into #${to.number}. /app/incidents/${to.number}`);
			if (page.status === 'acked') return page;
			if (page.status === 'cancelled' || (incident.mergedFrom.length && page.id !== world.latestPage(incident)?.id))
				throw new Refusal(409, 'it clashes with something that already exists, or it changed since you loaded it');
			const next = world.patch(world.db.pages, page.id, {
				status: 'acked',
				ackedAt: world.now(),
				ackedBy: user.id,
				endedAt: world.now(),
				nextAt: null,
				deliveries: (page.deliveries ?? []).map((d) =>
					d.status === 'sent' ? { ...d, status: 'acked' as const, ackedAt: world.now() } : d
				)
			});
			world.touch(incident, { acknowledgedAt: incident.acknowledgedAt ?? world.now() });
			world.note(page.incidentId, 'page', me(user), `${user.name} saw the page, from the console`, '', { pageId: page.id });
			world.publish('page.changed', page.incidentId, page.id);
			world.say(page.incidentId, 'in', 'ack', `${user.name} acknowledged the page.`, user.id);
			return next;
		}
	};
}

/** What the grant says about every argument. One that was given no pattern has to be the same again. */
function wholeGrant(args: unknown, grant: Record<string, string>): Record<string, string> {
	const given = Object.entries(typeof args === 'object' && args !== null ? args : {});
	return Object.fromEntries(given.map(([name, value]) => [name, grant[name] ?? escapePattern(argumentText(value))]));
}

/** A pattern has to fit the value that's being approved, and may only be about its arguments. */
function checkGrant(args: unknown, grant: Record<string, string>) {
	const given = Object.entries(typeof args === 'object' && args !== null ? args : {});
	for (const [name, pattern] of Object.entries(grant)) {
		const value = given.find(([arg]) => arg === name);
		if (!value) throw refuse('grant', `"${name}" isn't an argument of the approved call`);
		if (patternProblem({ value: argumentText(value[1]), pattern }))
			throw refuse('grant', `the pattern for ${name} doesn't match the value being approved`);
	}
}
