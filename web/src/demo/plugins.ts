import { exactValue, listed, plural } from '../lib/format.ts';
import { glob } from '../lib/glob.ts';
import { ruleMatches } from '../lib/config/rules.ts';
import type {
	Catalog,
	CheckRule,
	Db,
	McpServer,
	Monitor,
	MonitorBody,
	MonitorConfig,
	PluginDetail,
	PluginField,
	PluginItem,
	PluginKept,
	PluginLine,
	PluginOrder,
	PluginRun,
	PluginUse,
	Provider,
	Runbook,
	User
} from './db.ts';
import { refuse, sha256 } from './helpers.ts';
import type { Handlers } from './operations.ts';
import { fileAt, installedCode } from './plugin-files.ts';
import { Refusal, type World } from './world.ts';

type Mine =
	| 'listPlugins'
	| 'lookAtPlugin'
	| 'installPlugin'
	| 'getPlugin'
	| 'getPluginSource'
	| 'updatePlugin'
	| 'revertPlugin'
	| 'switchPlugin'
	| 'removePlugin'
	| 'getPluginRuns'
	| 'getPluginLock'
	| 'putPluginLock'
	| 'listIntegrations';

type PluginKey = Pick<PluginItem, 'kind' | 'name'>;
type Request = Catalog['requests'][number];
interface Book {
	slug: string;
	title: string;
	checks?: string[];
	body: string;
}
interface Rule {
	name: string;
	matchName?: string;
	matchLabels?: Record<string, string>;
	impact?: CheckRule['impact'];
	graceSeconds?: number;
}
interface Server {
	slug: string;
	name: string;
	url: string;
	class?: McpServer['class'];
	readTools?: string[];
}
type Report = Pick<Monitor, 'name' | 'intervalSeconds'> & {
	kind: 'app';
	timeoutSeconds?: number;
	request: string;
	read: NonNullable<MonitorConfig['read']>;
	expectStatus?: string[];
	help?: string;
};
interface File {
	format: number;
	id: string;
	name: string;
	version: string;
	by?: string;
	home?: string;
	/** What its code adds. Without code there's nothing. */
	provides?: { family: string; kind: string; name: string; description: string; fields: Provider['fields'] }[];
	content: {
		fields?: Omit<PluginField, 'value' | 'choose'>[];
		requests?: (Omit<Request, 'body'> & { body?: unknown })[];
		runbooks?: Book[];
		checkRules?: Rule[];
		toolServers?: Server[];
		monitors?: Report[];
	};
}

/** A plugin as the demo keeps it: its file, and what each copy looked like when it was made. */
export interface DemoPlugin {
	file: string;
	enabled: boolean;
	origin: string;
	agreedBy: string;
	at: string;
	/** When it was switched on or off last, if that was later. */
	switchedAt?: string;
	values: Record<string, string>;
	secrets: Record<string, string>;
	/** `added` marks what an update brought, because going back takes that away again. */
	copies: Record<string, { itemId: string; source: string; made: string; added?: boolean }>;
	before?: DemoPlugin;
	/** What its code did when that's worth reading. */
	runs?: PluginRun[];
}

const cannotRun = "This computer can't lock a plugin's process, so no plugin's code runs here unless an admin allows that.";

const read = (text: string): File => {
	let file: Partial<File> | null = null;
	try {
		file = JSON.parse(text) as Partial<File> | null;
	} catch {
		throw refuse('file', "The file isn't valid JSON, from character 1 on.");
	}
	if (
		typeof file !== 'object' ||
		file?.format !== 1 ||
		!file.id ||
		!file.name ||
		!file.version ||
		!(file.content ?? file.provides)
	)
		throw refuse('file', "The file isn't a plugin, because it doesn't say which format it has.");
	return { content: {}, ...file } as File;
};

const itemsOf = ({ content }: File) => [
	...(content.requests ?? []).map((it) => ({ kind: 'request' as const, name: it.name, title: it.description, it })),
	...(content.runbooks ?? []).map((it) => ({ kind: 'runbook' as const, name: it.slug, title: it.title, it })),
	...(content.checkRules ?? []).map((it) => ({
		...{ kind: 'checkRule' as const, name: it.name, title: `Checks named ${it.matchName ?? '*'}`, it }
	})),
	...(content.monitors ?? []).map((it) => ({ kind: 'monitor' as const, name: it.name, title: it.name, it })),
	...(content.toolServers ?? []).map((it) => ({ kind: 'toolServer' as const, name: it.slug, title: it.name, it }))
];
type Offered = ReturnType<typeof itemsOf>[number];
const keyOf = ({ kind, name }: PluginKey) => `${kind}/${name}`;

/** The host of an address, or its first part if somebody enters that. */
const goesTo = (address: string) => /^\$\{\w+\}/.exec(address)?.[0] ?? new URL(address).host;

/** Whether somebody uses a copy by now, which isn't a change of it. */
const setUp = (kind: string, copy: object) => {
	const { runner, ask, draft, components, enabled } = copy as Partial<Request & Runbook & McpServer>;
	if (kind === 'monitor') return !!enabled || !!(copy as Monitor).lastRunAt;
	if (kind === 'request') return !!runner || ask === 'policy';
	return kind === 'runbook' ? !draft || !!components?.length : kind === 'toolServer' && !!enabled;
};

