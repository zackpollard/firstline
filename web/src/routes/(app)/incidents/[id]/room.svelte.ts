import { getContext, setContext } from 'svelte';
import { api, ApiError, call, type Incident, type IncidentDetail, type Room, type TimelineEntry } from '#lib/api/index.ts';
import { names, resource, shared, type Resource } from '#lib/data/index.ts';
import { compareTimes } from '#lib/format.ts';
import { needsAdmin } from '#lib/needs/needs.svelte.ts';
import { setByHand } from '#lib/room/affected.ts';
import { checksOf, commandUnderway, resolvesWhen, unansweredPage } from '#lib/room/incident.ts';
import { onStatusPage } from '#lib/room/public.ts';
import { doing } from '#lib/room/responder.ts';
import { session } from '#lib/session.svelte.ts';
import { confirm, toast } from '#lib/ui/index.ts';
import { buildStory } from './story.ts';

const nothing: Room = { messages: [], toolCalls: [], questions: [], runs: [], pages: [], grants: [], suggestions: [] };
export const TAKING_STOPS = "An approved command hasn't ended yet. This stops it, even halfway.";
const TIMELINE_PAGE = 1000;
const MESSAGE_PAGE = 1000;

/** Everything one incident room shows and does. Its parts get it with `useRoom()`. */
export class RoomState {
	readonly id: string;
	readonly #detail: Resource<IncidentDetail>;
	readonly #room: Resource<Room>;
	readonly #timeline: Resource<TimelineEntry[]>;

