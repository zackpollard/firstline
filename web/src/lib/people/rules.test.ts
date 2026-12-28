import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import {
	blankRule,
	classAnswer,
	limitHelp,
	moved,
	neverReached,
	plain,
	ruleBody,
	ruleSentence,
	standsIn,
	stillAsks,
	toDraft,
	type RuleDraft
} from './rules.ts';

const rule = (it: Partial<RuleDraft>): RuleDraft => ({ ...blankRule, ...it });
const said = (it: Partial<RuleDraft>) =>
	plain(ruleSentence(rule(it), (slug) => ({ mail: 'Mail', photos: 'Photos' })[slug] ?? slug));

describe('a rule that stands in for a person', () => {
	const shared = JSON.parse(readFileSync('../internal/policy/testdata/pins.json', 'utf8')) as {
		tool: string;
		stands: boolean;
		rule: Partial<RuleDraft>;
	}[];
	it.each(shared)('says enough about $tool in $rule, as on the server: $stands', ({ tool, stands, rule: it }) => {
		expect(standsIn(rule({ effect: 'allow', ...it }), tool)).toBe(stands);
	});
});

describe('a rule in words', () => {
	it.each<[Partial<RuleDraft>, string]>([
		[
			{ effect: 'allow', classes: ['platform', 'read'] },
			"It may update the incident's records and look at things without asking."
		],
		[
			{ effect: 'allow', classes: ['operate'], maxPerIncident: 3 },
			'It may restart or nudge things without asking, up to 3 times on the same target in one incident. After that it asks.'
		],
		[{ effect: 'ask', classes: ['write'] }, 'It has to ask before changing data or configuration.'],
		[{ effect: 'deny', classes: ['dangerous'] }, 'It may never run arbitrary commands.'],
		[{ effect: 'deny' }, 'It may never do anything.'],
		[
			{ effect: 'deny', classes: ['operate', 'write', 'dangerous'], components: ['mail', 'photos'] },
			'It may never restart or nudge things, change data or configuration or run arbitrary commands while Mail or Photos is affected.'
		],
		[
			{ effect: 'allow', tools: ['script_rerun-backup'], runners: ['atlas'], maxPerIncident: 1 },
			'It may use script_rerun-backup on atlas without asking, once on the same target in one incident. After that it asks.'
		],
		[
			{ effect: 'ask', tools: ['storage__set_quota'], args: { quota: '[1-9][0-9]G' }, autonomousEffect: 'allow' },
			"It has to ask before using storage__set_quota when its quota matches [1-9][0-9]G. In autonomous mode it doesn't ask."
		],
		[
			{ effect: 'ask', classes: ['operate'], autonomousEffect: 'allow', maxPerIncident: 2 },
			"It has to ask before restarting or nudging things. In autonomous mode it doesn't ask, up to twice on the same target in one incident."
		],
		[
			{
				effect: 'allow',
				tools: ['run_command'],
				runners: ['*'],
				args: { command: 'zpool status [A-Za-z0-9_][A-Za-z0-9_.:@+-]*', container: '' },
				maxPerIncident: 5
			},
			'It may use run_command on any host when its command is zpool status {name} and it has no container without asking, up to 5 times in one incident. After that it asks.'
		],
		[
			{ effect: 'allow', tools: ['docker_restart'], runners: ['atlas'], args: { container: '(?:web|worker)' } },
			'It may use docker_restart on atlas when its container is web or worker without asking.'
		],
		[
			{
				effect: 'allow',
				tools: ['propose_change'],
				args: { repository: 'deploy', files: '[A-Za-z0-9_][A-Za-z0-9_.:@+-]*/health\\.yaml' }
			},
			'It may use propose_change when its repository is deploy and every file it changes is {name}/health.yaml without asking.'
		],
		[
			{ effect: 'deny', tools: ['propose_change'], args: { files: 'secrets/.*' } },
			'It may never use propose_change when any file it changes matches secrets/.*.'
		],
		[
			{ effect: 'deny', tools: ['docker_*', 'shell'], classes: ['write'], runners: ['web-*'] },
			'It may never use any tool named like docker_* or shell, if they change data or configuration on hosts named like web-*.'
		]
	])('%o', (it, sentence) => expect(said(it)).toBe(sentence));

	it('sets patterns and names apart', () => {
		expect(ruleSentence(rule({ effect: 'deny', tools: ['docker_*'] }))).toEqual([
			{ text: 'It may never use any tool named like ' },
			{ text: 'docker_*', code: true },
			{ text: '.' }
		]);
	});
});

