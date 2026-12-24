import type { Check, CheckRule, CheckRuleBody } from '../api/schema.d.ts';
import { spokenDuration } from '../format.ts';
import { glob, isGlob } from '../glob.ts';

/** What a rule says, saved or not. */
export type RuleValues = Pick<
	CheckRule,
	'sourceId' | 'matchName' | 'matchLabels' | 'componentId' | 'impact' | 'graceSeconds' | 'muted' | 'paused'
>;

export const emptyRule: RuleValues = {
	sourceId: null,
	matchName: '',
	matchLabels: {},
	componentId: null,
	impact: null,
	graceSeconds: null,
	muted: false
};

/** A rule made in the console. It has an ID once it's saved, and keeps it when it's changed or moved. */
export type Draft = RuleValues & { key: string; id?: string };

export const ruleValues = ({
	sourceId,
	matchName,
	matchLabels,
	componentId,
	impact,
	graceSeconds,
	muted,
	paused
}: RuleValues): RuleValues => ({
	...{ sourceId, matchName, matchLabels, componentId, impact, graceSeconds, muted },
	...(paused && { paused })
});

/**
 * The list on the page once the server has saved what was sent. A rule that nobody touched since is as the
 * server has it. One that was changed meanwhile stays changed, and gets the ID of the rule it was sent as.
 */
export function afterSaving(now: readonly Draft[], sent: readonly Draft[], saved: readonly CheckRule[]): Draft[] {
	return now.map((rule) => {
		const at = sent.findIndex((before) => before.key === rule.key);
		const made = saved[at];
		if (!made) return rule;
		const touched = JSON.stringify(ruleValues(rule)) !== JSON.stringify(ruleValues(sent[at]!));
		return { key: rule.key, id: made.id, ...ruleValues(touched ? rule : made) };
	});
}

/** What a rule decides about a check. */
export type Outcome = Pick<Check, 'componentId' | 'impact' | 'graceSeconds' | 'muted'>;

export function ruleMatches(rule: RuleValues, check: Pick<Check, 'sourceId' | 'name' | 'labels'>): boolean {
	if (rule.paused) return false; // the plugin it came from is off
	if (rule.sourceId && rule.sourceId !== check.sourceId) return false;
	if (rule.matchName && !glob(rule.matchName, check.name)) return false;
	return Object.entries(rule.matchLabels).every(([name, pattern]) => {
		return Object.hasOwn(check.labels, name) && glob(pattern, check.labels[name]!);
	});
}

/** What the rules decide about a check: the first that matches wins, and without one it starts bare. */
export function outcomeOf(rules: readonly RuleValues[], check: Check): Outcome {
	const { componentId, impact, graceSeconds, muted } = rules.find((rule) => ruleMatches(rule, check)) ?? emptyRule;
	return { componentId, impact, graceSeconds, muted };
}

/** Checks that someone edited, or that come from config files, keep their settings whatever the rules say. */
export const followsRules = (check: Pick<Check, 'configured' | 'managed'>) => !check.configured && !check.managed;

export interface RulePreview {
	/** The checks this rule decides about. */
	takes: Check[];
	/** It matches these too, but a rule further up gets them first. */
	beaten: { check: Check; by: number }[];
	/** It matches these too, but they were edited by hand or come from config files. */
	fixed: Check[];
}

export interface CheckChange {
	check: Check;
	before: Outcome;
	after: Outcome;
}

export interface Preview {
	rules: RulePreview[];
	/** Checks that no rule matches and nobody edited. */
	left: Check[];
	/** What saving would change. */
	changes: CheckChange[];
}

/** What the rules would do to the checks there are now, the way the server applies them. */
export function previewRules(rules: readonly RuleValues[], checks: readonly Check[]): Preview {
	const preview: Preview = { rules: rules.map(() => ({ takes: [], beaten: [], fixed: [] })), left: [], changes: [] };
	for (const check of checks) {
		const matching = rules.flatMap((rule, i) => (ruleMatches(rule, check) ? [i] : []));
		if (!followsRules(check)) {
			for (const i of matching) preview.rules[i]!.fixed.push(check);
			continue;
		}
		const [first, ...rest] = matching;
		if (first === undefined) preview.left.push(check);
		else {
			preview.rules[first]!.takes.push(check);
			for (const i of rest) preview.rules[i]!.beaten.push({ check, by: first });
		}
		const { componentId, impact, graceSeconds, muted } = check;
		const before = { componentId, impact, graceSeconds, muted };
		const after = outcomeOf(rules, check);
		if (!sameOutcome(before, after)) preview.changes.push({ check, before, after });
	}
	return preview;
}