const says: Record<string, string> = { read: 'only reads', operate: 'operates something', write: 'changes something' };

function previewOf(offered: Offered): string {
	switch (offered.kind) {
		case 'request': {
			const { method, url, headers, body, answer } = offered.it;
			return [
				`${method} ${url}`,
				...Object.entries(headers ?? {}).map(([name, value]) => `Header ${name}: ${value}`),
				...(body ? [`Body: ${JSON.stringify(body)}`] : []),
				answer?.fields?.length
					? `Returns ${answer.fields.map((f) => `${f.name} (${f.path})`).join(', ')} of the answer, up to ${answer.limit ?? 20} items`
					: 'Returns the status only',
				`The plugin says that it ${says[offered.it.class ?? 'read']}`
			].join('\n');
		}
		case 'runbook':
			return `${offered.it.checks?.length ? `For checks named ${offered.it.checks.join(', ')}\n\n` : ''}${offered.it.body}`;
		case 'checkRule':
			return [
				...(offered.it.impact ? [`The component is ${offered.it.impact} when one fails`] : []),
				...(offered.it.graceSeconds ? [`A failure counts after ${plural(offered.it.graceSeconds / 60, 'minute')}`] : [])
			].join('\n');
		case 'monitor': {
			const { request, intervalSeconds, read, help } = offered.it;
			const quote = (parts: string[]) => listed(parts.map(exactValue), Infinity);
			const field = (path: string) => (path === '@name' ? 'its name in the list' : exactValue(path));
			const fields = (paths: string[]) => listed(paths.map(field), Infinity);
			const has = ([name, values]: [string, string[]]) =>
				values.includes('@any')
					? `${field(name)} is there`
					: `${field(name)} is ${values.length > 1 ? 'one of ' : ''}${quote(values)}`;
			return [
				`Sends ${request} every ${plural(intervalSeconds / 60, 'minute')} without asking, once you turn it on.`,
				`Counts each entry in ${read.list ? exactValue(read.list) : 'the answer'}`,
				...Object.entries(read.only ?? {}).map((rule) => `where ${has(rule)}`),
				...Object.entries(read.except ?? {}).map((rule) => `Passes over an entry if ${has(rule)}.`),
				`Shows ${fields(read.text ?? [])}.`,
				read.id?.length && `Recognises the same problem by ${fields(read.id)}.`,
				read.link && `Links to ${field(read.link)}.`,
				help
			]
				.filter(Boolean)
				.join('\n');
		}
		case 'toolServer':
			return `${offered.it.url}\nThe plugin suggests for its tools: ${offered.it.class ?? 'nothing'}`;
	}
}

/** A copy that somebody changed, written out like what's in a file. */
function nowOf(kind: PluginKey['kind'], copy: object): string {
	if (kind === 'request') {
		const { body, ...it } = copy as Request;
		const text = previewOf({ kind, name: '', title: '', it: { ...it, ...(body && { body: JSON.parse(body) as unknown }) } });
		return `${it.description}\n${text.replace(/\n[^\n]*$/, '')}\nIts class is ${it.class}`;
	}
	if (kind === 'runbook') return `${(copy as Book).title}\n${previewOf({ kind, name: '', title: '', it: copy as Book })}`;
	if (kind === 'monitor') {
		const m = copy as Monitor;
		return previewOf({
			kind,
			name: m.name,
			title: m.name,
			it: { ...m, ...m.config, kind: 'app', request: m.config.request!, read: m.config.read! }
		});
	}
	if (kind === 'toolServer') return `${(copy as Server).name}\n${(copy as Server).url}`;
	const rule = copy as Rule;
	return `Checks named ${rule.matchName || '*'}\n${previewOf({ kind, name: '', title: '', it: rule })}`;
}

function calledHere(kind: PluginKey['kind'], copy: object): string {
	const { title, name = '', matchName } = copy as { title?: string; name?: string; matchName?: string };
	return kind === 'checkRule' ? `Checks named ${matchName || '*'}` : (title ?? name);
}

/** Why a file may not be the next version of what's here. */
function doubtsOf(file: File, old: File): string[] {
	const called = ({ name, by, home }: File) => `${name}${by ? ` by ${by}` : ''}${home ? ` (${home})` : ''}`;
	const newer = file.version.localeCompare(old.version, 'en', { numeric: true });
	return [
		...(called(file) === called(old)
			? []
			: [
					`You have ${called(old)}, and this file calls itself ${called(file)}. Anybody can write a file with the ID ${file.id}, so make sure that it's from the same people.`
				]),
		...(newer < 0 ? [`This is an older version. You have ${old.version}, and this is ${file.version}.`] : []),
		...(newer ? [] : [`You have ${file.version} already, and this is another file with the same version.`])
	];
}

const kindOf = (file: File, kind: string) => `${file.id}.${kind}`;

/** The requests, the secrets and the stores, with the plugins that they were read with. */
export const catalogOf = (world: World): Catalog => ({
	...world.db.catalog,
	installed: Object.fromEntries(world.db.plugins.map((plugin) => [read(plugin.file).id, plugin.at]))
});