describe('a rule for what always asks', () => {
	const all = ['run_command', 'docker_network_connect', 'propose_change', 'docker_logs'].map((name) => ({ name }));
	const says = (it: Partial<RuleDraft>, tools = all) => stillAsks(rule({ effect: 'allow', ...it }), tools);
	const command: Partial<RuleDraft> = {
		tools: ['run_command'],
		runners: ['atlas'],
		args: { command: 'zpool status tank', container: '' }
	};

	it('says nothing once the rule names the tool, the hosts and what it does', () => {
		expect(says(command)).toBeUndefined();
		expect(says({ ...command, runners: ['*'] })).toBeUndefined();
		expect(says({ tools: ['propose_change'], args: { repository: '', files: 'docs/readme\\.md' } })).toBeUndefined();
		expect(says({ tools: ['docker_logs'] })).toBeUndefined();
	});

	it('says what to do otherwise', () => {
		expect(says({ classes: [], tools: ['run_*'] })).toBe(
			'It still asks for run_command. Name it under Tools instead of a pattern, and say the hosts, command and container. Leave a pattern empty for “not given, or empty”.'
		);
		expect(says({ classes: ['dangerous'] })).toBe(
			'It still asks for run_command. Name it under Tools, choose no kind of action, and say the hosts, command and container. Leave a pattern empty for “not given, or empty”.'
		);
		expect(says({ ...command, args: { command: 'uptime' } })).toBe(
			'It still asks for run_command. Say the container. Leave a pattern empty for “not given, or empty”.'
		);
		expect(says({ ...command, runners: [] })).toBe('It still asks for run_command. Say the hosts.');
		expect(says({ ...command, tools: ['run_command', 'docker_l*'] })).toBe(
			'It still asks for run_command. Take the patterns out of Tools.'
		);
	});

	it.each(['.*', '[^\\n]*(?:\\n.*)*', '(?:.|\\n)+'])('takes the pattern %s for saying nothing', (any) => {
		expect(says({ ...command, args: { command: any, container: '' } })).toBe(
			'It still asks for run_command. Say which command it means, because the pattern fits any.'
		);
		expect(says({ tools: ['propose_change'], args: { repository: 'deploy', files: any } })).toMatch(/Say which files it means/);
	});

	it('names several, and only those there are', () => {
		expect(says({})).toBe(
			'It still asks for run_command, docker_network_connect and propose_change. To let one of them run, make a rule that names it and says exactly what it may do.'
		);
		expect(says({}, [{ name: 'docker_logs' }])).toBeUndefined();
	});

	it('is only about rules that let something run', () => {
		expect(says({ effect: 'ask' })).toBeUndefined();
		expect(says({ effect: 'ask', autonomousEffect: 'allow' })).toBeDefined();
	});

	it('keeps an empty pattern, which means that the argument isn’t given', () => {
		const draft = toDraft(rule({ effect: 'allow', name: 'Pools', ...command }));
		expect(ruleBody(draft).args).toEqual({ command: 'zpool status tank', container: '' });
	});
});

const tool = (name: string, kind: 'read' | 'operate' | 'write') => ({ name, class: kind, description: '', schema: {} });

describe('what a limit counts', () => {
	const help = (...tools: string[]) => limitHelp({ tools });
	it('is everything together only for what needs a person', () => {
		expect(help('run_command', 'propose_change')).toMatch(/^Counts everything that this rule lets run in one incident\./);
		expect(help()).toMatch(/^Counts each tool, host and target by itself, .+ Only what a host doesn’t list counts together,/);
		expect(help('docker_restart')).toBe(help());
		expect(help('docker_logs', 'run_command')).toContain('Only run_command and what a host doesn’t list count together, for');
	});
});

describe('the order of rules', () => {
	const tools = [tool('docker_ps', 'read'), tool('docker_restart', 'operate'), tool('compose_up', 'write')];

	it('shows which rules never get a say', () => {
		const rules = [
			rule({ effect: 'allow', classes: ['operate'] }),
			rule({ effect: 'deny', tools: ['docker_restart'] }),
			rule({ effect: 'ask', tools: ['docker_*'] })
		];
		expect(rules.map((_, i) => neverReached(rules, i, tools))).toEqual([false, true, false]);
	});

	it('doesn’t count rules above that are off or only apply sometimes', () => {
		const below = rule({ effect: 'deny', tools: ['docker_restart'] });
		const off = rule({ effect: 'allow', classes: ['operate'], enabled: false });
		expect(neverReached([off, below], 1, tools)).toBe(false);
		expect(neverReached([rule({ effect: 'allow', runners: ['atlas'] }), below], 1, tools)).toBe(false);
	});

	it('moves one, and stops at the ends', () => {
		expect(moved(['a', 'b', 'c'], 2, -1)).toEqual(['a', 'c', 'b']);
		expect(moved(['a', 'b', 'c'], 0, -1)).toEqual(['a', 'b', 'c']);
	});
});

describe('what each mode allows', () => {
	const rules = [
		rule({ name: 'Mail', effect: 'deny', classes: ['operate', 'write'], components: ['mail'] }),
		rule({ name: 'Restarts', effect: 'allow', classes: ['operate'], maxPerIncident: 3 }),
		rule({ name: 'Writes', effect: 'ask', classes: ['write'], autonomousEffect: 'allow' })
	];

	it('follows the rules, and asks about every action in observe mode', () => {
		expect(classAnswer(rules, 'operate', 'observe')).toMatchObject({ effect: 'ask', limit: null });
		expect(classAnswer(rules, 'operate', 'assist')).toMatchObject({ effect: 'allow', limit: 3, exceptions: [{ name: 'Mail' }] });
		expect(classAnswer(rules, 'write', 'assist').effect).toBe('ask');
		expect(classAnswer(rules, 'write', 'autonomous').effect).toBe('allow');
	});

	it('points out rules above that only differ in how often', () => {
		const unlimited = rule({ name: 'Films any time', effect: 'allow', tools: ['docker_restart'] });
		const found = classAnswer([unlimited, ...rules.slice(1)], 'operate', 'assist');
		expect(found).toMatchObject({ limit: 3, exceptions: [{ name: 'Films any time' }] });
		expect(classAnswer([unlimited, ...rules.slice(1)], 'operate', 'observe').exceptions).toEqual([]);
	});

	it('looks freely and asks about the rest when no rule matches', () => {
		expect(classAnswer([], 'read', 'observe').effect).toBe('allow');
		expect(classAnswer([], 'dangerous', 'autonomous').effect).toBe('ask');
	});
});
