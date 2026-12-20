import { describe, expect, it } from 'vitest';
import { blankRule, classAnswer, moved, neverReached, plain, ruleSentence, type RuleDraft } from './rules.ts';

const rule = (it: Partial<RuleDraft>): RuleDraft => ({ ...blankRule, ...it });
const said = (it: Partial<RuleDraft>) =>
	plain(ruleSentence(rule(it), (slug) => ({ mail: 'Mail', photos: 'Photos' })[slug] ?? slug));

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

const tool = (name: string, kind: 'read' | 'operate' | 'write') => ({ name, class: kind, description: '', schema: {} });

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
