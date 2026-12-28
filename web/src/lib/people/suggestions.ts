import type { AskedBefore, AskedCall, PolicyRule, RulePlace, SuggestedRule, ToolCall } from '#lib/api/index.ts';
import { listed, plural } from '#lib/format.ts';

/** The ones that an admin can still answer. */
export const open = (list: readonly SuggestedRule[]) => list.filter((it) => it.state === 'open');

/** Who suggested it, to start a sentence with. Another agent goes by the name of its API client. */
export const suggester = ({ client }: Pick<SuggestedRule, 'client'>) => (client ? `“${client}”` : 'The responder');

/** One line about all that are open: "The responder suggests 2 rules." */
export function whatIsSuggested(list: readonly SuggestedRule[]): string {
	const [first] = list;
	if (!first) return '';
	if (list.length === 1) return `${suggester(first)} suggests a rule: “${first.rule.name}”.`;
	if (list.some((it) => it.client !== first.client)) return `There are ${plural(list.length, 'suggested rule')}.`;
	return `${suggester(first)} suggests ${plural(list.length, 'rule')}.`;
}

const LATELY_MS = 30 * 86_400_000;

/** What came of the others, the latest first. An approved rule says where it's from for as long as it's there. */
export const answeredLately = (list: readonly SuggestedRule[], now: number) =>
	list.filter((it) => it.state !== 'open' && now - endedAt(it) < LATELY_MS).toSorted((a, b) => endedAt(b) - endedAt(a));
const endedAt = (it: SuggestedRule) => Date.parse(it.decidedAt ?? it.until);

/** "11 January". The year only matters around the new one, and then the month tells. */
export const day = (at: string) => new Date(at).toLocaleDateString(undefined, { day: 'numeric', month: 'long' });

/** "It had to ask for this 7 times: 6 approved, 1 declined." The server counted it when the rule was suggested. */
export function howOftenAsked({ times, approved, declined, unanswered }: AskedBefore): string {
	if (!times) return "It didn't have to ask for this.";
	const all = [
		{ n: approved, one: 'it was approved', every: 'were approved', part: 'approved' },
		{ n: declined, one: 'it was declined', every: 'were declined', part: 'declined' },
		{ n: unanswered, one: 'nobody answered', every: 'went without an answer', part: 'never answered' },
		{ n: times - approved - declined - unanswered, one: 'it still waits', every: 'still wait', part: 'still waiting' }
	].filter(({ n }) => n > 0);
	const often = times === 1 ? 'once' : times === 2 ? 'twice' : `${times} times`;
	const [only, more] = all;
	if (only && !more) {
		const came = times === 1 ? only.one : `${times === 2 ? 'both' : 'all'} ${only.every}`;
		return `It had to ask for this ${often}, and ${came}.`;
	}
	return `It had to ask for this ${often}: ${all.map(({ n, part }) => `${n} ${part}`).join(', ')}.`;
}

/** What came of one of them: "Priya approved it." */
export function answerTo({ answer, by }: Pick<AskedCall, 'answer' | 'by'>, name: (id: string) => string): string {
	if (answer === 'waiting') return 'It still waits for an answer.';
	if (answer === 'unanswered') return 'Nobody answered.';
	return `${by ? name(by) : 'Somebody'} ${answer} it.`;
}

/** What became of the rule after it was approved, which whoever approved it didn't see. */
const sinceThen = {
	changed: ' The rule was changed since.',
	off: ' The rule is switched off now.',
	gone: ' The rule was removed since.'
} as const satisfies Record<NonNullable<SuggestedRule['ruleNow']>, string>;

/** What became of a suggestion: "Priya declined it through Telegram on 3 January: “Too wide.”" */
export function whatCameOf(it: SuggestedRule, name: (id: string) => string): string {
	if (it.state === 'expired') return `Nobody answered by ${day(it.until)}.`;
	const who = it.decidedBy ? name(it.decidedBy) : 'Somebody';
	const said =
		`${who} ${it.edited ? 'changed and ' : ''}${it.state} it` +
		(it.decidedVia ? ` through ${it.decidedVia}` : '') +
		(it.decidedAt ? ` on ${day(it.decidedAt)}` : '');
	return it.why ? `${said}: “${it.why}”` : `${said}.${it.ruleNow ? sinceThen[it.ruleNow] : ''}`;
}