/** What a store of a plugin's kind asks for. */
export const fieldsOfPlugin = (world: World, kind: string) =>
	world.db.plugins
		.map((plugin) => read(plugin.file))
		.flatMap((file) => file.provides?.filter((p) => kindOf(file, p.kind) === kind) ?? [])[0]?.fields ?? [];

function linesOf({ id, content, provides }: File): Omit<PluginLine, 'new'>[] {
	// The server works these out from any file. Here they're written down for the example alone.
	const ours = [installedCode, fileAt('lockers')].map((text) => JSON.stringify(read(text).provides));
	if (provides && !(id === 'lockers' && ours.includes(JSON.stringify(provides))))
		return [
			{
				about: 'In this demo',
				text: "Firstline would say here where this file's code connects to and what it gets. The demo can't tell."
			}
		];
	if (provides)
		return [
			{ about: 'It adds', text: `A secret store, "${provides[0]!.name}".` },
			{ about: 'It connects to', text: 'The address you enter, and nothing else.' },
			{ about: "It's told", text: 'The key of each secret that\'s wanted and what you enter for "address".' },
			{
				about: 'It gives back',
				text: "The names of the keys that your login sees, and the secrets that your requests and scripts ask for. Those are masked in answers, like any other. If it gives back the wrong one, Firstline can't tell."
			},
			{
				about: 'It uses your login',
				text: 'Firstline adds what you enter for "token" to its requests to the address you enter, and doesn\'t give it to the code.'
			},
			{
				about: "It can't",
				text: 'Read other settings, secrets or files, act by itself or approve anything. Its code only runs when somebody tests the login, or when a search, a request or a script needs it.'
			}
		];
	const n = (list: unknown[] | undefined, one: string, many: string) =>
		list?.length ? [list.length === 1 ? one : `${list.length} ${many}`] : [];
	const offers = [
		...n(content.requests, 'a named request', 'named requests'),
		...n(content.runbooks, 'a runbook', 'runbooks'),
		...n(content.checkRules, 'a check rule', 'check rules'),
		...n(content.monitors, 'an app report', 'app reports'),
		...n(content.toolServers, 'a connection to a tool server', 'connections to tool servers')
	].join(', ');
	const secrets = (content.fields ?? []).filter((f) => f.type === 'secret').map((f) => f.name);
	const operate = (content.requests ?? []).filter((r) => r.class !== 'read').length;
	const reads = (content.requests ?? []).length - operate;
	return [
		{ about: 'It offers', text: `${offers[0]?.toUpperCase()}${offers.slice(1)}. You pick what you want.` },
		{ about: 'It connects to', text: 'The address you enter, and nothing else.' },
		...(secrets.length
			? [
					{
						about: 'Your login',
						text: `What you enter or choose for ${secrets.map((name) => `"${name}"`).join(' and ')} is kept as a secret. The requests send it only to their own address, and one that you choose keeps what it's allowed elsewhere. A request can use that login for whatever the login allows${operate ? '' : ', so use one that can only read'}.`
					}
				]
			: []),
		...(content.requests?.length
			? [
					{
						about: 'Requests',
						text: `Each asks for approval every time, until you change that. According to the plugin, ${[reads && `${reads} only ${reads > 1 ? 'read' : 'reads'}`, operate && `${operate} ${operate > 1 ? 'operate' : 'operates'} something`].filter(Boolean).join(' and ')}.`
					}
				]
			: []),
		...(content.runbooks?.length
			? [
					{
						about: 'Runbooks',
						text: "A runbook tells the responder what to do. These are drafts that it can't see, until somebody has read them and takes them over."
					}
				]
			: []),
		...(content.checkRules?.length
			? [{ about: 'Check rules', text: 'They count at once, after the rules you have. You see which checks each one is for.' }]
			: []),
		...(content.monitors?.length
			? [
					{
						about: 'App reports',
						text: 'They start turned off. Once you turn one on, it sends its request on a schedule without asking.'
					}
				]
			: []),
		...(content.toolServers?.length
			? [{ about: 'Tool servers', text: "They're switched off and have no login. You decide what their tools may do." }]
			: []),
		{
			about: "It can't",
			text: content.monitors?.length
				? "Run anything, or read your settings, secrets or files. There's no code in it."
				: "Run anything, read your settings, secrets or files, or act by itself. There's no code in it."
		}
	];
}

