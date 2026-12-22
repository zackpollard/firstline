import type { Db, Message, PageDelivery, TimelineEntry, ToolCall } from './db.ts';
import { ranOf } from './helpers.ts';
import { tool } from './tools.ts';

const MIN = 60_000;
const DAY = 24 * 60 * MIN;

/**
 * More of what an incident room can show. #139, the night a power supply failed, has everything a long
 * incident leaves behind: the responder gave up, people were paged in rounds, someone rejected one action
 * and nobody decided on another, and it was written up afterwards.
 */
export function withRooms(db: Db, now: number): Db {
	const start = now - 9 * DAY;
	const at = (minute: number) => new Date(start + minute * MIN).toISOString();
	const of = { incidentId: 'inc_139', runId: 'rsp_139' };
	const agent = { kind: 'agent', id: of.runId } as const;
	const tom = { kind: 'user', id: 'usr_tom' } as const;
	const priya = { kind: 'user', id: 'usr_priya' } as const;
	const system = { kind: 'system' } as const;

	const entry = (
		minute: number,
		kind: TimelineEntry['kind'],
		actor: TimelineEntry['actor'],
		title: string,
		body = '',
		data: object = {}
	): TimelineEntry => ({ seq: 0, id: '', incidentId: of.incidentId, kind, actor, title, body, data, createdAt: at(minute) });

	const message = (minute: number, kind: Message['kind'], body: string, authorId = ''): Message => ({
		...{ seq: 0, id: '', ...of, kind, authorId, body, refId: '' },
		direction: kind === 'text' ? 'out' : 'in',
		...{ createdAt: at(minute), deliverAfter: at(minute), deliveredAt: at(minute + 0.1) }
	});

	const call = (
		minute: number,
		name: string,
		runnerId: string | null,
		args: object,
		output: string,
		extra: Partial<ToolCall> = {}
	): ToolCall => ({
		...{ id: `tcl_139_${minute}`, ...of, actor: agent, tool: name, class: tool(name).class, args, reason: '', runnerId },
		...{ decision: 'allow', decisionWhy: 'The rule “Reading is fine” matches first.', ruleId: 'pol_read', grantId: '' },
		...{
			status: 'succeeded',
			ran: ranOf(extra.status ?? 'succeeded'),
			output,
			isError: false,
			requestedAt: at(minute),
			expiresAt: null,
			decidedAt: null,
			decidedBy: ''
		},
		...{ startedAt: at(minute), deadlineAt: at(minute + 0.5), finishedAt: at(minute + 0.04) },
		...extra
	});
	const asked = (minute: number): Partial<ToolCall> => ({
		...{ decision: 'ask', decisionWhy: 'The rule “Changes need a person” matches first.', ruleId: 'pol_write' },
		...{ startedAt: null, deadlineAt: null, expiresAt: at(minute + 60) }
	});

	const rejected = call(5, 'compose_up', 'run_juno', { project: 'files' }, '', {
		...asked(5),
		reason: 'Files could run on juno until atlas is back. Its newest copy there is from last night.',
		...{ status: 'rejected', decidedAt: at(8), decidedBy: 'usr_tom', decidedVia: 'Telegram', finishedAt: at(8) }
	});
	const toolCalls = [
		call(
			0.95,
			'docker_ps',
			'run_atlas',
			{},
			"It didn't run. The call never reached the runner. Check that the runner is online.",
			{ status: 'failed', ran: 'no', isError: true, finishedAt: at(0.96) }
		),
		call(1, 'http_check', 'run_juno', { url: 'http://atlas:9100/' }, 'GET http://atlas:9100/\nconnect: no route to host\n', {
			...{ status: 'failed', isError: true, finishedAt: at(1.2) }
		}),
		call(
			2,
			'journal',
			'run_juno',
			{ unit: 'nut-monitor', since: '20 min ago' },
			[
				'nut-monitor: UPS cupboard@juno on line power',
				'nut-monitor: UPS cupboard@juno load 14% (was 61%)',
				'nut-monitor: UPS cupboard@juno battery 100%'
			].join('\n')
		),
		call(3, 'docker_restart', 'run_juno', { container: 'mail' }, '', {
			reason: 'Mail waits for a disk on atlas and answers slowly.',
			...{ decision: 'deny', decisionWhy: 'Mail is touchy. Leave it to a person.', ruleId: 'pol_mail' },
			...{ status: 'denied', startedAt: null, deadlineAt: null, finishedAt: at(3) }
		}),
		rejected,
		call(
			58,
			'docker_ps',
			'run_atlas',
			{},
			'NAME            STATUS\nphotos-web      Up 3 minutes (healthy)\nphotos-db       Up 3 minutes\nfiles           Up 3 minutes (healthy)\nfilms           Up 2 minutes (health: starting)\n',
			{
				...{ actor: priya, runId: null, decisionWhy: 'You ran it yourself, so nobody else had to approve it.' }
			}
		),
		call(
			59,
			'docker_network_connect',
			'run_atlas',
			{
				container: 'films',
				network: 'edge',
				containerId: 'a1'.repeat(32),
				image: 'sha256:' + 'b2'.repeat(32),
				expected: 'Films can reach the proxy again.'
			},
			'Connected films to edge',
			{
				decision: 'ask',
				ruleId: 'pol_write',
				once: true,
				decisionWhy: 'A person must approve each connection.',
				reason: 'Films lost its connection to edge when power returned. Disconnect it again to undo this.',
				decidedBy: priya.id,
				decidedAt: at(59.1),
				startedAt: at(59.1),
				finishedAt: at(59.2)
			}
		),
		call(60, 'docker_restart', 'run_atlas', { container: 'films' }, 'films restarted\n', {
			...{ actor: priya, runId: null, reason: 'The network is back. Films still needs to reopen its connection.' },
			decisionWhy: 'You ran it yourself, so nobody else had to approve it.'
		}),
		call(
			56,
			'docker_restart',
			'run_atlas',
			{ container: 'photos-web' },
			"The call didn't complete: the runner disconnected\nIt may have run, so check before repeating it.",
			{
				...{ actor: priya, runId: null, reason: 'It started before its database did.' },
				...{ status: 'failed', ran: 'unknown', isError: true },
				...{ decisionWhy: 'You ran it yourself, so nobody else had to approve it.', finishedAt: at(56.5) }
			}
		)
	] as ToolCall[];

	const delivery = (
		id: number,
		minute: number,
		step: number,
		userId: string,
		kind: 'pushover' | 'telegram' | 'ntfy' | 'email',
		extra = {}
	) =>
		({
			...{ id: `dlv_139_${id}`, pageId: 'pag_139', userId, channelId: null, channelKind: kind, step, round: 0 },
			...{
				status: 'sent',
				attempts: 1,
				nextAttemptAt: null,
				error: '',
				createdAt: at(minute),
				sentAt: at(minute),
				ackedAt: null
			},
			...extra
		}) as PageDelivery;
	const pages = db.pages.map((page) =>
		page.id === 'pag_139'
			? {
					...page,
					createdAt: at(0.1),
					deliveries: [
						delivery(1, 0.1, 0, 'usr_tom', 'pushover'),
						delivery(2, 0.1, 0, 'usr_tom', 'telegram', {
							status: 'failed',
							attempts: 4,
							error: 'Telegram answered 403',
							sentAt: null
						}),
						delivery(3, 5.5, 1, 'usr_priya', 'ntfy', { status: 'acked', ackedAt: at(6) }),
						delivery(4, 5.5, 1, 'usr_priya', 'email')
					]
				}
			: page
	);

	const told = [
		entry(0.1, 'page', system, 'Someone is needed', 'The incident is critical.', { pageId: 'pag_139' }),
		entry(0.15, 'page', system, 'Paged Tom Okafor (Phone)', '', { pageId: 'pag_139', round: 0, step: 0 }),
		entry(
			5,
			'page',
			agent,
			'Someone is needed: approval for compose_up on juno',
			`compose_up on juno (write)\nproject: "files"`,
			{
				pageId: 'pag_139',
				toolCallId: rejected.id
			}
		),
		entry(5.55, 'page', system, 'Paged Priya Raman (Phone, Email)', '', { pageId: 'pag_139', round: 0, step: 1 }),
		entry(6, 'page', tom, 'Tom Okafor saw the page, from the link on their phone', '', { pageId: 'pag_139' }),
		entry(
			8,
			'approval',
			tom,
			'Rejected compose_up on juno',
			'Last night’s copy is too old. People would edit it and lose that later.',
			{
				toolCallId: rejected.id
			}
		),
		entry(
			11,
			'responder',
			system,
			'The responder handed over',
			'It can’t reach atlas, and nothing it may do from another host would help.'
		),
		entry(14, 'note', tom, 'Note', 'On my way. The spare supply is on the shelf above the breakers.'),
		entry(
			34,
			'status',
			tom,
			'Status changed from investigating to identified',
			'One of the two supplies is dead, and the other was on the strip that tripped.',
			{
				from: 'investigating',
				to: 'identified'
			}
		),
		entry(41, 'update', tom, 'Public update edited', '', { updateId: 'upd_139' }),
		entry(55, 'status', tom, 'Status changed from identified to monitoring', '', { from: 'identified', to: 'monitoring' }),
		entry(59.2, 'tool', agent, 'Connected films to edge', 'The network is back. Films still needs a restart.', {
			toolCallId: 'tcl_139_59'
		}),
		entry(75, 'postmortem', tom, 'Postmortem published')
	];
	const messages = [
		message(0.4, 'brief', 'atlas is down, and six things that need it. Nothing on atlas answers, and its runner has gone.'),
		{
			...message(
				0.6,
				'note',
				'Your last turn was cut short, so some of the messages after this one may be repeats. You hadn’t called any tools in it.'
			),
			refId: 'restart'
		},
		message(0.9, 'text', 'Everything that fails runs on atlas, so I’ll look at atlas from juno instead of at each service.'),
		message(
			2.2,
			'text',
			'atlas isn’t on the network at all. The UPS says its load fell from 61% to 14% at the same moment, so atlas has **lost power**. It didn’t crash, and the network is fine.'
		),
		message(
			4.6,
			'text',
			'I can’t switch anything on from here. I could bring Files up on juno from last night’s copy, so I’ll ask about that.'
		),
		message(9, 'human', 'Don’t try anything else on juno please. I’ll go down and look.', 'usr_tom'),
		message(10, 'text', 'Understood. A person has to look at the power in the cupboard. I’ve put what I know in the summary.')
	];

	// What was there already: the opening, the updates and the end. Their IDs and places are worked out again.
	const timeline = [...db.timeline, ...told]
		.toSorted((a, b) => a.createdAt.localeCompare(b.createdAt))
		.map((e, i) => ({ ...e, seq: i + 1, id: `tml_${i + 1}` }));
	return {
		...db,
		pages,
		timeline,
		toolCalls: [...toolCalls, ...db.toolCalls],
		messages: [...messages, ...db.messages]
			.toSorted((a, b) => a.createdAt.localeCompare(b.createdAt))
			.map((m, i) => ({ ...m, seq: i + 1, id: `msg_${i + 1}` })),
		updates: [
			...db.updates,
			{
				...{ id: 'upd_139', incidentId: of.incidentId, maintenanceId: null, status: 'identified', actor: tom },
				body: "A power supply failed. Nothing is lost. We're swapping it, and expect everything back by **20:00**.",
				...{ createdAt: at(35), editedAt: at(41) }
			}
		],
		incidents: db.incidents.map((i) => (i.id === of.incidentId ? { ...i, acknowledgedAt: at(6) } : i)),
		runs: db.runs.map((run) =>
			run.id === of.runId
				? {
						...run,
						...{ turns: 5, actions: 1, activeMs: 4 * MIN, costUsd: 0.38, endedAt: at(11), updatedAt: at(11) },
						error: 'It can’t reach atlas, and nothing it may do from another host would help.'
					}
				: run
		)
	};
}