/**
 * Exactly what a call would have done, for those whose plain words leave it out: "Run a script on nas" doesn't say
 * which. Undefined for the others.
 */
export function exactly({ tool, args }: Pick<ToolCall, 'tool' | 'args'>): string | undefined {
	const { command, files } = (typeof args === 'object' && args !== null ? args : {}) as Record<string, unknown>;
	if (tool === 'run_command' && typeof command === 'string') return command;
	if (tool === 'propose_change' && Array.isArray(files) && files.length) return files.join('\n');
}
export const needsMore = (rule: Pick<PolicyRule, 'tools'>) =>
	rule.tools.some((tool) => tool === 'run_command' || tool === 'propose_change');

const quoted = (rules: readonly { name: string }[]) =>
	listed(
		rules.map((rule) => `“${rule.name}”`),
		Infinity
	);

/** Where an approved rule goes, in sentences. Every rule that keeps a say about it, or loses one, is named. */
export function whereItGoes({ position, above, staysAbove }: RulePlace): string {
	const [next, ...others] = above;
	return [
		next
			? `It becomes rule ${position + 1}, directly above ${quoted([next])}.`
			: `It becomes rule ${position + 1}, the last one. No rule is about this now, and it asks for whatever no rule allows.`,
		others.length > 0 && `For what it allows, it also comes before ${quoted(others)}.`,
		staysAbove.length > 0 &&
			`${quoted(staysAbove)} ${staysAbove.length === 1 ? 'stays above it and still decides' : 'stay above it and still decide'} first.`
	]
		.filter(Boolean)
		.join(' ');
}

/** The same for somebody who has to put it in a file. */
export function whereInFile({ above, staysAbove }: RulePlace): string {
	const [next] = above;
	const below = staysAbove.length ? `below ${quoted(staysAbove)}` : '';
	if (next) return `directly above ${quoted([next])}${below && ` and ${below}`}`;
	return below || 'at the end';
}

/** What can't be seen, or what YAML could take for a line break. */
const unseen = /[\p{Cc}\p{Cf}\u2028\u2029]/gu;
const escaped = (char: string) => `\\U${char.codePointAt(0)!.toString(16).padStart(8, '0')}`;

/** Text that YAML reads as this text and nothing else. In quotes it's JSON, which YAML takes. */
function scalar(text: string): string {
	const plain = /^[A-Za-z][A-Za-z0-9_ ./-]*$/.test(text) && !text.endsWith(' ');
	return plain && !/^(?:true|false|null|yes|no|on|off|y|n)$/i.test(text) ? text : JSON.stringify(text).replace(unseen, escaped);
}

/** One rule the way a config file has it under `policyRules`, ready to paste. What's empty is left out. */
export function asConfig(rule: PolicyRule): string {
	const list = (items: readonly string[]) => (items.length ? `[${items.map(scalar).join(', ')}]` : undefined);
	const args = Object.entries(rule.args).map(([name, pattern]) => `      ${scalar(name)}: ${scalar(pattern)}`);
	const fields: [string, string | number | null | undefined][] = [
		['tools', list(rule.tools)],
		['classes', list(rule.classes)],
		['runners', list(rule.runners)],
		['components', list(rule.components)],
		['args', args.length ? `\n${args.join('\n')}` : undefined],
		['effect', rule.effect],
		['autonomousEffect', rule.autonomousEffect],
		['maxPerIncident', rule.maxPerIncident],
		['reason', rule.reason && scalar(rule.reason)]
	];
	return [
		`  - name: ${scalar(rule.name)}`,
		...fields.flatMap(([name, value]) => (value ? [`    ${name}:${String(value).startsWith('\n') ? '' : ' '}${value}`] : []))
	].join('\n');
}

/** The rule's name in Firstline's own record of a call that it let run instead of a person. */
export function ruleThatAllowed({ decision, decisionWhy }: Pick<ToolCall, 'decision' | 'decisionWhy'>): string | undefined {
	if (decision !== 'allow') return undefined;
	return /^The rule “(.+)” allows .+ without asking\./s.exec(decisionWhy)?.[1];
}
