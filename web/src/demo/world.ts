import { reachOfAll } from '../lib/config/graph.ts';
import { outcomeOf } from '../lib/config/rules.ts';
import type { EventType, LiveEvent } from '../lib/data/events.ts';
import { holdsOpen } from '../lib/room/incident.ts';
import { argumentLines } from './approval.ts';
import type { Actor, Check, Component, Db, Incident, Message, PasskeyAsk, TimelineEntry, ToolCall, Update } from './db.ts';
import { fresh } from './fresh.ts';
import { ranOf } from './helpers.ts';
import { nameOf, withNames } from './names.ts';
import { withPeople } from './people-seed.ts';
import { withRooms } from './room-seed.ts';
import { seed } from './seed.ts';
import { withSuggestions } from './suggestions-seed.ts';
import { tool } from './tools.ts';

/** An error the API would answer with. `field` puts it on a form field. */
export class Refusal extends Error {
	constructor(
		readonly status: number,
		message: string,
		readonly field?: string,
		/** What the person can do about it: sign in again, or confirm with their passkey. */
		readonly way: { signInAgain?: true; passkey?: PasskeyAsk } = {}
	) {
		super(message);
	}
}

const system: Actor = { kind: 'system' };
const severityRank = { minor: 1, major: 2, critical: 3 };
const statusRank = { operational: 0, maintenance: 1, degraded: 2, outage: 3 };
const impactRank = { none: 0, degraded: 2, outage: 3 };

type Part = Incident['components'][number];
type Impact = Part['impact'];
const worse = (a: Impact, b: Impact): Impact => (impactRank[a] >= impactRank[b] ? a : b);
const sameText = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

/** A component's part in an incident after the checks or a person changed their mind. The worse of the two counts. */
export function reckon(part: Part, changes: Partial<Pick<Part, 'checkImpact' | 'manualImpact'>>, now: string): Part {
	const next = { ...part, ...changes };
	const impact = worse(next.checkImpact, next.manualImpact ?? 'none');
	return {
		...next,
		impact,
		worstImpact: worse(part.worstImpact, impact),
		recoveredAt: impact === 'none' ? (part.recoveredAt ?? now) : null
	};
}

const makeDb = (now: number) => withNames(withRooms(withSuggestions(withPeople(seed(now), now), now), now));

/** The demo's data and the few rules that keep it consistent. Every change goes through here and publishes events, like the server. */
export class World {
	db: Db;
	/** When everybody here signed in. Nobody has to, so it's just now, unless a test says that it's longer ago. */
	signedInAt?: number;
	/** The passkey that agreed to the request that's being answered, by its name. */
	confirmed?: string | undefined;
	#listeners = new Set<(event: LiveEvent) => void>();
	#log: LiveEvent[] = [];
	#seq = 1000;
	#id = 0;
	/** The names of what's gone, by ID, for the audit log. */
	#removed = new Map<string, string>();

	constructor() {
		this.db = makeDb(Date.now());
	}

	reset() {
		this.db = makeDb(Date.now());
		this.publish('settings.changed');
		this.publish('incident.updated');
	}

	/** As it is after Firstline was installed and before anyone set it up. */
	startFresh() {
		this.db = fresh(makeDb(Date.now()));
	}

	now = () => new Date().toISOString();
	id = (prefix: string) => `${prefix}_new${++this.#id}`;

	// Events ------------------------------------------------------------------