function sameOutcome(a: Outcome, b: Outcome) {
	return a.componentId === b.componentId && a.impact === b.impact && a.graceSeconds === b.graceSeconds && a.muted === b.muted;
}

/**
 * The request body for one rule. What's empty is left out, because the API has no nulls here. The ID of a
 * rule that was there already goes along, so it stays the same rule.
 */
export function ruleBody(rule: RuleValues & { id?: string }): CheckRuleBody {
	return {
		...(rule.id && { id: rule.id }),
		...(rule.sourceId && { sourceId: rule.sourceId }),
		...(rule.matchName && { matchName: rule.matchName }),
		...(Object.keys(rule.matchLabels).length && { matchLabels: rule.matchLabels }),
		...(rule.componentId && { componentId: rule.componentId }),
		...(rule.impact && { impact: rule.impact }),
		...(rule.graceSeconds !== null && { graceSeconds: rule.graceSeconds }),
		...(rule.muted && { muted: true })
	};
}

/** The pattern that can't be read, if there is one. */
export function badPattern(rule: RuleValues): { field: 'matchName' | 'matchLabels'; pattern: string } | undefined {
	if (!isGlob(rule.matchName)) return { field: 'matchName', pattern: rule.matchName };
	const label = Object.values(rule.matchLabels).find((pattern) => !isGlob(pattern));
	return label === undefined ? undefined : { field: 'matchLabels', pattern: label };
}

/** A starting pattern for a rule made from a check: "photos-db port" gives "photos-db*". */
export function patternFor(name: string): string {
	const first = name.trim().split(/\s+/)[0] ?? '';
	const exact = first.replaceAll(/[\\*?[]/g, (char) => `\\${char}`);
	return first.length >= 3 ? `${exact}*` : name.replaceAll(/[\\*?[]/g, (char) => `\\${char}`);
}

/** A piece of a sentence. Patterns are set apart, because every character in them counts. */
export interface Part {
	text: string;
	code?: boolean;
	/** The component, which is what people scan the list for. */
	strong?: boolean;
}

/** A rule in words: "Checks from Kuma named `Mail*` belong to Mail and always count as degraded." */
export function ruleSentence(
	rule: RuleValues,
	called: { source: (id: string) => string; component: (id: string) => string }
): Part[] {
	const parts: Part[] = [];
	const say = (text: string, look: Omit<Part, 'text'> = {}) => parts.push({ text, ...look });

	const labels = Object.entries(rule.matchLabels);
	const everything = !rule.sourceId && !rule.matchName && !labels.length;
	say(everything ? 'All checks' : 'Checks');
	if (rule.sourceId) say(` from ${called.source(rule.sourceId)}`);
	if (rule.matchName) {
		say(' named ');
		say(rule.matchName, { code: true });
	}
	labels.forEach(([name, pattern], i) => {
		say(i === 0 ? ' with ' : ' and ');
		say(`${name}=${pattern}`, { code: true });
	});

	if (rule.componentId) {
		say(' belong to ');
		say(called.component(rule.componentId), { strong: true });
	} else say(' have no component');

	// Nothing else matters for a check that never counts.
	const then = rule.muted
		? ['are muted']
		: [
				rule.impact === 'none' && 'never count',
				rule.impact === 'degraded' && 'always count as degraded',
				rule.impact === 'outage' && 'always count as an outage',
				rule.impact !== 'none' && rule.graceSeconds === 0 && "don't wait before they count",
				rule.impact !== 'none' && !!rule.graceSeconds && `wait ${spokenDuration(rule.graceSeconds)} before they count`
			].filter((text) => text !== false);
	then.forEach((text, i) => say(`${i === then.length - 1 ? ' and' : ','} ${text}`));
	say('.');
	return parts;
}
