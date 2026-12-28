import type { AskedCall, Db, PolicyRule, TimelineEntry, ToolCall } from './db.ts';
import { ruleWords, type Suggestion } from './suggestions.ts';

const MIN = 60_000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;

const NAME = '[A-Za-z0-9_][A-Za-z0-9_.:@+-]*';

/**
 * Rules that the responder suggested: one from an incident that's still open, one that the review of a resolved
 * one came up with, one that an admin changed and approved, and one from somebody's own agent that got a no.
 */
export function withSuggestions(db: Db, now: number): Db {
	const at = (msAgo: number) => new Date(now - msAgo).toISOString();
	const toolCalls: ToolCall[] = [];
	const timeline: TimelineEntry[] = [];
	const suggestions: Suggestion[] = [];

	const call = (number: number, msAgo: number, id: string, it: Partial<ToolCall> & Pick<ToolCall, 'tool' | 'class' | 'args'>) => {
		const incidentId = `inc_${number}`;
		const agent = { kind: 'agent', id: `rsp_${number}` } as const;
		toolCalls.push({
			...{ id, incidentId, runId: agent.id, actor: agent, reason: '', runnerId: null, grantId: '', ruleId: '' },
			...{ decision: 'allow', decisionWhy: '', decidedAt: null, decidedBy: '', expiresAt: null },
			...{ status: 'succeeded', ran: 'yes', output: '', isError: false },
			...{ requestedAt: at(msAgo), startedAt: at(msAgo), deadlineAt: at(msAgo - MIN), finishedAt: at(msAgo - 900) },
			...it
		});
		return { incidentId, agent };
	};
	/** A command that a person was asked about and approved a minute later. */
	const pool = (number: number, msAgo: number, id: string, by: string, reason: string, output: string) =>
		call(number, msAgo, id, {
			...{ tool: 'run_command', class: 'dangerous', runnerId: 'run_atlas', once: true, reason, output },
			args: { command: 'zpool status tank', expected: 'Every disk is online, without errors.', seconds: 20, uid: '1000' },
			...{ decision: 'ask', decisionWhy: 'A person must approve each command.', ruleId: 'pol_script' },
			...{ decidedBy: by, decidedAt: at(msAgo - MIN), startedAt: at(msAgo - MIN), finishedAt: at(msAgo - MIN - 1_200) }
		});
	const healthy = `  pool: tank\n state: ONLINE\n  scan: scrub repaired 0B in 05:12:44 with 0 errors\n\n\tNAME        STATE     READ WRITE CKSUM\n\ttank        ONLINE       0     0     0\n\t  mirror-0  ONLINE       0     0     0\n\nerrors: No known data errors\n`;

	const rule = (name: string, it: Partial<PolicyRule>): PolicyRule => ({
		...{ id: '', position: 0, name, tools: [], classes: [], runners: [], components: [], args: {} },
		...{ effect: 'allow', autonomousEffect: null, maxPerIncident: null, reason: '', enabled: true, managed: false },
		...{ createdAt: at(0), updatedAt: at(0), ...it }
	});
	const suggest = (number: number, msAgo: number, it: Pick<Suggestion, 'rule' | 'client' | 'claims' | 'asked' | 'answer'>) => {
		const id = `tcl_${number}_rule`;
		const token = it.client ? db.tokens.find((t) => t.name === it.client)! : undefined;
		const { incidentId, agent } = call(number, msAgo, id, {
			...{ tool: 'suggest_rule', class: 'platform', decisionWhy: 'Suggesting a rule changes nothing.' },
			...(token && { actor: { kind: 'token', id: token.id }, runId: null }),
			args: { name: it.rule.name, tools: it.rule.tools, ...it.claims },
			output: 'Suggested. An admin can approve it for 14 days, also after the incident.'
		});
		suggestions.push({ id, incidentId, suggestedAt: at(msAgo), until: at(msAgo - 14 * DAY), ...it });
		const entry = (ago: number, actor: TimelineEntry['actor'], title: string, body: string) =>
			timeline.push({
				...{ seq: 0, id: '', incidentId, kind: 'approval', actor, title, body, data: { toolCallId: id } },
				createdAt: at(ago)
			});
		entry(msAgo, token ? { kind: 'token', id: token.id } : agent, `Suggested a rule: ${it.rule.name}`, `${ruleWords(it.rule)}.`);
		if (it.answer)
			entry(
				now - Date.parse(it.answer.decidedAt),
				{ kind: 'user', id: it.answer.decidedBy },
				`${it.answer.state === 'approved' ? 'Approved' : 'Declined'} the rule “${it.rule.name}”`,
				it.answer.why ?? `${ruleWords(it.rule)}.`
			);
	};
	const asked = (callId: string, number: number, msAgo: number, words: string, by: string): AskedCall => ({
		...{ callId, incidentNumber: number, at: at(msAgo), words, answer: 'approved', by }
	});

	// #143, which is still open.
	const why = 'The worker stops in the middle of reading. I want to know whether the disks under it are fine.';
	pool(143, 4.8 * HOUR, 'tcl_143_pool', 'usr_priya', why, healthy);
	pool(138, 12 * DAY - 3 * MIN, 'tcl_138_pool', 'usr_tom', 'Imports write slowly, so a disk may be failing.', healthy);
	const pools = [
		asked('tcl_143_pool', 143, 4.8 * HOUR, 'Run a script on atlas', 'usr_priya'),
		asked('tcl_138_pool', 138, 12 * DAY - 3 * MIN, 'Run a script on atlas', 'usr_tom')
	];
	suggest(143, 4.1 * HOUR, {
		rule: rule('Pool status', {
			...{ tools: ['run_command'], runners: ['atlas'], maxPerIncident: 5 },
			args: { command: `zpool status ${NAME}`, container: '' }
		}),
		claims: {
			needed: 'To see whether the disks under the backup were healthy before I looked any further.',
			also: 'The same look at any other pool on atlas. It only reads, and can’t change a pool.',
			why: 'Trouble with backups and slow apps both start with this question, and at night the answer waits for somebody to wake up.'
		},
		asked: { times: 2, approved: 2, declined: 0, unanswered: 0, needed: pools.slice(0, 1), examples: pools }
	});

	// #140, from the review after it was resolved.
	const changes = db.toolCalls
		.filter((c) => c.tool === 'propose_change' && ['inc_140', 'inc_138'].includes(c.incidentId ?? ''))
		.toSorted((a, b) => b.requestedAt.localeCompare(a.requestedAt))
		.map((c) =>
			asked(c.id, Number(c.incidentId!.slice(4)), now - Date.parse(c.requestedAt), 'Change files in deploy', 'usr_priya')
		);
	suggest(140, 3 * DAY - 14 * MIN, {
		rule: rule('Health checks in deploy', {
			...{ tools: ['propose_change'], maxPerIncident: 3 },
			args: { repository: 'deploy', files: `${NAME}/health\\.yaml` }
		}),
		claims: {
			needed: 'To point the health check of Music at /ready, and back again when Music rolled back.',
			also: 'The same for the health check of every other app in this repository, and for nothing else in it.',
			why: 'New releases keep moving their health check. The fix is one line, and the repository tests it before it merges anything.'
		},
		asked: {
			...{ times: changes.length, approved: changes.length, declined: 0, unanswered: 0 },
			...{ needed: changes.filter((c) => c.incidentNumber === 140), examples: changes }
		}
	});

	// What the rule from #139 did there: nobody had to be asked again.
	call(140, 3 * DAY - 3.3 * MIN, 'tcl_140_edge', {
		...{ tool: 'docker_network_connect', class: 'write', runnerId: 'run_atlas', once: true, output: 'Connected music to edge' },
		args: {
			...{ container: 'music', network: 'edge', containerId: 'c3'.repeat(32), image: 'sha256:' + 'd4'.repeat(32) },
			expected: 'The proxy reaches Music again.'
		},
		reason: 'Music came back without this network when it rolled back. Disconnect it again to undo this.',
		decisionWhy: 'The rule “Back onto the edge network” allows docker_network_connect of music on atlas without asking.',
		ruleId: 'pol_edge'
	});

	// #139, which became a rule. Priya made its limit smaller.
	const added = db.policyRules.find((r) => r.id === 'pol_edge')!;
	const edge = asked('tcl_139_59', 139, 9 * DAY - 59 * MIN, 'Connect films to the network edge on atlas', 'usr_priya');
	suggest(139, 9 * DAY - 77 * MIN, {
		rule: rule('Back onto the edge network', {
			...{ tools: ['docker_network_connect'], runners: ['atlas'], maxPerIncident: 5 },
			args: { container: NAME, network: 'edge' }
		}),
		claims: {
			needed: 'To connect Films to the proxy again after the power came back.',
			also: 'The same for every container on atlas, but only to this one network.',
			why: 'After an outage several apps can lose this network at once, and none of them can be reached until it’s back.'
		},
		asked: { times: 1, approved: 1, declined: 0, unanswered: 0, needed: [edge], examples: [edge] },
		answer: { state: 'approved', ruleId: 'pol_edge', edited: true, decidedBy: 'usr_priya', decidedAt: at(8.4 * DAY), as: added }
	});

	// #138, where the agent on somebody's laptop helped. It got a no.
	const recipes = changes.filter((c) => c.incidentNumber === 138);
	suggest(138, 12 * DAY - 38 * MIN, {
		client: 'Laptop agent',
		rule: rule('Anything of Recipes', {
			...{ tools: ['propose_change'], maxPerIncident: 3 },
			args: { repository: 'deploy', files: `recipes/${NAME}` }
		}),
		claims: {
			needed: 'To correct the path of the health check.',
			also: 'Every other file of Recipes, such as its compose file.',
			why: 'Recipes changes often, and most of its incidents end with a small edit.'
		},
		asked: { times: 1, approved: 1, declined: 0, unanswered: 0, needed: recipes, examples: recipes },
		answer: {
			...{ state: 'declined', decidedBy: 'usr_priya', decidedAt: at(11.6 * DAY), decidedVia: 'Telegram' },
			why: 'Too wide. Health checks are fine, the rest I want to read first.'
		}
	});

	return { ...db, suggestions, toolCalls: [...db.toolCalls, ...toolCalls], timeline: [...db.timeline, ...timeline] };
}
