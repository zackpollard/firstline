import type { PolicyRule, RuleBody, ToolSpec } from '#lib/api/index.ts';
import { glob } from '../glob.ts';

export type Effect = PolicyRule['effect'];
export type ToolClass = ToolSpec['class'];
export type Mode = 'observe' | 'assist' | 'autonomous';

/** A rule as the editor holds it: the same as a stored one, without what the server fills in. */
export type RuleDraft = Omit<PolicyRule, 'id' | 'position' | 'managed' | 'createdAt' | 'updatedAt'> & { id?: string };

export const blankRule: RuleDraft = {
	...{ name: '', tools: [], classes: [], runners: [], components: [], args: {} },
	...{ effect: 'ask', autonomousEffect: null, maxPerIncident: null, reason: '', enabled: true }
};

/** A piece of a sentence. Patterns and names are set apart, because every character in them counts. */
export interface Part {
	text: string;
	code?: boolean;
}

const say = (text: string): Part => ({ text });
const code = (text: string): Part => ({ text, code: true });

/** The kinds of tool as things to do. `ing` follows "before". */
const doing: Record<ToolClass, { to: string; ing: string }> = {
	platform: { to: "update the incident's records", ing: "updating the incident's records" },
	read: { to: 'look at things', ing: 'looking at things' },
	operate: { to: 'restart or nudge things', ing: 'restarting or nudging things' },
	write: { to: 'change data or configuration', ing: 'changing data or configuration' },
	dangerous: { to: 'run arbitrary commands', ing: 'running arbitrary commands' }
};

const narrowed: Record<ToolClass, string> = {
	platform: 'keep records',
	read: 'only look',
	operate: 'restart or nudge',
	write: 'change data or configuration',
	dangerous: 'can run anything'
};

function join(items: Part[][], word: 'and' | 'or'): Part[] {
	return items.flatMap((item, i) => {
		if (i === 0) return item;
		return [say(i === items.length - 1 ? ` ${word} ` : ', '), ...item];
	});
}

