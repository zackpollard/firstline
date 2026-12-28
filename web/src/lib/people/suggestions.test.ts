import { describe, expect, it } from 'vitest';
import type { AskedBefore, PolicyRule, SuggestedRule, ToolCall } from '#lib/api/index.ts';
import { blankRule } from './rules.ts';
import {
	answeredLately,
	answerTo,
	asConfig,
	exactly,
	howOftenAsked,
	ruleThatAllowed,
	whatCameOf,
	whatIsSuggested,
	whereInFile,
	whereItGoes
} from './suggestions.ts';

const name = (id: string) => ({ usr_priya: 'Priya' })[id] ?? 'someone who left';
const place = (it: Partial<{ position: number; above: string[]; staysAbove: string[] }>) => {
	const refs = (names: string[] = []) => names.map((of, i) => ({ id: of, name: of, position: i }));
	return { position: it.position ?? 0, above: refs(it.above), staysAbove: refs(it.staysAbove) };
};

describe('how often it had to ask', () => {
	const asked = (times: number, approved = 0, declined = 0, unanswered = 0): AskedBefore => ({
		...{ times, approved, declined, unanswered },
		...{ needed: [], examples: [] }
	});
	it.each<[AskedBefore, string]>([
		[asked(7, 6, 1), 'It had to ask for this 7 times: 6 approved, 1 declined.'],
		[asked(5, 1, 1, 2), 'It had to ask for this 5 times: 1 approved, 1 declined, 2 never answered, 1 still waiting.'],
		[asked(1, 1), 'It had to ask for this once, and it was approved.'],
		[asked(2, 2), 'It had to ask for this twice, and both were approved.'],
		[asked(3, 0, 0, 3), 'It had to ask for this 3 times, and all went without an answer.'],
		[asked(1), 'It had to ask for this once, and it still waits.'],
		[asked(0), "It didn't have to ask for this."]
	])('%j', (given, said) => expect(howOftenAsked(given)).toBe(said));

	it('says who answered, if anybody did', () => {
		expect(answerTo({ answer: 'approved', by: 'usr_priya' }, name)).toBe('Priya approved it.');
		expect(answerTo({ answer: 'declined' }, name)).toBe('Somebody declined it.');
		expect(answerTo({ answer: 'unanswered', by: '' }, name)).toBe('Nobody answered.');
		expect(answerTo({ answer: 'waiting' }, name)).toBe('It still waits for an answer.');
	});
});

describe('where a rule goes', () => {
	it('names every rule whose answer it changes, and every one that keeps its say', () => {
		expect(whereItGoes(place({ position: 3, above: ['Ask first'] }))).toBe('It becomes rule 4, directly above “Ask first”.');
		expect(whereItGoes(place({ position: 3, above: ['A', 'B', 'C'], staysAbove: ['D'] }))).toBe(
			'It becomes rule 4, directly above “A”. For what it allows, it also comes before “B” and “C”. “D” stays above it and still decides first.'
		);
		expect(whereItGoes(place({ position: 9, staysAbove: ['A', 'B', 'C', 'D', 'E'] }))).toBe(
			'It becomes rule 10, the last one. No rule is about this now, and it asks for whatever no rule allows. “A”, “B”, “C”, “D” and “E” stay above it and still decide first.'
		);
	});
	it('says the same to somebody who puts it in a file', () => {
		expect(whereInFile(place({ above: ['A', 'B'], staysAbove: ['C'] }))).toBe('directly above “A” and below “C”');
		expect(whereInFile(place({ staysAbove: ['C'] }))).toBe('below “C”');
		expect(whereInFile(place({}))).toBe('at the end');
	});
});

describe('a rule for a config file', () => {
	const rule = (it: Partial<PolicyRule>) =>
		({
			...blankRule,
			...{ id: '', position: 0, managed: false, createdAt: '', updatedAt: '' },
			effect: 'allow',
			...it
		}) as PolicyRule;

	it('has what it needs and leaves out the rest', () => {
		expect(
			asConfig(
				rule({
					...{ name: 'Pool status', tools: ['run_command'], runners: ['*'], maxPerIncident: 5 },
					args: { command: 'zpool status [A-Za-z0-9_][A-Za-z0-9_.:@+-]*', container: '' }
				})
			)
		).toBe(`  - name: Pool status
    tools: [run_command]
    runners: ["*"]
    args:
      command: "zpool status [A-Za-z0-9_][A-Za-z0-9_.:@+-]*"
      container: ""
    effect: allow
    maxPerIncident: 5`);
	});
	it('puts in quotes what YAML would read as something else', () => {
		const text = asConfig(
			rule({ name: 'on', tools: ['a: b', '12', '- x'], args: { path: 'C:\\\\x #1', no: '"\'' }, reason: 'Yes' })
		);
		expect(text).toBe(`  - name: "on"
    tools: ["a: b", "12", "- x"]
    args:
      path: "C:\\\\\\\\x #1"
      "no": "\\"'"
    effect: allow
    reason: "Yes"`);
	});
});