	publish(type: EventType, incidentId?: string | null, objectId?: string, data: unknown = {}) {
		const event: LiveEvent = { seq: ++this.#seq, type, ...(incidentId && { incidentId }), ...(objectId && { objectId }), data };
		this.#log = [...this.#log, event].slice(-500);
		for (const listener of this.#listeners) listener(event);
	}

	subscribe(after: number | undefined, listener: (event: LiveEvent) => void): () => void {
		if (after !== undefined) for (const event of this.#log.filter((e) => e.seq > after)) listener(event);
		this.#listeners.add(listener);
		return () => this.#listeners.delete(listener);
	}

	// Looking things up -------------------------------------------------------

	find<T extends { id: string }>(list: T[], id: string | null | undefined): T {
		const found = list.find((item) => item.id === id);
		if (!found) throw new Refusal(404, 'not found');
		return found;
	}

	incident = (id: string): Incident => {
		const found = this.db.incidents.find((i) => i.id === id || String(i.number) === id);
		if (!found) throw new Refusal(404, 'not found');
		return found;
	};

	/** Merges changes into an object, replacing it, and stamps `updatedAt`. */
	patch<T extends { id: string }>(list: T[], id: string, changes: Partial<T>): T {
		const old = this.find(list, id);
		const next = {
			...old,
			...Object.fromEntries(Object.entries(changes).filter(([, v]) => v !== undefined)),
			...('updatedAt' in old && { updatedAt: this.now() })
		};
		list[list.indexOf(old)] = next;
		return next;
	}

	editable<T extends { id: string; managed: boolean }>(list: T[], id: string): T {
		const found = this.find(list, id);
		if (found.managed) throw new Refusal(409, 'this comes from your config files, so change it there');
		return found;
	}

	remove<T extends { id: string }>(list: T[], id: string) {
		const { name = '' } = this.find(list, id) as { name?: string };
		this.#removed.set(id, name);
		list.splice(list.indexOf(this.find(list, id)), 1);
	}

	/** Gives every check that nobody edited what the rules say now. */
	applyRules() {
		this.db.checks = this.db.checks.map((c) => (c.configured || c.managed ? c : { ...c, ...outcomeOf(this.db.checkRules, c) }));
		this.publish('check.changed');
		this.recompute();
	}

	audit(by: Actor, action: string, objectKind: string, objectId: string, data: unknown = {}) {
		const seq = (this.db.audit[0]?.seq ?? 0) + 1;
		const objectName = nameOf(this.db, objectKind, objectId) || (this.#removed.get(objectId) ?? '');
		const what = { action, objectKind, objectId, objectName, data };
		this.db.audit.unshift({ seq, id: `aud_${seq}`, actor: by, ...what, createdAt: this.now() });
	}

	// Incidents ---------------------------------------------------------------

	note(
		incidentId: string,
		kind: TimelineEntry['kind'],
		actor: Actor,
		title: string,
		body = '',
		data: unknown = {}
	): TimelineEntry {
		const seq = Math.max(0, ...this.db.timeline.map((e) => e.seq)) + 1;
		const entry: TimelineEntry = { seq, id: `tml_${seq}`, incidentId, kind, actor, title, body, data, createdAt: this.now() };
		this.db.timeline.push(entry);
		this.publish('timeline.appended', incidentId, entry.id, entry);
		return entry;
	}

	touch(incident: Incident, changes: Partial<Incident>, event: EventType = 'incident.updated'): Incident {
		const next = this.patch(this.db.incidents, incident.id, { ...changes, version: incident.version + 1 });
		this.publish(event, incident.id, incident.id);
		return next;
	}

	openIncident(
		by: Actor,
		input: {
			title: string;
			publicTitle?: string;
			severity: Incident['severity'];
			public?: boolean | undefined;
			parts: [string, 'none' | 'degraded' | 'outage'][];
			checks?: Check[];
			automatic?: boolean;
		}
	): Incident {
		const number = Math.max(...this.db.incidents.map((i) => i.number)) + 1;
		const now = this.now();
		const incident: Incident = {
			mergedInto: null,
			mergedFrom: [],
			id: `inc_${number}`,
			number,
			title: input.title,
			titleLocked: false,
			publicTitle: input.publicTitle ?? '',
			status: 'triggered',
			severity: input.severity,
			severityLocked: !input.automatic,
			public: input.public ?? input.parts.some(([id]) => this.find(this.db.components, id).public),
			publicLocked: input.public !== undefined,
			automatic: !!input.automatic,
			holdResolve: false,
			ownerKind: 'none',
			ownerId: '',
			summary: '',
			postmortem: '',
			postmortemPublic: false,
			components: input.parts.map(([componentId, impact], i) => ({
				componentId,
				impact,
				checkImpact: input.automatic ? impact : ('none' as const),
				manualImpact: input.automatic || impact === 'none' ? null : impact,
				worstImpact: impact,
				root: i === 0,
				addedAt: now,
				recoveredAt: null
			})),
			openedAt: now,
			activeSince: now,
			acknowledgedAt: null,
			stableSince: null,
			resolvedAt: null,
			updatedAt: now,
			version: 1
		};
		this.db.incidents.unshift(incident);
		for (const check of input.checks ?? []) {
			this.db.checkLinks.push({ incidentId: incident.id, checkId: check.id, joinedAt: now, clearedAt: null });
			this.patch(this.db.checks, check.id, { incidentId: incident.id, lastIncidentId: incident.id });
		}
		this.note(incident.id, 'opened', by, `Opened: ${incident.title}`);
		this.publish('incident.opened', incident.id, incident.id);
		this.recompute();
		return incident;
	}

	setStatus(by: Actor, incident: Incident, to: Incident['status'], reason = '', wrongChecks: readonly string[] = []): Incident {
		if (to === incident.status) return incident;
		if (to === 'resolved') return this.#resolve(by, incident, reason, wrongChecks);
		this.note(incident.id, 'status', by, `Status: ${to}`, reason, { from: incident.status, to });
		return this.touch(incident, { status: to });
	}

	latestPage(incident: Incident) {
		return this.db.pages
			.filter((p) => p.incidentId === incident.id && p.createdAt >= incident.activeSince)
			.toSorted((a, b) => b.createdAt.localeCompare(a.createdAt))[0];
	}

	merge(by: Actor, source: Incident, keeper: Incident, reason: string) {
		if (source.id === keeper.id) throw new Refusal(409, "An incident can't be merged into itself.");
		for (const i of [source, keeper]) {
			if (i.mergedInto) throw new Refusal(409, `This was merged into #${i.mergedInto.number}.`);
			if (i.status === 'resolved') throw new Refusal(409, `#${i.number} is closed. Both incidents must be open.`);
		}
		const action = this.db.toolCalls.find(
			(c) =>
				c.incidentId === source.id &&
				(c.status === 'approved' || c.status === 'running') &&
				['operate', 'write', 'dangerous'].includes(c.class)
		);
		if (action) throw new Refusal(409, `#${source.number} is still busy with ${action.tool}. Merge them when that's done.`);

		const mergedInto = { id: keeper.id, number: keeper.number };
		const mergedFrom = { id: source.id, number: source.number, title: source.title };
		for (const other of source.mergedFrom) this.touch(this.incident(other.id), { mergedInto });
		for (const check of this.db.checks) {
			if (check.incidentId === source.id) {
				const link = this.db.checkLinks.find((l) => l.incidentId === source.id && l.checkId === check.id);
				if (link && !this.db.checkLinks.some((l) => l.incidentId === keeper.id && l.checkId === check.id))
					this.db.checkLinks.push({ ...link, incidentId: keeper.id });
				this.patch(this.db.checks, check.id, { incidentId: keeper.id, lastIncidentId: keeper.id });
			} else if (check.lastIncidentId === source.id) this.patch(this.db.checks, check.id, { lastIncidentId: keeper.id });
		}

		const components = [...keeper.components];
		for (const part of source.components) {
			const index = components.findIndex((c) => c.componentId === part.componentId);
			const old = components[index];
			if (!old) components.push({ ...part, root: part.root && !components.some((c) => c.root) });
			else {
				const floor = worse(old.manualImpact ?? 'none', part.manualImpact ?? 'none');
				components[index] = reckon(
					{ ...old, worstImpact: worse(old.worstImpact, part.worstImpact) },
					{ manualImpact: floor === 'none' ? null : floor },
					this.now()
				);
			}
		}
		this.note(keeper.id, 'note', by, `Merged #${source.number} into this incident`, reason, { mergedFrom });
		this.touch(keeper, {
			mergedFrom: [...keeper.mergedFrom, mergedFrom, ...source.mergedFrom],
			components,
			severity: this.atLeast(source.severity, keeper.severity) ? source.severity : keeper.severity,
			holdResolve: keeper.holdResolve || source.holdResolve || !source.automatic,
			...(source.public && !keeper.public && { public: true, publicLocked: true, publicTitle: '' }),
			...(source.ownerKind === 'user' &&
				keeper.ownerKind !== 'user' && {
					ownerKind: source.ownerKind,
					ownerId: source.ownerId,
					acknowledgedAt: source.acknowledgedAt
				})
		});
		this.#resolve(by, { ...source, mergedInto }, reason, []);
		this.say(keeper.id, 'in', 'merge', `#${source.number} was merged into this incident. ${reason}`);
		return this.incident(keeper.id);
	}

	separate(by: Actor, source: Incident, reason: string) {
		if (!source.mergedInto) throw new Refusal(409, "This incident hasn't been merged.");
		// Only the nearest parent can give its checks back.
		const keeper = this.db.incidents
			.filter((i) => i.mergedFrom.some((r) => r.id === source.id))
			.sort((a, b) => a.mergedFrom.length - b.mergedFrom.length)[0]!;
		if (keeper.status === 'resolved') throw new Refusal(409, `#${keeper.number} is closed. Reopen or separate it first.`);
		const family = new Set([source.id, ...source.mergedFrom.map((i) => i.id)]);
		for (const other of source.mergedFrom)
			this.touch(this.incident(other.id), { mergedInto: { id: source.id, number: source.number } });
		const ids = new Set(this.db.checkLinks.filter((l) => l.incidentId === source.id).map((l) => l.checkId));
		for (const check of this.db.checks)
			if (check.incidentId === keeper.id && ids.has(check.id))
				this.patch(this.db.checks, check.id, { incidentId: source.id, lastIncidentId: source.id });
		this.db.checkLinks = this.db.checkLinks.filter((l) => l.incidentId !== keeper.id || !ids.has(l.checkId));
		this.note(keeper.id, 'note', by, `#${source.number} is its own incident again`, reason);
		this.note(source.id, 'reopened', by, `Separated from #${keeper.number}`, reason);
		const restored = this.restoreImpacts(by, source);
		this.touch(keeper, {
			mergedFrom: keeper.mergedFrom.filter((r) => !family.has(r.id)),
			components: keeper.components.filter(
				(part) =>
					!restored.some((c) => c.componentId === part.componentId) ||
					this.db.checks.some((c) => c.incidentId === keeper.id && c.componentId === part.componentId)
			)
		});
		this.touch(
			source,
			{
				mergedInto: null,
				components: restored,
				status: 'investigating',
				activeSince: this.now(),
				resolvedAt: null,
				stableSince: null
			},
			'incident.reopened'
		);
		this.recompute();
		return this.incident(source.id);
	}

	#resolve(by: Actor, incident: Incident, reason: string, wrongChecks: readonly string[]): Incident {
		const now = this.now();
		const { mergedInto } = incident;
		if (!mergedInto) for (const link of this.db.checkLinks) if (link.incidentId === incident.id) link.clearedAt ??= now;
		for (const check of this.db.checks)
			if (check.incidentId === incident.id)
				this.patch(this.db.checks, check.id, {
					incidentId: null,
					...(wrongChecks.includes(check.id) && { state: 'unknown', stateSince: now })
				});
		for (const call of this.db.toolCalls)
			if (call.incidentId === incident.id && call.status === 'pending_approval') {
				this.setCall(call.id, { status: 'cancelled', finishedAt: now });
				if (mergedInto)
					this.note(incident.id, 'approval', system, `Approval for ${call.tool} cancelled`, `Merged into #${mergedInto.number}`, {
						toolCallId: call.id
					});
			}
		for (const question of this.db.questions) {
			if (question.incidentId !== incident.id || question.status !== 'open' || (question.quiet && !mergedInto)) continue;
			this.patch(this.db.questions, question.id, { status: 'withdrawn', ...(mergedInto && { answeredAt: now }) });
			this.publish('question.changed', incident.id, question.id);
		}
		const latest = mergedInto && this.latestPage(incident);
		for (const page of this.db.pages) {
			if (page.incidentId !== incident.id) continue;
			if (
				mergedInto
					? page !== latest || !['active', 'held', 'exhausted'].includes(page.status)
					: !['active', 'held'].includes(page.status)
			)
				continue;
			if (mergedInto)
				this.note(incident.id, 'page', system, 'Page cancelled', `Merged into #${mergedInto.number}`, { pageId: page.id });
			this.patch(this.db.pages, page.id, { status: 'cancelled', endedAt: now, nextAt: null });
			this.publish('page.changed', incident.id, page.id);
		}
		for (const run of this.db.runs) {
			if (run.incidentId !== incident.id || run.endedAt) continue;
			this.patch(this.db.runs, run.id, { status: 'done', endedAt: now });
			this.publish('run.changed', incident.id, run.id);
		}
		const cleared = incident.components.flatMap((c) => (c.manualImpact ? [[c.componentId, c.manualImpact]] : []));
		this.note(incident.id, 'resolved', by, mergedInto ? `Merged into #${mergedInto.number}` : 'Resolved', reason, {
			...(mergedInto && { mergedInto }),
			...{ from: incident.status, to: 'resolved' },
			...(cleared.length && { clearedImpacts: Object.fromEntries(cleared) })
		});
		const next = this.touch(
			incident,
			{
				mergedInto,
				status: 'resolved',
				resolvedAt: now,
				components: incident.components.map((c) => ({
					...c,
					...{ impact: 'none' as const, checkImpact: 'none' as const, manualImpact: null, recoveredAt: c.recoveredAt ?? now }
				}))
			},
			mergedInto ? 'incident.merged' : 'incident.updated'
		);
		if (!mergedInto) this.publish('incident.resolved', incident.id, incident.id);
		this.recompute();
		return next;
	}

	/** Reopening brings back what someone had set by hand, with an entry for each. */
	restoreImpacts(by: Actor, incident: Incident): Part[] {
		const last = this.db.timeline.findLast((e) => e.incidentId === incident.id && e.kind === 'resolved');
		const cleared = ((last?.data ?? {}) as { clearedImpacts?: Record<string, Impact> }).clearedImpacts ?? {};
		return incident.components.map((part) => {
			const manualImpact = cleared[part.componentId];
			if (!manualImpact || manualImpact === 'none') return part;
			const { name } = this.find(this.db.components, part.componentId);
			const next = reckon(part, { manualImpact }, this.now());
			this.note(incident.id, 'component', by, `${name} is affected again`, '', {
				...{ componentId: part.componentId, from: part.impact, to: next.impact, manualImpact }
			});
			return next;
		});
	}

	/**
	 * A check that turns out to belong to another component corrects the incidents it's part of. If nothing else says
	 * that the old one was affected, the new one takes its place.
	 */
	moveCheck(check: Check, from: string | null, to: string | null) {
		for (const incident of this.db.incidents.filter((i) => i.status !== 'resolved')) {
			const links = this.db.checkLinks.filter((l) => l.incidentId === incident.id);
			const old = incident.components.find((c) => c.componentId === from);
			if (!old || !from || !to || from === to || old.manualImpact || !links.some((l) => l.checkId === check.id)) continue;
			if (links.some((l) => l.checkId !== check.id && this.find(this.db.checks, l.checkId).componentId === from)) continue;
			const there = incident.components.some((c) => c.componentId === to);
			const components = there
				? incident.components.filter((c) => c !== old).map((c) => (c.componentId === to ? { ...c, root: c.root || old.root } : c))
				: incident.components.map((c) => (c === old ? { ...c, componentId: to } : c));
			const name = (id: string) => this.find(this.db.components, id).name;
			this.touch(incident, { components });
			this.note(incident.id, 'component', system, `${name(from)} was removed, because its check belongs to ${name(to)}`, '', {
				...{ movedFrom: from, movedTo: to, checkId: check.id }
			});
		}
	}

	/** Nobody has an incident whose owner can't sign in any more. */
	releaseOwned(userId: string, why: 'disabled' | 'deleted') {
		for (const incident of this.db.incidents.filter((i) => i.status !== 'resolved' && i.ownerId === userId)) {
			this.note(incident.id, 'owner', system, `Ownership released because the owner's account was ${why}`, '', {
				...{ from: 'user', fromId: userId, to: 'none', ownerId: '' }
			});
			this.touch(incident, { ownerKind: 'none', ownerId: '' });
		}
	}

	postUpdate(by: Actor, incident: Incident, body: string): Update {
		if (!incident.public) throw new Refusal(409, "this incident isn't public, so it can't have public updates");
		const update: Update = {
			id: this.id('upd'),
			incidentId: incident.id,
			maintenanceId: null,
			status: incident.status === 'triggered' ? 'investigating' : incident.status,
			body,
			actor: by,
			createdAt: this.now(),
			editedAt: null
		};
		this.db.updates.push(update);
		this.note(incident.id, 'update', by, 'Public update posted', body, { updateId: update.id });
		this.publish('update.posted', incident.id, update.id);
		return update;
	}

	say(incidentId: string, direction: Message['direction'], kind: Message['kind'], body: string, authorId = ''): Message {
		const seq = Math.max(0, ...this.db.messages.map((m) => m.seq)) + 1;
		const run = this.db.runs.find((r) => r.incidentId === incidentId && !r.endedAt);
		const now = this.now();
		const message: Message = {
			seq,
			id: `msg_${seq}`,
			incidentId,
			runId: run?.id ?? null,
			direction,
			kind,
			authorId,
			body,
			refId: '',
			createdAt: now,
			deliverAfter: now,
			deliveredAt: run ? now : null
		};
		this.db.messages.push(message);
		this.publish('message.added', incidentId, message.id, message);
		return message;
	}

	setRun(incidentId: string, changes: Partial<Db['runs'][number]>) {
		const run = this.db.runs.find((r) => r.incidentId === incidentId && !r.endedAt);
		if (!run) return;
		this.patch(this.db.runs, run.id, changes);
		this.publish('run.changed', incidentId, run.id);
	}

	addCall(
		incidentId: string | null,
		actor: Actor,
		name: string,
		runnerId: string | null,
		args: unknown,
		extra: Partial<ToolCall> = {}
	): ToolCall {
		const now = this.now();
		const made: ToolCall = {
			id: this.id('tcl'),
			incidentId,
			runId: actor.kind === 'agent' ? (actor.id ?? null) : null,
			actor,
			tool: name,
			class: tool(name).class,
			args,
			reason: '',
			runnerId,
			decision: 'allow',
			decisionWhy: 'Reading is allowed.',
			ruleId: 'pol_read',
			grantId: '',
			status: 'running',
			ran: ranOf(extra.status ?? 'running'),
			output: '',
			isError: false,
			requestedAt: now,
			expiresAt: null,
			decidedAt: null,
			decidedBy: '',
			startedAt: now,
			deadlineAt: new Date(Date.now() + 30_000).toISOString(),
			finishedAt: null,
			...extra
		};
		this.db.toolCalls.push(made);
		// What a platform tool did is on the timeline already.
		if (incidentId && made.class !== 'platform') {
			const on = runnerId ? ` on ${this.find(this.db.runners, runnerId).name}` : '';
			this.note(incidentId, 'tool', actor, `${name}${on} finished`, argumentLines(args), { toolCallId: made.id });
		}
		this.publish('toolcall.changed', incidentId, made.id);
		return made;
	}

	setCall(id: string, changes: Partial<ToolCall>): ToolCall {
		const ran = changes.status && ranOf(changes.status);
		const call = this.patch(this.db.toolCalls, id, { ...(ran && { ran }), ...changes });
		const proposal = this.db.proposals.find((p) => p.id === id);
		if (proposal && changes.status === 'approved') {
			proposal.approvedBy = call.decidedBy;
			proposal.sentence = 'Firstline will check the files again.';
		} else if (proposal && ['cancelled', 'expired', 'rejected'].includes(call.status)) {
			proposal.state = 'withdrawn';
			proposal.sentence = 'The request was ' + call.status + '. Nothing was applied.';
		}
		this.publish('toolcall.changed', call.incidentId, id);
		return call;
	}

	/** What the server does every few seconds: ends approvals that nobody decided on, and pages with nothing left in them. */
	tick() {
		this.#expireApprovals();
		const waiting = new Set([
			...this.db.toolCalls.filter((c) => c.status === 'pending_approval').map((c) => c.id),
			...this.db.questions.filter((q) => q.status === 'open').map((q) => q.id)
		]);
		for (const page of this.db.pages) {
			if (!['active', 'held', 'exhausted'].includes(page.status) || !page.reasons.length) continue;
			const settled = page.reasons.every(
				({ kind, refId }) => (kind === 'approval' || kind === 'question') && !waiting.has(refId ?? '')
			);
			if (!settled || this.incident(page.incidentId).status === 'resolved') continue;
			this.patch(this.db.pages, page.id, { status: 'cancelled', endedAt: this.now(), nextAt: null });
			const why = 'All requests on this page have been settled.';
			this.note(page.incidentId, 'page', system, 'Page cancelled', why, { pageId: page.id });
			this.publish('page.changed', page.incidentId, page.id);
		}
	}

	#expireApprovals() {
		for (const call of this.db.toolCalls) {
			if (call.status !== 'pending_approval' || !call.expiresAt || call.expiresAt > this.now()) continue;
			this.setCall(call.id, { status: 'expired', finishedAt: this.now() });
			if (call.incidentId)
				this.note(
					call.incidentId,
					'approval',
					system,
					`Approval for ${call.tool} expired`,
					"Nobody decided in time, so it wasn't run.",
					{ toolCallId: call.id }
				);
		}
	}

	setCheck(id: string, state: Check['state'], summary: string): Check {
		const now = this.now();
		const check = this.patch(this.db.checks, id, {
			state,
			summary,
			stateSince: now,
			lastSeenAt: now,
			badSince: state === 'firing' ? now : null
		});
		this.db.alerts.unshift({
			id: this.id('alr'),
			sourceId: check.sourceId,
			checkId: id,
			state,
			title: check.name,
			summary,
			payload: JSON.stringify({ monitor: check.name, msg: summary }),
			occurredAt: now,
			receivedAt: now
		});
		if (state !== 'firing') for (const link of this.db.checkLinks) if (link.checkId === id) link.clearedAt ??= now;
		this.publish('check.changed', check.incidentId, id);
		this.recompute();
		return check;
	}

	/** What the attached checks that still count do to each component of an open incident. */
	#reckonIncidents() {
		for (const incident of this.db.incidents.filter((i) => i.status !== 'resolved')) {
			const attached = new Set(
				this.db.checkLinks.filter((l) => l.incidentId === incident.id && !l.clearedAt).map((l) => l.checkId)
			);
			const counting = this.db.checks.filter((c) => attached.has(c.id) && holdsOpen(c));
			const components = incident.components.map((part) => {
				const checkImpact = counting
					.filter((c) => c.componentId === part.componentId)
					.reduce<Impact>((found, c) => worse(found, c.impact ?? c.reportedImpact), 'none');
				return checkImpact === part.checkImpact ? part : reckon(part, { checkImpact }, this.now());
			});
			if (!sameText(components, incident.components)) this.touch(incident, { components });
		}
	}

	/** Works out every component's status the way the projector does, and publishes the changes. */
	recompute() {
		this.#reckonIncidents();
		const { components, checks, incidents, maintenance } = this.db;
		const planned = maintenance.filter((m) => m.status === 'active').flatMap((m) => m.componentIds);
		const inMaintenance = new Set([...planned, ...reachOfAll(components, planned, 'breaks').map((c) => c.id)]);
		for (const component of components) {
			const status =
				component.overrideStatus ?? (inMaintenance.has(component.id) ? 'maintenance' : worst(component, checks, incidents));
			if (status === component.status) continue;
			this.patch(components, component.id, { status, statusSince: this.now() });
			this.publish('component.status', null, component.id, { status });
		}
	}

	overallStatus(): Component['status'] {
		return this.db.components.reduce<Component['status']>(
			(found, c) => (statusRank[c.status] > statusRank[found] ? c.status : found),
			'operational'
		);
	}

	atLeast(severity: Incident['severity'], other: Incident['severity']) {
		return severityRank[severity] >= severityRank[other];
	}

	system = system;
}

function worst(component: Component, checks: Check[], incidents: Incident[]): Component['status'] {
	const impacts = [
		...checks
			.filter((c) => c.componentId === component.id && c.state === 'firing' && !c.muted && !c.suppressedBy)
			.map((c) => c.impact ?? c.reportedImpact),
		...incidents
			.filter((i) => i.status !== 'resolved')
			.flatMap((i) => i.components.flatMap((c) => (c.componentId === component.id && c.manualImpact ? [c.manualImpact] : [])))
	];
	const level = Math.max(0, ...impacts.map((impact) => impactRank[impact]));
	return level === 3 ? 'outage' : level === 2 ? 'degraded' : 'operational';
}