const isGlob = (text: string) => /[*?[]/.test(text);

/** Merges neighbouring plain text, so the result reads the same and renders as few pieces as possible. */
function tidy(parts: Part[]): Part[] {
	const found: Part[] = [];
	for (const part of parts) {
		const last = found.at(-1);
		if (last && !last.code && !part.code) last.text += part.text;
		else found.push({ ...part });
	}
	return found;
}

function what(rule: RuleDraft, form: 'to' | 'ing'): Part[] {
	const use = form === 'to' ? 'use ' : 'using ';
	if (!rule.tools.length) {
		if (!rule.classes.length) return [say(form === 'to' ? 'do anything' : 'doing anything')];
		return [
			...join(
				rule.classes.map((c) => [say(doing[c][form])]),
				rule.effect === 'allow' ? 'and' : 'or'
			)
		];
	}
	const tools = join(
		rule.tools.map((t) => (isGlob(t) ? [say('any tool named like '), code(t)] : [code(t)])),
		rule.effect === 'allow' ? 'and' : 'or'
	);
	if (!rule.classes.length) return [say(use), ...tools];
	return [
		say(use),
		...tools,
		say(', if they '),
		...join(
			rule.classes.map((c) => [say(narrowed[c])]),
			'or'
		)
	];
}

function where(rule: RuleDraft): Part[] {
	if (!rule.runners.length) return [];
	return [
		say(' on '),
		...join(
			rule.runners.map((r) => (isGlob(r) ? [say('hosts named like '), code(r)] : [code(r)])),
			'or'
		)
	];
}

function when(rule: RuleDraft, componentName: (slug: string) => string): Part[] {
	const conditions: Part[][] = Object.entries(rule.args).map(([name, pattern]) => [
		say('its '),
		code(name),
		say(' matches '),
		code(pattern)
	]);
	const found: Part[] = [];
	if (conditions.length) found.push(say(' when '), ...join(conditions, 'and'));
	if (rule.components.length) {
		const names = rule.components.map((slug) =>
			isGlob(slug) ? [say('something named like '), code(slug)] : [say(componentName(slug))]
		);
		found.push(say(' while '), ...join(names, 'or'), say(' is affected'));
	}
	return found;
}

const howOften = (limit: number) =>
	`${limit === 1 ? 'once' : limit === 2 ? 'up to twice' : `up to ${limit} times`} on the same target in one incident`;

/** Whether a rule lets something run unasked in any mode, which is when its limit counts. */
export const mayAllow = (rule: Pick<RuleDraft, 'effect' | 'autonomousEffect'>) =>
	rule.effect === 'allow' || rule.autonomousEffect === 'allow';

/**
 * A rule in plain words: "It may restart or nudge things without asking, up to 3 times on the same
 * target in one incident. After that it asks."
 */
export function ruleSentence(rule: RuleDraft, componentName: (slug: string) => string = (slug) => slug): Part[] {
	const scope = [...where(rule), ...when(rule, componentName)];
	const parts: Part[] = [];
	if (rule.effect === 'allow') {
		parts.push(say('It may '), ...what(rule, 'to'), ...scope, say(' without asking'));
		parts.push(say(rule.maxPerIncident ? `, ${howOften(rule.maxPerIncident)}. After that it asks.` : '.'));
	} else if (rule.effect === 'ask') parts.push(say('It has to ask before '), ...what(rule, 'ing'), ...scope, say('.'));
	else parts.push(say('It may never '), ...what(rule, 'to'), ...scope, say('.'));

	if (rule.autonomousEffect && rule.autonomousEffect !== rule.effect) {
		const limit = rule.autonomousEffect === 'allow' && rule.maxPerIncident ? `, ${howOften(rule.maxPerIncident)}` : '';
		const then = { allow: "it doesn't ask", ask: 'it asks', deny: "it isn't allowed" }[rule.autonomousEffect];
		parts.push(say(` In autonomous mode ${then}${limit}.`));
	}
	return tidy(parts);
}

export const plain = (parts: readonly Part[]) => parts.map((part) => part.text).join('');

/** Whether a rule is about a tool, leaving aside hosts, components and arguments. */
export function aboutTool(rule: Pick<RuleDraft, 'tools' | 'classes'>, tool: Pick<ToolSpec, 'name' | 'class'>): boolean {
	return (
		(!rule.tools.length || rule.tools.some((pattern) => glob(pattern, tool.name))) &&
		(!rule.classes.length || rule.classes.includes(tool.class))
	);
}

const conditional = (rule: RuleDraft) =>
	rule.runners.length > 0 || rule.components.length > 0 || Object.keys(rule.args).length > 0;

/** True when rules above decide first about every tool this one is for, so it never has a say. */
export function neverReached(rules: readonly RuleDraft[], index: number, tools: readonly ToolSpec[]): boolean {
	const rule = rules[index]!;
	const its = tools.filter((tool) => aboutTool(rule, tool));
	const above = rules.slice(0, index).filter((other) => other.enabled && !conditional(other));
	return rule.enabled && its.length > 0 && its.every((tool) => above.some((other) => aboutTool(other, tool)));
}

export const acts = (c: ToolClass) => c === 'operate' || c === 'write' || c === 'dangerous';

export interface ClassAnswer {
	effect: Effect;
	/** After how many runs on one target it asks, when there's a limit. */
	limit: number | null;
	/** Rules above that answer differently, or have another limit, for some tools, hosts or components. */
	exceptions: RuleDraft[];
}

/** What generally happens to a kind of action in a mode, from the rules, with the narrower ones kept apart. */
export function classAnswer(rules: readonly RuleDraft[], kind: ToolClass, mode: Mode): ClassAnswer {
	const inMode = (rule: RuleDraft): Effect => {
		const effect = mode === 'autonomous' ? (rule.autonomousEffect ?? rule.effect) : rule.effect;
		return mode === 'observe' && acts(kind) && effect === 'allow' ? 'ask' : effect;
	};
	const about = rules.filter((rule) => rule.enabled && (!rule.classes.length || rule.classes.includes(kind)));
	const general = about.find((rule) => !rule.tools.length && !conditional(rule));
	const effect = general ? inMode(general) : acts(kind) ? 'ask' : 'allow';
	const before = general ? about.slice(0, about.indexOf(general)) : about;
	const limitOf = (rule: RuleDraft | undefined) => (rule && inMode(rule) === 'allow' ? rule.maxPerIncident : null);
	const limit = limitOf(general);
	return { effect, limit, exceptions: before.filter((rule) => inMode(rule) !== effect || limitOf(rule) !== limit) };
}

/** The body for a rule, leaving out what's empty. */
export function ruleBody(rule: RuleDraft): RuleBody {
	return {
		...(rule.id && { id: rule.id }),
		...{ name: rule.name, effect: rule.effect, enabled: rule.enabled, reason: rule.reason },
		...{ tools: rule.tools, classes: rule.classes, runners: rule.runners, components: rule.components, args: rule.args },
		...(rule.autonomousEffect && { autonomousEffect: rule.autonomousEffect }),
		...(rule.maxPerIncident !== null && { maxPerIncident: rule.maxPerIncident })
	};
}

/** The list with one rule moved by a number of places. */
export function moved<T>(list: readonly T[], from: number, by: number): T[] {
	const next = [...list];
	const [item] = next.splice(from, 1);
	next.splice(Math.max(0, Math.min(list.length - 1, from + by)), 0, item!);
	return next;
}

/** The editable part of a rule, as a copy to work on. */
export function toDraft(rule: RuleDraft): RuleDraft {
	const { id, name, tools, classes, runners, components, args, effect, autonomousEffect, maxPerIncident, reason, enabled } = rule;
	const lists = {
		tools: [...tools],
		classes: [...classes],
		runners: [...runners],
		components: [...components],
		args: { ...args }
	};
	return { ...(id && { id }), name, ...lists, effect, autonomousEffect, maxPerIncident, reason, enabled };
}