/** Adding, updating and removing plugins, close enough to the server that every state of the pages can be seen. */
export function pluginOperations(
	world: World,
	monitors: {
		create(body: MonitorBody, user: User): Promise<Monitor>;
		update(id: string, body: MonitorBody, user: User): Monitor | Promise<Monitor>;
		remove(id: string, user: User): void | Promise<void>;
	}
): Pick<Handlers, Mine> {
	const stamp = () => ({ createdAt: world.now(), updatedAt: world.now() });
	const find = (id: string) => {
		const plugin = world.db.plugins.find((p) => read(p.file).id === id);
		if (!plugin) throw new Refusal(404, 'not found');
		return plugin;
	};

	const usesOf = (file: File): PluginUse[] =>
		world.db.catalog.secretStores
			.filter((s) => s.kind.startsWith(`${file.id}.`))
			.map((s) => ({
				...{ family: 'secretStore', kind: s.kind, name: s.name, again: false },
				gone: !file.provides?.some((p) => kindOf(file, p.kind) === s.kind)
			}));

	/** A copy as it is now, or nothing once it's gone. */
	const current = (db: Db, kind: string, id: string): object | undefined => {
		if (kind === 'request') return db.catalog.requests.find((r) => r.name === id);
		if (kind === 'monitor') return db.monitors.find((m) => m.id === id);
		if (kind === 'runbook') return db.runbooks.find((r) => r.id === id);
		if (kind === 'checkRule') return db.checkRules.find((r) => r.id === id);
		return db.mcpServers.find((s) => s.id === id);
	};
	const part = (kind: string, it: object | undefined): string => {
		if (!it) return '';
		const wanted: Record<string, string[]> = {
			request: ['name', 'method', 'url', 'headers', 'body', 'answer', 'description', 'class', 'args'],
			runbook: ['slug', 'title', 'body', 'checks'],
			checkRule: ['matchName', 'matchLabels', 'impact', 'graceSeconds'],
			monitor: ['name', 'intervalSeconds', 'timeoutSeconds', 'config'],
			toolServer: ['slug', 'name', 'url']
		};
		return JSON.stringify(wanted[kind]!.map((name) => (it as Record<string, unknown>)[name]));
	};
	const problemOf = ({ kind, name }: PluginKey): string => {
		const { catalog, runbooks, mcpServers } = world.db;
		const taken =
			(kind === 'request' && catalog.requests.some((r) => r.name === name)) ||
			(kind === 'runbook' && runbooks.some((r) => r.slug === name)) ||
			(kind === 'monitor' && world.db.monitors.some((m) => m.name === name)) ||
			(kind === 'toolServer' && mcpServers.some((s) => s.slug === name));
		return taken ? `There's something else called ${name} already.` : '';
	};

	async function look(text: string, origin: string) {
		const file = read(text);
		const old = world.db.plugins.find((p) => read(p.file).id === file.id);
		const before = old && read(old.file);
		const agreed = before ? linesOf(before).map((l) => l.text) : [];
		const lines = linesOf(file);
		const earlier = new Map(before ? itemsOf(before).map((o) => [keyOf(o), o]) : []);
		const items = itemsOf(file).map((offered): PluginItem => {
			const key = keyOf(offered);
			const copy = old?.copies[key];
			const now = copy && current(world.db, offered.kind, copy.itemId);
			const source = JSON.stringify(offered.it);
			const matching =
				offered.kind === 'checkRule' ? world.db.checks.filter((c) => glob(offered.it.matchName ?? '*', c.name)) : [];
			const place = now ? world.db.checkRules.indexOf(now as CheckRule) : world.db.checkRules.length;
			const decided = matching.filter(
				(c) => c.configured || c.managed || world.db.checkRules.slice(0, place).some((rule) => ruleMatches(rule, c))
			);
			const fits = {
				checks: matching
					.filter((c) => !decided.includes(c))
					.map((c) => c.name)
					.toSorted(),
				others: decided.length
			};
			const about = {
				...{ kind: offered.kind, name: offered.name, title: offered.title, preview: previewOf(offered), notes: [] },
				...(offered.kind === 'monitor' && { request: offered.it.request, running: !!(now as Monitor | undefined)?.enabled }),
				fields: (file.content.fields ?? []).filter((f) => new RegExp(`[{.]${f.name}\\}`).test(source)).map((f) => f.name),
				goes: 'url' in offered.it ? goesTo(offered.it.url) : '',
				monitors: offered.kind === 'request' ? monitorsOf(world.db, copy && now ? copy.itemId : offered.name) : [],
				...{ before: '', now: '', added: false, replaced: false, checks: [] as string[], others: 0 }
			};
			if (copy && now) {
				const changed = part(offered.kind, now) !== copy.made;
				const newer = copy.source !== source;
				return {
					...about,
					...(about.running &&
						newer && {
							notes: [
								'This monitor is on. If you replace it, it sends the request and reads the answer by the new rules at once, without asking.'
							]
						}),
					...(offered.kind === 'monitor' && { title: (now as Monitor).name }),
					...{ state: newer ? 'newer' : 'same', itemId: copy.itemId, changed, problem: '' },
					draft: offered.kind === 'runbook' && !!(now as Runbook).draft,
					before: newer && earlier.has(key) ? `${earlier.get(key)!.title}\n${previewOf(earlier.get(key)!)}` : '',
					now: changed ? nowOf(offered.kind, now) : '',
					added: !!old.before && !!copy.added && !setUp(offered.kind, now) && !about.monitors.length,
					replaced:
						!!old.before && !copy.added && old.before.copies[key] !== undefined && old.before.copies[key].made !== copy.made,
					...(newer || changed ? fits : {})
				};
			}
			return {
				...about,
				...{ state: earlier.has(key) ? 'offered' : 'new', itemId: '', changed: false, draft: false, problem: problemOf(offered) },
				...fits
			};
		});
		for (const item of items) {
			if (!item.request) continue;
			const request = items.find((r) => r.kind === 'request' && r.name === item.request);
			const local = world.db.catalog.requests.find((r) => r.name === request?.itemId);
			if (!local) continue;
			if (request?.changed || (item.running && item.state === 'newer'))
				item.notes.push(`Here the request ${local.name} sends ${local.method} ${local.url}.`);
			if (item.running && item.state === 'newer') item.requestSum = await sha256(part('request', local));
		}
		// Going back gives the reports that the update replaced their earlier request.
		const was = new Map(old?.before ? itemsOf(read(old.before.file)).map((o) => [keyOf(o), o.it as { request?: string }]) : []);
		const going = items.filter((m) => m.kind === 'monitor' && (m.added || (m.replaced && !m.changed)));
		for (const item of items) {
			if (item.kind !== 'request' || !item.replaced) continue;
			item.back = [
				...item.monitors.filter((name) => !going.some((m) => m.title === name)),
				...going.filter((m) => m.replaced && was.get(keyOf(m))?.request === item.name).map((m) => m.title)
			];
		}
		const names = new Set(items.map(keyOf));
		return {
			...{ id: file.id, name: file.name, version: file.version, by: file.by ?? '', home: file.home ?? '', origin },
			...{ sha256: await sha256(text), agreement: await sha256(JSON.stringify(lines)) },
			lines: lines.map((line) => ({ ...line, new: !!before && !agreed.includes(line.text) })),
			fields: (file.content.fields ?? []).map((field) => ({
				...field,
				value: (field.type === 'secret' ? old?.secrets[field.name] : old?.values[field.name]) ?? '',
				choose: field.type === 'secret' && !!old?.secrets[field.name]
			})),
			items,
			provides: (file.provides ?? []).map(({ family, kind, name, description }) => ({
				...{ family, kind: kindOf(file, kind), name, description }
			})),
			uses: usesOf(file),
			cannotRun: file.provides && world.db.pluginLock.without && !world.db.pluginLock.allowed ? cannotRun : '',
			left: Object.entries(old?.copies ?? {}).flatMap(([key, copy]) => {
				const [kind, name] = splitKey(key);
				const now = current(world.db, kind, copy.itemId);
				if (names.has(key) || !now) return [];
				const monitors = kind === 'request' ? monitorsOf(world.db, copy.itemId) : [];
				return [
					{ kind, name, title: calledHere(kind, now), itemId: copy.itemId, changed: part(kind, now) !== copy.made, monitors }
				];
			}),
			...{
				installed: before?.version ?? '',
				installedProblem: '',
				installedSha256: old ? await sha256(old.file) : '',
				managed: false
			},
			...(old && old.file !== text
				? {
						replaces: { name: before!.name, by: before!.by ?? '', home: before!.home ?? '', origin: old.origin },
						doubts: doubtsOf(file, before!)
					}
				: { doubts: [] })
		};
	}

	async function detail(plugin: DemoPlugin): Promise<PluginDetail> {
		return {
			...(await look(plugin.file, plugin.origin)),
			...{ enabled: plugin.enabled, problem: '', agreedBy: { kind: 'user', id: plugin.agreedBy }, agreedAt: plugin.at },
			before: plugin.before ? read(plugin.before.file).version : '',
			beforeSha256: plugin.before ? await sha256(plugin.before.file) : '',
			updatedAt: plugin.switchedAt ?? plugin.at
		};
	}

	async function write(
		user: User,
		plugin: DemoPlugin,
		offered: Offered,
		pick: NonNullable<PluginOrder['picks']>[number],
		id: string | undefined
	) {
		const from = { plugin: read(plugin.file).id, ...(!plugin.enabled && { paused: true }) };
		const fill = <T>(value: T): T =>
			JSON.parse(
				JSON.stringify(value)
					.replace(/\$\{(\w+)\}/g, (_, name: string) => plugin.values[name] ?? '')
					.replace(/\{\{secret\.(\w+)\}\}/g, (_, name: string) => `{{secret.${plugin.secrets[name] ?? name}}}`)
			) as T;
		const { db } = world;
		const place = <T extends { id: string }>(list: T[], made: T) => {
			const at = list.findIndex((item) => item.id === made.id);
			if (at < 0) list.push(made);
			else list[at] = made;
			return made.id;
		};
		switch (offered.kind) {
			case 'request': {
				const { body, ...rest } = fill(offered.it);
				const made: Request = { ...rest, ...(body !== undefined && { body: JSON.stringify(body) }), ask: 'always' };
				const requests = db.catalog.requests.filter((r) => r.name !== made.name);
				db.catalog = { ...db.catalog, requests: [...requests, made] };
				return made.name;
			}
			case 'runbook': {
				const old = db.runbooks.find((r) => r.id === id);
				const { slug, title, checks = [], body } = fill(offered.it);
				return place(db.runbooks, {
					...{ id: id ?? world.id('rbk'), slug, title, checks, body, components: old?.components ?? [] },
					...{ draft: true, managed: false, ...stamp(), ...from }
				});
			}
			case 'checkRule': {
				const { matchName = '', matchLabels = {}, impact = null, graceSeconds = null } = offered.it;
				return place(db.checkRules, {
					...{ id: id ?? world.id('rul'), position: db.checkRules.length, sourceId: null, matchName, matchLabels, impact },
					...{ graceSeconds, componentId: pick.componentId ?? null, muted: false, managed: false, ...stamp(), ...from }
				});
			}
			case 'monitor': {
				const old = db.monitors.find((m) => m.id === id);
				const { kind, name, intervalSeconds, timeoutSeconds = 10, request, ...config } = fill(offered.it);
				const local = plugin.copies[`request/${request}`]?.itemId;
				if (!local) throw refuse('picks', `Pick the request ${request} from this plugin too.`);
				const body = {
					name,
					kind,
					intervalSeconds,
					timeoutSeconds,
					config: { ...config, request: local },
					enabled: old?.enabled ?? false
				};
				const saved = old ? await monitors.update(old.id, body, user) : await monitors.create(body, user);
				Object.assign(saved, from);
				return saved.id;
			}
			case 'toolServer': {
				const { slug, name, url, class: suggested, readTools = [] } = fill(offered.it);
				const made: McpServer = {
					...{ id: id ?? world.id('mcp'), slug, name, url, enabled: false, managed: false, lastError: '' },
					class: (pick.suggested && suggested) || 'dangerous',
					readTools: pick.suggested ? readTools : [],
					...{ ...stamp(), ...from }
				};
				return place(db.mcpServers, made);
			}
		}
	}

	async function put(old: DemoPlugin | undefined, order: PluginOrder, user: User) {
		const file = read(order.file);
		const looked = await look(order.file, order.origin ?? 'upload');
		if (looked.sha256 !== order.sha256 || looked.agreement !== order.agreement)
			throw new Refusal(409, "This isn't the file that you were shown. Look at it again before you install it.");
		const other = !!old && old.file !== order.file;
		const next: DemoPlugin = {
			...{ file: order.file, enabled: old?.enabled ?? true, origin: other || !old ? looked.origin : old.origin },
			...{
				agreedBy: user.id,
				at: world.now(),
				values: { ...old?.values },
				secrets: { ...old?.secrets },
				copies: { ...old?.copies }
			},
			...(other ? { before: old } : old?.before && { before: old.before })
		};
		if (other)
			next.copies = Object.fromEntries(Object.entries(next.copies).map(([key, copy]) => [key, { ...copy, added: false }]));
		const picks = (order.picks ?? []).filter((pick) => pick.do !== 'keep');
		for (const pick of picks) {
			if (pick.kind !== 'monitor' || pick.do !== 'replace') continue;
			const item = looked.items.find((it) => keyOf(it) === keyOf(pick));
			if (!item?.running) continue;
			if (!pick.running) throw new Refusal(409, `The monitor "${item.title}" is on now. Look at the plugin again.`);
			if (picks.some((p) => p.kind === 'request' && p.name === item.request)) continue;
			if (!item.requestSum || pick.requestSum !== item.requestSum)
				throw new Refusal(409, `The request ${item.request} changed meanwhile. Look at the plugin again.`);
		}
		const wanted = new Set(picks.flatMap((pick) => looked.items.find((it) => keyOf(it) === keyOf(pick))?.fields ?? []));
		for (const field of file.content.fields ?? []) {
			if (!wanted.has(field.name)) continue;
			if (field.type !== 'secret') {
				const value = order.values?.[field.name]?.trim() ?? '';
				if (!value && field.required) throw refuse(`values.${field.name}`, 'is required');
				if (value && field.type === 'url' && !/^https?:\/\/[^/]+/.test(value))
					throw refuse(`values.${field.name}`, 'must be an address that starts with http:// or https://');
				next.values[field.name] = value.replace(/\/+$/, '');
				continue;
			}
			const { use = '', value = '' } = order.secrets?.[field.name] ?? {};
			if (!use && value.trim().length < 8)
				throw refuse(
					`secrets.${field.name}`,
					value.trim() ? "needs at least 8 characters, or Firstline couldn't mask it in answers" : 'is required'
				);
			const entry = world.db.catalog.secrets.find((s) => s.name === use);
			if (use && !entry) throw refuse(`secrets.${field.name}`, "isn't there any more. Enter it again, or choose another one");
			const name = use || `plugin_${file.id.replaceAll('-', '_')}_${field.name.toLowerCase()}`;
			next.secrets[field.name] = name;
			if (!world.db.secrets.includes(name)) world.db.secrets.push(name);
			if (!use) {
				const host = new URL(next.values['url'] ?? 'https://app.example').host;
				const secrets = world.db.catalog.secrets.filter((s) => s.name !== name);
				secrets.push({ name, description: `Entered for the plugin ${file.id}.`, hosts: [host] });
				world.db.catalog = { ...world.db.catalog, secrets };
			}
		}
		for (const offered of itemsOf(file)) {
			const pick = (order.picks ?? []).find((p) => keyOf(p) === keyOf(offered));
			if (!pick) continue;
			const key = keyOf(offered);
			const source = JSON.stringify(offered.it);
			const copy = next.copies[key];
			if (pick.do === 'keep') {
				if (copy) next.copies[key] = { ...copy, source };
				continue;
			}
			const itemId = await write(user, next, offered, pick, copy?.itemId);
			next.copies[key] = {
				...{ itemId, source, made: part(offered.kind, current(world.db, offered.kind, itemId)) },
				...((copy ? copy.added : other) && { added: true })
			};
		}
		world.db.plugins = [...world.db.plugins.filter((p) => p !== old), next];
		return done(user, old ? 'update' : 'install', file.id, next);
	}

	function done(user: User, action: string, id: string, plugin: DemoPlugin) {
		world.audit({ kind: 'user', id: user.id }, `plugin.${action}`, 'plugin', id);
		world.applyRules();
		world.publish('settings.changed', null, id, { kind: 'plugin' });
		return detail(plugin);
	}

	const drop = async (user: User, kind: string, id: string) => {
		const { db } = world;
		if (kind === 'request') db.catalog = { ...db.catalog, requests: db.catalog.requests.filter((r) => r.name !== id) };
		else if (kind === 'monitor') await monitors.remove(id, user);
		else if (kind === 'runbook') db.runbooks = db.runbooks.filter((r) => r.id !== id);
		else if (kind === 'checkRule') db.checkRules = db.checkRules.filter((r) => r.id !== id);
		else db.mcpServers = db.mcpServers.filter((s) => s.id !== id);
	};
	/** Why a monitor needs a request to stay, or nothing. */
	const sentBy = (kind: string, id: string) => {
		const [monitor] = kind === 'request' ? monitorsOf(world.db, id) : [];
		return monitor && `the monitor ${monitor} uses it`;
	};
	const stays = (kind: PluginKey['kind'], name: string, id: string, why = 'somebody changed it'): PluginKept => {
		return { kind, name, title: calledHere(kind, current(world.db, kind, id) ?? {}), why };
	};
	const mark = (id: string, from: { plugin?: string; paused?: boolean }) => {
		const marked = <T extends { plugin?: string; paused?: boolean }>(list: T[]) =>
			list.map((item) => {
				if (item.plugin !== id) return item;
				const { plugin: _, paused: __, ...rest } = item;
				return { ...(rest as T), ...from };
			});
		world.db.monitors = marked(world.db.monitors);
		world.db.runbooks = marked(world.db.runbooks);
		world.db.checkRules = marked(world.db.checkRules);
		world.db.mcpServers = marked(world.db.mcpServers);
	};

	return {
		listPlugins: () =>
			world.db.plugins.map((plugin) => {
				const file = read(plugin.file);
				const { id, name, version, by = '', home = '' } = file;
				const crash = plugin.runs?.find((run) => run.crash && run.version === version);
				const copies = Object.entries(plugin.copies).filter(([key, copy]) => current(world.db, key.split('/')[0]!, copy.itemId));
				return {
					...{ id, name, version, by, home, enabled: plugin.enabled, managed: false, problem: '', items: copies.length },
					requests: copies.filter(([key]) => key.startsWith('request/')).map(([, copy]) => copy.itemId),
					updatedAt: plugin.at,
					uses: usesOf(file).length,
					...(crash && { crashedAt: crash.at })
				};
			}),
		getPluginRuns: ({ path }) => find(path.id).runs ?? [],
		getPluginLock: () => world.db.pluginLock,
		putPluginLock: ({ body, user }) => {
			world.db.pluginLock = { ...world.db.pluginLock, allowed: body.allowed, by: { kind: 'user', id: user.id }, at: world.now() };
			world.publish('settings.changed');
			return world.db.pluginLock;
		},
		listIntegrations: () => ({
			...{ sources: [], channels: [], targets: [], importers: [] },
			stores: world.db.plugins
				.filter((plugin) => plugin.enabled)
				.flatMap((plugin) => {
					const file = read(plugin.file);
					return (file.provides ?? []).map(({ kind, name, description, fields }) => ({
						...{ kind: kindOf(file, kind), name, description, fields, capabilities: [], display: {} },
						plugin: { id: file.id, name: file.name, by: file.by ?? '', version: file.version, revision: plugin.at }
					}));
				})
		}),
		lookAtPlugin: async ({ body }) => {
			if (!body.file === !body.address) throw refuse('file', 'is needed, or an address, but not both');
			if (body.address && !/^https:\/\/[^/]+\.[^/]+/.test(body.address)) throw refuse('address', 'has to start with https://');
			const file = body.file ?? fileAt(body.address!);
			return { ...(await look(file, body.address ?? body.name ?? 'upload')), file };
		},
		installPlugin: ({ body, user }) => {
			const { id } = read(body.file);
			if (world.db.plugins.some((p) => read(p.file).id === id))
				throw new Refusal(409, `${id} is installed already. Update it on its page.`);
			return put(undefined, body, user);
		},
		getPlugin: ({ path }) => detail(find(path.id)),
		getPluginSource: ({ path }) => ({ file: find(path.id).file }),
		updatePlugin: async ({ path, body, user }) => {
			const old = find(path.id);
			if ((await sha256(old.file)) !== body.installed)
				throw new Refusal(409, `Somebody changed ${path.id} meanwhile. Look at it again.`);
			return put(old, body, user);
		},
		revertPlugin: async ({ path, body, user }) => {
			const now = find(path.id);
			const { before } = now;
			if (!before) throw new Refusal(409, `There's no earlier version of ${path.id} to go back to.`);
			if ((await sha256(now.file)) !== body.installed || (await sha256(before.file)) !== body.before)
				throw new Refusal(409, `Somebody changed ${path.id} meanwhile. Look at it again.`);
			const kept: PluginKept[] = [];
			const copies = { ...before.copies };
			const old = new Map(itemsOf(read(before.file)).map((o) => [keyOf(o), o]));
			for (const [key, copy] of Object.entries(now.copies).sort(([a], [b]) => monitorsFirst(a, b))) {
				const [kind, name] = splitKey(key);
				const was = before.copies[key];
				if (was?.made === copy.made) continue;
				if (part(kind, current(world.db, kind, copy.itemId)) !== copy.made) kept.push(stays(kind, name, copy.itemId));
				else if (was) {
					await write(user, before, old.get(key)!, { kind, name, do: 'replace' }, was.itemId);
					continue;
				} else if (copy.added) {
					const used = setUp(kind, current(world.db, kind, copy.itemId) ?? {})
						? 'somebody has set it up since'
						: sentBy(kind, copy.itemId);
					if (!used) {
						await drop(user, kind, copy.itemId);
						continue;
					}
					kept.push(stays(kind, name, copy.itemId, used));
				}
				copies[key] = { ...copy, added: false };
			}
			world.db.plugins = world.db.plugins.map((p) =>
				p === now ? { ...before, copies, enabled: now.enabled, at: world.now() } : p
			);
			await done(user, 'back', path.id, before);
			return { kept };
		},
		switchPlugin: async ({ path, body, user }) => {
			const old = find(path.id);
			const next = { ...old, enabled: body.enabled, switchedAt: world.now() };
			world.db.plugins = world.db.plugins.map((p) => (p === old ? next : p));
			mark(path.id, { plugin: path.id, ...(!body.enabled && { paused: true }) });
			await done(user, body.enabled ? 'enable' : 'disable', path.id, next);
		},
		removePlugin: async ({ path, query, user }) => {
			const plugin = find(path.id);
			if ((await sha256(plugin.file)) !== query.installed || (plugin.switchedAt ?? plugin.at) !== query.updated)
				throw new Refusal(409, `Somebody changed ${path.id} meanwhile. Look at it again.`);
			const kept: PluginKept[] = [];
			for (const key of (query.delete ?? []).toSorted(monitorsFirst)) {
				const [kind, name] = splitKey(key);
				const copy = plugin.copies[key];
				if (!copy) throw refuse('delete', `names ${name}, which didn't come from ${path.id}`);
				if (part(kind, current(world.db, kind, copy.itemId)) !== copy.made) kept.push(stays(kind, name, copy.itemId));
				else if (sentBy(kind, copy.itemId)) kept.push(stays(kind, name, copy.itemId, sentBy(kind, copy.itemId)));
				else await drop(user, kind, copy.itemId);
			}
			mark(path.id, {});
			world.db.plugins = world.db.plugins.filter((p) => p !== plugin);
			await done(user, 'remove', path.id, plugin);
			return { kept };
		}
	};
}

