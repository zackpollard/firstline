import { templates } from '../lib/people/blanks.ts';
import { standsIn, toDraft } from '../lib/people/rules.ts';
import { glob } from '../lib/glob.ts';
import { toolActions } from '../lib/words.ts';
import type { Db, PolicyRule, RuleBody, SuggestedRule } from './db.ts';
import { refuse } from './helpers.ts';
import type { Handlers } from './operations.ts';
import { platformTools, proposalTool, runbackup, runnerTools, storageTools } from './tools.ts';
import { Refusal, type World } from './world.ts';

/** What's kept of a suggestion. Everything that depends on the rules is worked out when somebody looks. */
export interface Suggestion extends Pick<
	SuggestedRule,
	'id' | 'incidentId' | 'client' | 'claims' | 'asked' | 'suggestedAt' | 'until'
> {
	rule: PolicyRule;
	answer?: Pick<SuggestedRule, 'ruleId' | 'edited' | 'why' | 'decidedVia'> & {
		state: 'approved' | 'declined';
		decidedBy: string;
		decidedAt: string;
		/** The rule as it was approved. */
		as?: PolicyRule;
	};
}

const DAY = 86_400_000;

const blankWords = {
	'{name}': 'one name: letters, digits and _ . : @ + -, never an option',
	'{number}': 'a whole number',
	'{path}': 'an absolute path, without .. and without hidden files'
};

const either = (list: readonly string[]) =>
	list.length < 2 ? list.join('') : `${list.slice(0, -1).join(', ')} or ${list.at(-1)}`;

function patternWords(pattern = '.*'): string {
	const values = templates(pattern);
	if (!values) return pattern === '.*' ? 'anything' : `anything that fits “${pattern}”`;
	return either(
		values.map((value) => {
			const text = value.replace(/\{(?:name|number|path)\}/g, '…');
			return /[ /…,]/.test(text) ? `“${text}”` : text;
		})
	);
}

/** What the server's words package makes of a rule, near enough for the tools in the demo. */
export function ruleWords(rule: PolicyRule): string {
	const does = rule.tools.map((tool) => {
		const { args } = rule;
		if (tool === 'run_command')
			return `Run ${patternWords(args['command'])}${args['container'] ? ` inside ${patternWords(args['container'])}` : ''}`;
		if (tool === 'propose_change')
			return `Change ${patternWords(args['files'])} in ${patternWords(args['repository'])} and merge that`;
		const target = specOf(tool)?.targetArg ?? 'container';
		return (toolActions[tool]?.[0] ?? `Use ${tool} on {}`)
			.replace('{}', patternWords(args[target]))
			.replace('{network}', patternWords(args['network']));
	});
	const host = onHost(rule) ? ` on ${rule.runners.includes('*') ? 'any host' : either(rule.runners)}` : '';
	const limit = rule.maxPerIncident;
	const often = !limit ? '' : limit === 1 ? ', once per incident' : `, up to ${limit} times per incident`;
	return `${does.map((it, i) => (i ? it.charAt(0).toLowerCase() + it.slice(1) : it)).join(', or ')}${host}${often}, without asking`;
}

const specOf = (name: string) =>
	name === proposalTool.name
		? proposalTool
		: [...platformTools, ...runnerTools, runbackup, ...storageTools].find((tool) => tool.name === name);
const onHost = (rule: PolicyRule) => rule.tools.some((name) => [...runnerTools, runbackup].some((tool) => tool.name === name));

type Overlap = 'none' | 'some' | 'all';

/** How many of the calls that a suggested rule means another one means too, as far as the demo's rules need it. */
function overlap(other: PolicyRule, rule: PolicyRule, name: string): Overlap {
	const spec = specOf(name);
	if (!spec || (other.tools.length && !other.tools.some((pattern) => glob(pattern, name)))) return 'none';
	if (other.classes.length && !other.classes.includes(spec.class)) return 'none';
	let found: Overlap = 'all';
	if (other.runners.length && !other.runners.includes('*')) {
		if (!onHost(rule)) return 'none';
		const fits = rule.runners.filter((host) => other.runners.some((pattern) => glob(pattern, host)));
		if (!rule.runners.includes('*') && !fits.length) return 'none';
		if (rule.runners.includes('*') || fits.length < rule.runners.length) found = 'some';
	}
	if (other.components.length) found = 'some';
	for (const [arg, pattern] of Object.entries(other.args)) if (rule.args[arg] !== pattern) found = 'some';
	return found;
}

type Place = NonNullable<SuggestedRule['place']>;