	/** Make it while a component initialises, once the incident is loaded. */
	constructor(detail: Resource<IncidentDetail>) {
		const { id } = detail.data!.incident;
		this.id = id;
		this.#detail = detail;
		const when = (event: { incidentId?: string }) => event.incidentId === id;
		this.#room = resource((signal) => loadRoom(id, signal), {
			// What the review learned comes with `incident.updated`.
			on: ['message.added', 'toolcall.changed', 'question.changed', 'page.changed', 'run.changed', 'incident.*'],
			when,
			every: 700
		});
		this.#timeline = resource(timelineLoader(id), { on: ['timeline.appended', 'incident.merged'], when });
	}

	readonly detail = $derived.by(() => this.#detail.data!);
	readonly incident = $derived(this.detail.incident);
	readonly room = $derived.by(() => this.#room.data ?? nothing);
	readonly timeline = $derived.by(() => this.#timeline.data ?? []);
	/** Undefined until there's a story, so "nothing happened yet" isn't said too early. */
	readonly story = $derived.by(() => {
		if (!this.#room.data || !this.#timeline.data) return undefined;
		return buildStory({ ...this.#room.data, timeline: this.#timeline.data, updates: this.detail.updates });
	});
	readonly storyError = $derived.by(() => this.#room.error ?? this.#timeline.error);

	/** Where outsiders read about it, if it's public and there's a status page. */
	readonly publicUrl = $derived.by(() => {
		const { statusUrl } = session.me;
		return this.incident.public && statusUrl ? onStatusPage(statusUrl, `incidents/${this.incident.number}`) : undefined;
	});

	readonly resolved = $derived(this.incident.status === 'resolved');
	readonly checks = $derived.by(() => checksOf(this.detail.checks, this.detail.checkLinks, this.incident));
	readonly failing = $derived(this.checks.filter((c) => c.failing).map((c) => c.check));
	/** The names of the components whose impact someone set by hand. */
	readonly byHand = $derived.by(() => setByHand(this.incident).map((part) => names.component(part.componentId)));
	/** When it ends, in a sentence, with the reason when it doesn't end by itself. */
	readonly ends = $derived.by(() =>
		resolvesWhen({
			automatic: this.incident.automatic,
			holdResolve: this.incident.holdResolve,
			ownerKind: this.incident.ownerKind,
			owner: this.mine ? 'you have' : `${this.owner} has`,
			failing: this.failing.length,
			working: this.liveRun?.status === 'working',
			asking: this.pending.length + this.asking.length > 0,
			byHand: this.byHand,
			resolveSeconds: shared.settings.data?.correlation.resolveSeconds ?? 300
		})
	);
	/** It's still open although none of its checks fails any more. */
	readonly quiet = $derived(!this.resolved && this.incident.automatic && this.checks.length > 0 && this.failing.length === 0);
	/** Nobody has to do anything for it to end. */
	readonly endsByItself = $derived.by(
		() =>
			!this.incident.holdResolve &&
			this.incident.ownerKind !== 'user' &&
			!this.byHand.length &&
			!this.pending.length &&
			!this.asking.length
	);

	readonly run = $derived(this.room.runs.toSorted((a, b) => compareTimes(b.createdAt, a.createdAt))[0]);
	readonly liveRun = $derived(this.room.runs.find((r) => !r.endedAt));
	readonly pending = $derived(this.room.toolCalls.filter((c) => c.status === 'pending_approval'));
	readonly asking = $derived(this.room.questions.filter((q) => q.status === 'open' && !q.quiet));
	/** What it would still like to know after everything recovered. Nothing waits for these. */
	readonly wondering = $derived(this.room.questions.filter((q) => q.status === 'open' && q.quiet));
	readonly page = $derived.by(() => unansweredPage(this.room.pages, this.incident));
	readonly doing = $derived.by(() => {
		const busy = this.room.toolCalls.findLast((c) => c.status === 'running' && c.runId === this.liveRun?.id);
		return doing(this.run, {
			approvals: this.pending,
			questions: this.asking.length,
			running: busy && named(busy.tool, busy.runnerId),
			mine: session.can('responder') && !this.pending.some(needsAdmin)
		});
	});

	readonly mine = $derived.by(() => this.incident.ownerKind === 'user' && this.incident.ownerId === session.user.id);
	readonly owner = $derived.by(() => {
		if (this.incident.ownerKind === 'agent') return 'The responder';
		if (this.incident.ownerKind === 'none') return 'Nobody';
		return this.mine ? 'You' : names.user(this.incident.ownerId);
	});

	/** Puts in an incident that a write returned, then loads the rest that changed with it. */
	async changed(incident?: Incident) {
		const shown = this.#detail.data;
		// By the time a write answers, someone may have gone on to another incident, or a newer copy may be here.
		if (incident && shown?.incident.id === this.id && incident.version >= shown.incident.version) {
			this.#detail.set({ ...shown, incident });
		}
		await this.refresh();
	}

	async refresh() {
		await Promise.all([
			...[this.#detail.refresh(), this.#room.refresh(), this.#timeline.refresh()],
			...[shared.overview.refresh(), shared.waiting.refresh()]
		]);
	}

	/** Takes the incident at once, unless that would stop a command halfway. */
	take(): Promise<unknown> {
		const take = () => this.setOwner('me');
		if (!commandUnderway(this.room.toolCalls)) return take();
		return confirm({ title: `Take #${this.incident.number}?`, body: TAKING_STOPS, action: 'Take it', danger: true, run: take });
	}

	async setOwner(owner: 'me' | 'agent' | 'none') {
		const { id } = this;
		const incident = await call(api.PUT('/api/v1/incidents/{id}/owner', { params: { path: { id } }, body: { owner } }));
		toast.ok(
			{
				me: "You have it. The responder asks before it changes anything now, and can't run its own scripts.",
				agent: 'The responder has it again.',
				none: 'Nobody has it now.'
			}[owner]
		);
		await this.changed(incident);
	}

	/** Takes the incident off the status page, after asking. */
	hide() {
		return confirm({
			title: `Take #${this.incident.number} off the status page?`,
			body: 'Outsiders no longer see it, with everything that was posted about it. Who already read it, or got it by email, still has it.',
			...(this.incident.postmortemPublic && {
				effects: ['The postmortem becomes internal too, and stays that way until someone publishes it again.']
			}),
			action: 'Make it internal',
			danger: true,
			run: async () => {
				await this.#edit({ public: false });
				toast.ok('The incident is internal now.');
			}
		});
	}

	async hold(holdResolve: boolean) {
		await this.#edit({ holdResolve });
		toast.ok(holdResolve ? 'It stays open until someone resolves it.' : 'It can resolve by itself again.');
	}

	/** Says that somebody staged this, or that it was real after all. */
	async setPractice(practice: boolean) {
		const said = practice ? 'This was a practice run' : "This wasn't a practice run";
		const { status, output } = await call(
			api.POST('/api/v1/incidents/{id}/tools/{tool}', {
				params: { path: { id: this.id, tool: 'mark_practice' } },
				body: { args: { said, practice } }
			})
		);
		await this.refresh();
		if (status !== 'succeeded') throw new ApiError(409, output);
		toast.ok(practice ? "It's remembered as a practice run." : 'It counts as a real incident.');
	}

	async #edit(body: { public?: boolean; holdResolve?: boolean }) {
		await this.changed(await call(api.PATCH('/api/v1/incidents/{id}', { params: { path: { id: this.id } }, body })));
	}

	stopResponder() {
		return confirm({
			title: `Stop the responder on #${this.incident.number}?`,
			body: 'It stops in the middle of what it does. A tool that already started still finishes.',
			effects: [
				...(this.pending.length ? ["What it asked to run won't run."] : []),
				...(this.asking.length ? ['Its questions are withdrawn.'] : []),
				'Nobody looks at this incident unless a person does. You can put the responder back on it at any time.'
			],
			action: 'Stop the responder',
			run: async () => {
				await call(api.DELETE('/api/v1/incidents/{id}/run', { params: { path: { id: this.id } } }));
				toast.ok('The responder has stopped.');
				await this.refresh();
			}
		});
	}

	async startResponder() {
		await call(api.POST('/api/v1/incidents/{id}/run', { params: { path: { id: this.id } } }));
		toast.ok('The responder is on it. What it does shows up in the story.');
		await this.refresh();
	}
}

/** "docker_logs on atlas", or only the tool when it has no host. */
import { toolLabels } from '#lib/words.ts';
export function toolName(tool: string) {
	return Object.hasOwn(toolLabels, tool) ? toolLabels[tool]! : tool;
}
export function named(tool: string, runnerId: string | null): string {
	return runnerId ? `${toolName(tool)} on ${names.runner(runnerId)}` : toolName(tool);
}

async function loadRoom(id: string, signal: AbortSignal): Promise<Room> {
	const params = { path: { id } };
	const room = await call(api.GET('/api/v1/incidents/{id}/room', { params, signal }));
	room.suggestions ??= []; // 0.14.0 and older don't send any, and one of those can answer during an upgrade
	// The room has the first messages. A very long conversation needs the rest too.
	let full = room.messages.length >= MESSAGE_PAGE;
	while (full) {
		const after = room.messages.at(-1)!.seq;
		const more = await call(
			api.GET('/api/v1/incidents/{id}/messages', { params: { ...params, query: { after, limit: MESSAGE_PAGE } }, signal })
		);
		room.messages.push(...more);
		full = more.length >= MESSAGE_PAGE;
	}
	return room;
}

/** Entries are only ever added, so later loads ask for the new ones alone. */
function timelineLoader(id: string) {
	let known: TimelineEntry[] = [];
	return async (signal: AbortSignal) => {
		let list = known;
		for (let full = true; full;) {
			const more = await call(
				api.GET('/api/v1/incidents/{id}/timeline', {
					params: { path: { id }, query: { after: list.at(-1)?.seq ?? 0, limit: TIMELINE_PAGE } },
					signal
				})
			);
			list = [...list, ...more];
			full = more.length >= TIMELINE_PAGE;
		}
		known = list;
		return list;
	};
}

const ROOM = Symbol('room');
export const provideRoom = (room: RoomState) => setContext(ROOM, room);
export const useRoom = () => getContext<RoomState>(ROOM);
