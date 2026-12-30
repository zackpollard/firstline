import { resolve } from '$app/paths';
import {
	ApiError,
	type PluginChanged,
	type PluginField,
	type PluginItem,
	type PluginLook,
	type PluginOrder,
	type PluginUse
} from '#lib/api/index.ts';
import { listed, plural } from '#lib/format.ts';

export type ItemKind = PluginItem['kind'];
type PluginKey = Pick<PluginItem, 'kind' | 'name'>;

/** What came out of looking at a file, or the page of a plugin that's installed. */
export type Looked = Omit<PluginLook, 'file'>;

export const kinds: Record<ItemKind, { one: string; many: string; href: (item: { itemId: string }) => string }> = {
	request: {
		one: 'Named request',
		many: 'Named requests',
		href: ({ itemId }) => `${resolve('responder/tools')}#request-${itemId}`
	},
	runbook: { one: 'Runbook', many: 'Runbooks', href: ({ itemId }) => resolve(`runbooks/${itemId}`) },
	checkRule: { one: 'Check rule', many: 'Check rules', href: () => resolve('signals/rules') },
	monitor: { one: 'App report', many: 'App reports', href: ({ itemId }) => resolve(`signals/monitors/${itemId}`) },
	toolServer: { one: 'Tool server', many: 'Tool servers', href: () => resolve('responder/tools') }
};
export const order = Object.keys(kinds) as ItemKind[];

/** What a plugin's code can add, by the families that the file's format has. */
export const families: Record<string, { one: string; start: string; at: 'settings/secrets' }> = {
	secretStore: { one: 'Secret store', start: 'Connect a store of this kind', at: 'settings/secrets' }
};

/** What somebody set up with a plugin's kind, in a sentence. */
export const spokenUses = (uses: readonly PluginUse[]) =>
	uses.map((use) => `the ${families[use.family]?.one.toLowerCase() ?? use.family} ${use.name}`);

export const keyOf = (item: PluginKey) => `${item.kind}/${item.name}`;

type Named = PluginKey & { title: string; itemId?: string };

/**
 * How a row calls an item. A runbook has a title, while a request's name is what the responder uses. That's the
 * one it has here, because somebody may have renamed it.
 */
export const titleOf = (item: Named) => (item.kind === 'request' ? item.itemId || item.name : item.title);

/** An item in a sentence, where a title with a comma would fall apart. */
export const spoken = (item: Named) =>
	item.kind === 'request' ? titleOf(item) : `the ${kinds[item.kind].one.toLowerCase()} “${item.title}”`;

/** For one of those at the start of a sentence. */
export const capital = (text: string) => text.charAt(0).toUpperCase() + text.slice(1);

/** What a removal or going back left alone, and why. */
export const stayed = ({ kept }: PluginChanged) =>
	kept.length ? ` What stayed: ${listed(kept.map((k) => `${spoken({ ...k, itemId: k.title })} (${k.why})`))}.` : '';

/** Where to get the ones that come from Firstline itself. */
export const ownPlugins = 'https://github.com/zackpollard/firstline/tree/main/plugins';

/** Whether it's the file that's installed, which can't be used any more, so installing it once more helps. */
export const isAgain = (look: Looked) => look.sha256 === look.installedSha256 && look.installedProblem !== '';

/** What somebody is about to do: install a file, put it in the place of another one, or add more from the same one. */
export type Step = 'install' | 'update' | 'more';
export const stepOf = (look: Looked): Step =>
	!look.installed ? 'install' : look.sha256 === look.installedSha256 && !isAgain(look) ? 'more' : 'update';

export interface Choice {
	add: boolean;
	replace: boolean;
	componentId: string;
	suggested: boolean;
}
export interface Wanted {
	choices: Record<string, Choice>;
	values: Record<string, string>;
	secrets: Record<string, { use: string; value: string }>;
}

const here = (item: PluginItem) => item.itemId !== '';
export const canAdd = (item: PluginItem) => !here(item) && !item.problem;
export const canReplace = (item: PluginItem) => item.state === 'newer' && !item.problem;

/**
 * What's ticked at first: everything that does nothing by itself. A check rule counts at once, and a monitor
 * sends its request without asking, so those are left to the person, and so is what they left out the last time. What somebody changed here stays. When it
 * isn't clear that a file is the next version of what's here, or what they had wanted from it, they decide
 * about everything.
 */
export function startWith(look: Looked): Wanted {
	const step = stepOf(look);
	const sure = !look.doubts.length && !isAgain(look);
	const choices = look.items.map((item): [string, Choice] => [
		keyOf(item),
		{
			add:
				sure &&
				canAdd(item) &&
				item.kind !== 'checkRule' &&
				!item.monitors.length &&
				(step === 'install' || (step === 'update' && item.state === 'new')),
			replace:
				sure &&
				step === 'update' &&
				canReplace(item) &&
				!item.running &&
				!item.changed &&
				item.kind !== 'checkRule' &&
				!item.monitors.length,
			componentId: '',
			suggested: false
		}
	]);
	return {
		choices: Object.fromEntries(choices),
		values: Object.fromEntries(look.fields.filter((f) => f.type !== 'secret').map((f) => [f.name, f.value])),
		secrets: Object.fromEntries(
			look.fields.filter((f) => f.type === 'secret').map((f) => [f.name, { use: f.choose && sure ? f.value : '', value: '' }])
		)
	};
}

/** A report can only send the copy of its request from this plugin. */
export function needsRequest(look: Looked, wanted: Wanted, item: PluginItem) {
	if (!item.request) return false;
	const request = look.items.find((r) => r.kind === 'request' && r.name === item.request);
	return !request || (!here(request) && !(canAdd(request) && wanted.choices[keyOf(request)]?.add));
}