/** Directly above the first rule that asks for all of it, and below those that are about a part. */
function placeOf(rule: PolicyRule, rules: readonly PolicyRule[]): Place {
	const ref = (it: PolicyRule) => ({ id: it.id, name: it.name, position: rules.indexOf(it) });
	const above = new Set<PolicyRule>();
	const stays = new Set<PolicyRule>();
	for (const name of rule.tools) {
		for (const other of rules.filter((it) => it.enabled)) {
			const shared = overlap(other, rule, name);
			if (shared === 'none') continue;
			if (shared === 'some') {
				stays.add(other);
				continue;
			}
			const no = (problem: string) => ({ position: rules.indexOf(other), above: [], staysAbove: [], problem });
			if (other.effect === 'deny') return no(`The rule “${other.name}” denies this, and no suggestion changes that.`);
			if (other.effect === 'allow' && !other.maxPerIncident && standsIn(other, name))
				return no(`The rule “${other.name}” allows this already.`);
			above.add(other);
			break;
		}
	}
	const inOrder = (set: Set<PolicyRule>) => rules.filter((it) => set.has(it)).map(ref);
	const changes = inOrder(above);
	return { position: changes[0]?.position ?? rules.length, above: changes, staysAbove: inOrder(stays) };
}

function stateOf(it: Suggestion): SuggestedRule['state'] {
	return it.answer?.state ?? (it.until > new Date().toISOString() ? 'open' : 'expired');
}

/** Short, and another one as soon as anything in the list of rules is. */
function versionOf(it: Suggestion, { policyRules, settings }: Db): string {
	let hash = 0;
	for (const char of JSON.stringify([it.rule, policyRules, settings.responder.mode]))
		hash = (hash * 31 + char.codePointAt(0)!) >>> 0;
	return `${it.id}-${hash.toString(16)}`;
}

/** What became of an approved rule. Where it stands and when it was saved make no difference. */
function ruleNow(was: PolicyRule, rules: readonly PolicyRule[]): SuggestedRule['ruleNow'] {
	const now = rules.find((rule) => rule.id === was.id);
	if (!now) return 'gone';
	if (!now.enabled) return 'off';
	return changed(now, was) ? 'changed' : undefined;
}

const changed = (a: PolicyRule, b: PolicyRule) => JSON.stringify(toDraft(a)) !== JSON.stringify(toDraft(b));

function see(db: Db, it: Suggestion): SuggestedRule {
	const state = stateOf(it);
	const { answer: { as, ...answer } = {}, ...kept } = it;
	const rule = as ?? it.rule;
	const since = as && ruleNow(as, db.policyRules);
	const place = placeOf(it.rule, db.policyRules);
	const used = Object.values(rule.args).flatMap((pattern) => templates(pattern) ?? []);
	return {
		...kept,
		...answer,
		...{ state, rule, words: ruleWords(rule) },
		...(since && { ruleNow: since }),
		incidentNumber: db.incidents.find((i) => i.id === it.incidentId)!.number,
		blanks: Object.entries(blankWords).flatMap(([name, words]) =>
			used.some((value) => value.includes(name)) ? [{ name, words }] : []
		),
		managed: db.policyRules.some((r) => r.managed),
		warnings:
			state !== 'open'
				? []
				: [
						...(rule.tools.includes('propose_change')
							? ['It would merge its own edits to these files without anybody reading them.']
							: []),
						...(rule.runners.includes('*') ? ['It also counts for hosts that are connected later.'] : []),
						...(db.settings.responder.mode === 'observe'
							? ['The responder is in observe mode, so it still asks before every action.']
							: [])
					],
		// The server leaves it out for one that's over. Nothing reads it then.
		place: state === 'open' ? place : { position: 0, above: [], staysAbove: [] },
		...(state === 'open' && { version: versionOf(it, db) })
	};
}

const latestFirst = (list: readonly SuggestedRule[]) => list.toSorted((a, b) => b.suggestedAt.localeCompare(a.suggestedAt));

/** What `/waiting` has. */
export const openSuggestions = (db: Db) =>
	latestFirst(db.suggestions.map((it) => see(db, it)).filter((it) => it.state === 'open'));

/** What the room has: all of an incident's, whatever came of them. */
export const suggestionsOf = (db: Db, incidentId: string) =>
	latestFirst(db.suggestions.filter((it) => it.incidentId === incidentId).map((it) => see(db, it)));

type Operations = 'listSuggestedRules' | 'previewSuggestedRule' | 'approveSuggestedRule' | 'declineSuggestedRule';