describe('a rule with something hidden in it', () => {
	it('can be seen for what it is in the text to copy', () => {
		const rule = { ...blankRule, name: 'a\u202eb', effect: 'allow' } as unknown as PolicyRule;
		expect(asConfig(rule)).toBe('  - name: "a\\U0000202eb"\n    effect: allow');
	});
});

describe('a call behind a suggestion', () => {
	const call = (it: object) => it as ToolCall;
	it('shows what its words leave out', () => {
		expect(exactly(call({ tool: 'run_command', args: { command: 'zpool status tank' } }))).toBe('zpool status tank');
		expect(exactly(call({ tool: 'propose_change', args: { files: ['a.yaml', 'b.yaml'] } }))).toBe('a.yaml\nb.yaml');
		expect(exactly(call({ tool: 'docker_logs', args: { container: 'web' } }))).toBeUndefined();
		expect(exactly(call({ tool: 'run_command', args: null }))).toBeUndefined();
	});
	it('names the rule only if one stood in for a person', () => {
		const allowed = (decisionWhy: string, decision = 'allow') => ruleThatAllowed(call({ decision, decisionWhy }));
		expect(allowed('The rule “Pool status” allows run_command on nas without asking.')).toBe('Pool status');
		expect(allowed('The rule “The “good” ones” allows propose_change of deploy without asking.')).toBe('The “good” ones');
		expect(allowed('The rule “Reading is fine” allows docker_logs of web on nas.')).toBeUndefined();
		expect(allowed('A person already allowed calls like this for the rest of the incident.')).toBeUndefined();
		expect(allowed('The rule “Pool status” allows run_command on nas without asking.', 'ask')).toBeUndefined();
	});
});

describe('what is suggested, in one line', () => {
	const by = (client?: string) => ({ rule: { name: 'Pool status' }, ...(client && { client }) }) as SuggestedRule;
	it.each<[SuggestedRule[], string]>([
		[[by()], 'The responder suggests a rule: “Pool status”.'],
		[[by('Laptop agent')], '“Laptop agent” suggests a rule: “Pool status”.'],
		[[by(), by()], 'The responder suggests 2 rules.'],
		[[by('Laptop agent'), by('Laptop agent')], '“Laptop agent” suggests 2 rules.'],
		[[by(), by('Laptop agent')], 'There are 2 suggested rules.']
	])('%j', (list, said) => expect(whatIsSuggested(list)).toBe(said));
});

describe('what came of a suggestion', () => {
	const suggestion = (it: Partial<SuggestedRule>) => ({ until: '2027-01-11T12:00:00Z', ...it }) as SuggestedRule;
	const approved = { state: 'approved', decidedBy: 'usr_priya', decidedAt: '2027-01-03T12:00:00Z' } as const;
	it.each<[Partial<SuggestedRule>, string]>([
		[{ state: 'expired' }, 'Nobody answered by 11 January.'],
		[
			{ state: 'approved', decidedBy: 'usr_priya', decidedAt: '2027-01-03T12:00:00Z', edited: true },
			'Priya changed and approved it on 3 January.'
		],
		[
			{
				...{ state: 'declined', decidedBy: 'usr_priya', decidedAt: '2027-01-03T12:00:00Z', decidedVia: 'Telegram' },
				why: 'Too wide.'
			},
			'Priya declined it through Telegram on 3 January: “Too wide.”'
		],
		[
			{ state: 'declined', decidedBy: 'usr_gone', decidedAt: '2027-01-03T12:00:00Z' },
			'someone who left declined it on 3 January.'
		],
		[{ ...approved, ruleNow: 'changed' }, 'Priya approved it on 3 January. The rule was changed since.'],
		[{ ...approved, ruleNow: 'off' }, 'Priya approved it on 3 January. The rule is switched off now.'],
		[{ ...approved, ruleNow: 'gone' }, 'Priya approved it on 3 January. The rule was removed since.']
	])('%j', (it, said) => expect(whatCameOf(suggestion(it), name)).toBe(said));

	it('is kept for a month, the latest first', () => {
		const list = [
			suggestion({ id: 'open', state: 'open' }),
			suggestion({ id: 'old', state: 'declined', decidedAt: '2026-11-01T00:00:00Z' }),
			suggestion({ id: 'first', state: 'approved', decidedAt: '2027-01-02T00:00:00Z' }),
			suggestion({ id: 'last', state: 'expired' })
		];
		expect(answeredLately(list, Date.parse('2027-01-12T00:00:00Z')).map((it) => it.id)).toEqual(['last', 'first']);
	});
});