const taken = (look: Looked, wanted: Wanted) =>
	look.items.filter((item) => {
		const choice = wanted.choices[keyOf(item)];
		return !needsRequest(look, wanted, item) && ((canAdd(item) && choice?.add) || (canReplace(item) && choice?.replace));
	});

/** How many things are ticked. */
export const countOf = (look: Looked, wanted: Wanted) => taken(look, wanted).length;

/** The fields that what's ticked needs. The others aren't asked for. */
export function fieldsFor(look: Looked, wanted: Wanted): PluginField[] {
	const needed = new Set(taken(look, wanted).flatMap((item) => item.fields));
	return look.fields.filter((field) => needed.has(field.name));
}

const hostOf = (address: string) => {
	try {
		return new URL(address).host;
	} catch {
		return '';
	}
};

/**
 * What becomes of what somebody enters, in Firstline's words. The label and the help are the plugin's, and a
 * label can name one app while the value goes to another.
 */
export function usedFor(look: Looked, wanted: Wanted, { name, type }: Pick<PluginField, 'name' | 'type'>): string {
	const items = taken(look, wanted).filter((item) => item.fields.includes(name));
	const called = `“${name}” in the file.`;
	if (type === 'secret') {
		const places = items.map(({ goes }) => {
			const field = /^\$\{(\w+)\}$/.exec(goes)?.[1];
			return field === undefined ? goes : hostOf(wanted.values[field] ?? '') || `the address for “${field}”`;
		});
		return `${called} The requests send it to ${listed([...new Set(places)], Infinity)}, and nowhere else.`;
	}
	if (type === 'url' && items.some((item) => item.goes === `\${${name}}`)) return `${called} What you add connects there.`;
	return `${called} Everybody who can sign in can read it, so it's no place for a password or token.`;
}

/** What to send. The digests are the ones that were shown, so nothing else can be installed with it. */
export function orderFor(look: Looked, file: string, wanted: Wanted): PluginOrder {
	const fields = fieldsFor(look, wanted);
	const picks = look.items.flatMap((item): NonNullable<PluginOrder['picks']> => {
		const { kind, name } = item;
		const choice = needsRequest(look, wanted, item) ? undefined : wanted.choices[keyOf(item)];
		// The monitors that were shown, so that one that came since stops it.
		const monitors = item.monitors.length ? { monitors: item.monitors } : {};
		if (canReplace(item)) {
			if (!choice?.replace) return [{ kind, name, do: 'keep' }];
			return [
				{
					kind,
					name,
					do: 'replace',
					overwrite: item.changed,
					...(item.running && { running: true }),
					...(item.requestSum && { requestSum: item.requestSum }),
					...monitors,
					...(kind === 'toolServer' && { suggested: choice.suggested })
				}
			];
		}
		if (!canAdd(item) || !choice?.add) return [];
		return [
			{
				...{ kind, name, do: 'add' as const, ...monitors },
				...(kind === 'checkRule' && choice.componentId && { componentId: choice.componentId }),
				...(kind === 'toolServer' && { suggested: choice.suggested })
			}
		];
	});
	return {
		file,
		...{ sha256: look.sha256, agreement: look.agreement, origin: look.origin },
		picks,
		values: Object.fromEntries(fields.filter((f) => f.type !== 'secret').map((f) => [f.name, wanted.values[f.name] ?? ''])),
		secrets: Object.fromEntries(
			fields
				.filter((f) => f.type === 'secret')
				.map((f) => {
					const answer = wanted.secrets[f.name] ?? { use: '', value: '' };
					return [f.name, answer.use ? { use: answer.use } : { value: answer.value }];
				})
		)
	};
}

/** What becomes of what somebody had, when the plugin's newer one takes its place. */
export const replacing: Record<ItemKind, string> = {
	request: 'It asks for approval every time again.',
	runbook: "It's a draft again until somebody takes it over, and the responder can't see it until then.",
	checkRule: 'It counts at once. The source and the component that you gave it stay.',
	monitor: 'It stays on or off as it is. How many failures count and the settings on its checks stay too.',
	toolServer: "It's switched off again. If its address is another one, its login is gone."
};

/** The checks that a rule would be for. With several rules in a file, it's the most that this one could decide. */
export function fitsNow(item: PluginItem, several = false): string {
	const others = item.others
		? `${plural(item.others, item.checks.length ? 'more check' : 'check')} would fit, but an earlier rule or ${item.others === 1 ? 'its' : 'their'} own settings decide there.`
		: '';
	if (!item.checks.length) return others || 'No check has such a name yet.';
	const first = several ? 'An earlier rule of this file goes first where both fit, if you have it too.' : '';
	return [`${item.itemId ? "In this version it's for" : "Now it's for"} ${listed(item.checks, 20)}.`, others, first]
		.filter(Boolean)
		.join(' ');
}

/** A digest that can be compared by eye. */
export const inGroups = (sha256: string) => sha256.replace(/.{4}(?=.)/g, '$& ');

const MAX = 2 * 1024 * 1024;

/** The file as it is, to the byte, because its digest is what somebody agrees to. */
export async function textOf(file: Blob): Promise<string> {
	if (!file.size) throw new ApiError(422, 'This file is empty. Maybe a download broke off, so get it again.');
	if (file.size > MAX) throw new ApiError(422, 'This file has more than 2 MB, and no plugin is that large.');
	try {
		return new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(await file.arrayBuffer());
	} catch {
		throw new ApiError(422, 'This file isn’t text, so it isn’t a plugin.');
	}
}