export function suggestions(world: World): Pick<Handlers, Operations> {
	const { note, publish } = { note: world.note.bind(world), publish: world.publish.bind(world) };

	function stillOpen(id: string): Suggestion {
		const it = world.find(world.db.suggestions, id);
		if (stateOf(it) === 'open') return it;
		if (!it.answer) throw new Refusal(409, 'This suggestion ended, because nobody answered it.');
		const by = world.db.users.find((u) => u.id === it.answer!.decidedBy)?.name ?? it.answer.decidedBy;
		throw new Refusal(409, `${by} already ${it.answer.state} this rule.`);
	}
	function answered(it: Suggestion, answer: NonNullable<Suggestion['answer']>, title: string, body: string): SuggestedRule {
		const next = world.patch(world.db.suggestions, it.id, { answer });
		const by = { kind: 'user' as const, id: answer.decidedBy };
		note(it.incidentId, 'approval', by, title, body, { toolCallId: it.id });
		world.audit(by, `rule.${answer.state === 'approved' ? 'approve' : 'decline'}`, 'policy', answer.ruleId ?? '');
		world.db.audit[0] = { ...world.db.audit[0]!, objectName: next.rule.name };
		publish('toolcall.changed', it.incidentId, it.id);
		return see(world.db, next);
	}

	return {
		listSuggestedRules: () => {
			const { db } = world;
			const lately = new Date(Date.now() - 90 * DAY).toISOString();
			return latestFirst(
				db.suggestions
					.map((it) => see(db, it))
					.filter(
						(it) => it.state === 'open' || (it.decidedAt ?? '') > lately || db.policyRules.some((rule) => rule.id === it.ruleId)
					)
			);
		},
		previewSuggestedRule: ({ path, body }) => {
			const it = stillOpen(path.id);
			const rule = edited(body, it.rule);
			return { ...see(world.db, { ...it, rule }), version: versionOf(it, world.db), edited: changed(rule, it.rule) };
		},
		approveSuggestedRule: ({ path, body, user }) => {
			const it = stillOpen(path.id);
			const { db } = world;
			if (db.policyRules.some((rule) => rule.managed))
				throw new Refusal(409, 'this comes from your config files, so change it there');
			if (body.version !== see(db, it).version)
				throw new Refusal(409, 'The rules changed since this was shown. Look at it again before you approve it.');
			const rule = body.rule ? edited(body.rule, it.rule) : it.rule;
			const place = placeOf(rule, db.policyRules);
			if (place.problem) throw new Refusal(409, place.problem);
			const made = { ...rule, id: world.id('pol'), position: place.position, createdAt: world.now(), updatedAt: world.now() };
			db.policyRules = db.policyRules.toSpliced(place.position, 0, made).map((r, position) => ({ ...r, position }));
			const seen = answered(
				it,
				{
					...{ state: 'approved', ruleId: made.id, as: made, decidedBy: user.id, decidedAt: world.now() },
					...(changed(rule, it.rule) && { edited: true })
				},
				`Approved the rule “${rule.name}”`,
				`${ruleWords(rule)}.`
			);
			publish('settings.changed', null, made.id, { kind: 'policy' });
			return seen;
		},
		declineSuggestedRule: ({ path, body, user }) => {
			const it = stillOpen(path.id);
			const why = body.reason?.trim().replace(/\s+/g, ' ') ?? '';
			return answered(
				it,
				{ state: 'declined', decidedBy: user.id, decidedAt: world.now(), ...(why && { why }) },
				`Declined the rule “${it.rule.name}”`,
				why
			);
		}
	};
}

/** The admin's own form of it. It has to allow, and to name its tools, or there'd be no right place for it. */
function edited(body: RuleBody, was: PolicyRule): PolicyRule {
	if (body.effect !== 'allow')
		throw refuse('effect', 'approving a suggestion adds a rule that allows. For any other, use the list of rules');
	const { tools = [], runners = [], components = [], args = {}, reason = '', enabled = true } = body;
	if (!body.name.trim()) throw refuse('name', 'is required');
	if (!tools.length) throw refuse('tools', 'name at least one tool');
	if (tools.some((name) => /[*?[]/.test(name)))
		throw refuse(
			'tools',
			'name each tool, so that the right place can be found. For a rule with a wildcard, use the list of rules'
		);
	const unknown = tools.find((name) => !specOf(name));
	if (unknown) throw refuse('tools', `"${unknown}" doesn't exist, or nothing that offers it is connected now`);
	return {
		...was,
		...{ name: body.name, tools, runners, components, args, reason, enabled, effect: 'allow' },
		classes: (body.classes ?? []) as PolicyRule['classes'],
		autonomousEffect: body.autonomousEffect ?? null,
		maxPerIncident: body.maxPerIncident ?? null
	};
}