function splitKey(key: string): [PluginKey['kind'], string] {
	const slash = key.indexOf('/');
	return [key.slice(0, slash) as PluginKey['kind'], key.slice(slash + 1)];
}
const monitorsFirst = (a: string, b: string) => Number(b.startsWith('monitor/')) - Number(a.startsWith('monitor/'));
/** The app reports that send a request by themselves. */
const monitorsOf = (db: Db, name: string) =>
	db.monitors.filter((m) => m.kind === 'app' && m.config.request === name).map((m) => m.name);

/** The one that's installed when the demo starts: its request and its runbook, which is still a draft. */
export const seedPlugin = (file: string, runbook: Runbook, at: string): { plugin: DemoPlugin; request: Request } => {
	const [asked, book] = itemsOf(read(file)) as [Offered & { kind: 'request' }, Offered & { kind: 'runbook' }];
	const request: Request = {
		...(asked.it as Request),
		url: asked.it.url.replace('${url}', 'https://heating.harbourlane.example'),
		headers: { Authorization: 'Bearer {{secret.plugin_heating_token}}' },
		ask: 'always'
	};
	const { slug, title, body, checks } = runbook;
	const { name, method, url, headers, answer, description } = request;
	return {
		request,
		plugin: {
			...{ file, enabled: true, origin: 'heating-1.0.0.json', agreedBy: 'usr_priya', at },
			values: { url: 'https://heating.harbourlane.example' },
			secrets: { token: 'plugin_heating_token' },
			copies: {
				'request/heating-status': {
					itemId: request.name,
					source: JSON.stringify(asked.it),
					made: JSON.stringify([name, method, url, headers, null, answer, description, request.class, null])
				},
				'runbook/heating-cold': {
					itemId: runbook.id,
					source: JSON.stringify(book.it),
					made: JSON.stringify([slug, title, body, checks])
				}
			}
		}
	};
};

/** One with code that's installed when the demo starts. A store of its kind is in use. */
export const seedCode = (file: string, at: string, runs: PluginRun[]): DemoPlugin => ({
	...{ file, enabled: true, origin: 'lockers-1.2.0.json', agreedBy: 'usr_priya', at },
	...{ values: {}, secrets: {}, copies: {}, runs }
});
