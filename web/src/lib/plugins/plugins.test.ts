import { describe, expect, it } from 'vitest';
import type { PluginField, PluginItem } from '#lib/api/index.ts';
import {
	countOf,
	fieldsFor,
	fitsNow,
	inGroups,
	orderFor,
	spoken,
	startWith,
	stayed,
	stepOf,
	textOf,
	titleOf,
	type Looked
} from './plugins.ts';

const item = (kind: PluginItem['kind'], name: string, more: Partial<PluginItem> = {}): PluginItem => ({
	...{ kind, name, title: name, preview: '', before: '', now: '', added: false, notes: [], fields: [], checks: [], others: 0 },
	...{ state: 'new', itemId: '', changed: false, draft: false, problem: '' },
	...more
});
const field = (name: string, type: PluginField['type'], more: Partial<PluginField> = {}): PluginField => ({
	...{ name, type, label: name, required: true, value: '', choose: false },
	...more
});
const look = (items: PluginItem[], more: Partial<Looked> = {}): Looked => ({
	...{ id: 'acme', name: 'Acme', version: '1.1.0', by: '', home: '', origin: 'acme.json', sha256: 'new', agreement: 'agreed' },
	...{ installed: '', installedSha256: '', managed: false, left: [], lines: [], items, doubts: [] },
	fields: [field('url', 'url', { value: 'https://acme.example' }), field('token', 'secret'), field('room', 'text')],
	...more
});
const installed = { installed: '1.0.0', installedSha256: 'old' };
const ticked = (of: Looked) =>
	Object.entries(startWith(of).choices)
		.filter(([, choice]) => choice.add || choice.replace)
		.map(([key]) => key);

describe("what's ticked at first", () => {
	const mixed = [
		item('request', 'status'),
		item('runbook', 'cold'),
		item('checkRule', 'names'),
		item('toolServer', 'acme'),
		item('request', 'taken', { problem: "There's something else called taken already." })
	];

	it("is what does nothing by itself, so a check rule isn't, nor what can't be added", () => {
		expect(ticked(look(mixed))).toEqual(['request/status', 'runbook/cold', 'toolServer/acme']);
		expect(startWith(look(mixed)).choices['toolServer/acme']!.suggested).toBe(false);
	});

	it("is what's new or untouched in an update, and never what somebody changed or left out", () => {
		const update = look(
			[
				item('request', 'fresh'),
				item('request', 'left-out', { state: 'offered' }),
				item('request', 'untouched', { state: 'newer', itemId: 'untouched' }),
				item('request', 'mine', { state: 'newer', itemId: 'mine', changed: true }),
				item('request', 'same', { state: 'same', itemId: 'same' }),
				item('checkRule', 'counts-at-once', { state: 'newer', itemId: 'rul_1' })
			],
			installed
		);
		expect(ticked(update)).toEqual(['request/fresh', 'request/untouched']);
	});

	it("is nothing in a file that may be somebody else's, and the login isn't chosen for it", () => {
		const items = [item('request', 'fresh'), item('request', 'untouched', { state: 'newer', itemId: 'untouched' })];
		const fields = [field('token', 'secret', { value: 'plugin_acme_token', choose: true })];
		const next = look(items, { ...installed, fields });
		expect(startWith(next).secrets['token']!.use).toBe('plugin_acme_token');
		const doubted = { ...next, doubts: ['You have Acme by Acme, and this file calls itself Acme by Somebody Else.'] };
		expect(ticked(doubted)).toEqual([]);
		expect(startWith(doubted).secrets['token']!.use).toBe('');
	});

	it("is nothing when somebody opens the page of a plugin that's there", () => {
		const page = look([item('request', 'status', { state: 'offered' })], { installed: '1.1.0', installedSha256: 'new' });
		expect(stepOf(page)).toBe('more');
		expect(ticked(page)).toEqual([]);
	});
});

describe('what is sent', () => {
	it('only has the fields that what was picked needs', () => {
		const two = look([item('request', 'status', { fields: ['url'] }), item('request', 'reset', { fields: ['url', 'token'] })]);
		const wanted = startWith(two);
		wanted.secrets['token'] = { use: '', value: 'open-sesame' };
		expect(fieldsFor(two, wanted).map((f) => f.name)).toEqual(['url', 'token']);
		expect(orderFor(two, 'the file', wanted)).toEqual({
			...{ file: 'the file', sha256: 'new', agreement: 'agreed', origin: 'acme.json' },
			picks: [
				{ kind: 'request', name: 'status', do: 'add' },
				{ kind: 'request', name: 'reset', do: 'add' }
			],
			values: { url: 'https://acme.example' },
			secrets: { token: { value: 'open-sesame' } }
		});
		wanted.choices['request/reset']!.add = false;
		const less = orderFor(two, 'the file', wanted);
		expect(less.secrets).toEqual({});
		expect(less.picks).toHaveLength(1);
	});

	it('names a stored secret instead of what was typed before', () => {
		const one = look([item('request', 'status', { fields: ['token'] })]);
		const wanted = startWith(one);
		wanted.secrets['token'] = { use: 'acme_reader', value: 'typed-first' };
		expect(orderFor(one, '', wanted).secrets).toEqual({ token: { use: 'acme_reader' } });
	});

	it('keeps what somebody changed until they say replace, and then says that they knew', () => {
		const update = look([item('request', 'mine', { state: 'newer', itemId: 'mine', changed: true })], installed);
		const wanted = startWith(update);
		expect(orderFor(update, '', wanted).picks).toEqual([{ kind: 'request', name: 'mine', do: 'keep' }]);
		expect(countOf(update, wanted)).toBe(0);
		wanted.choices['request/mine']!.replace = true;
		expect(orderFor(update, '', wanted).picks).toEqual([{ kind: 'request', name: 'mine', do: 'replace', overwrite: true }]);
	});

	it("doesn't take a tool server's class from the plugin unless somebody says so", () => {
		const one = look([item('toolServer', 'acme')]);
		const wanted = startWith(one);
		expect(orderFor(one, '', wanted).picks).toEqual([{ kind: 'toolServer', name: 'acme', do: 'add', suggested: false }]);
	});
});

it('says which checks a rule would be for, and why not for the others', () => {
	expect(fitsNow(item('checkRule', 'r'))).toBe('No check has such a name yet.');
	expect(fitsNow(item('checkRule', 'r', { checks: ['Mail'], others: 2 }))).toBe(
		"Now it's for Mail. 2 more checks would fit, but an earlier rule or their own settings decide there."
	);
	expect(fitsNow(item('checkRule', 'r', { others: 1 }))).toMatch(/^1 more check would fit/);
	expect(fitsNow(item('checkRule', 'r', { itemId: 'rul_1', checks: ['Mail'] }))).toBe("In this version it's for Mail.");
});

it('calls a request by the name that it has here, also when somebody renamed it', () => {
	expect(titleOf(item('request', 'open', { itemId: 'open-it' }))).toBe('open-it');
	expect(spoken(item('request', 'open'))).toBe('open');
});

it('says what stayed, and why', () => {
	expect(stayed({ kept: [] })).toBe('');
	const why = 'somebody changed it';
	const kept = [
		{ kind: 'request' as const, name: 'open', title: 'open-it', why },
		{ kind: 'runbook' as const, name: 'stuck', title: 'A locker is stuck', why: 'the config files have it' }
	];
	expect(stayed({ kept })).toBe(
		' What stayed: open-it (somebody changed it) and the runbook “A locker is stuck” (the config files have it).'
	);
});

it('shows a digest in groups that can be compared', () => {
	expect(inGroups('9f2c41d80a')).toBe('9f2c 41d8 0a');
});

describe('reading a file', () => {
	it('keeps every byte, also a mark at the start, because the digest is about them', async () => {
		const bytes = new Uint8Array([0xef, 0xbb, 0xbf, 0x7b, 0x7d, 0x0d, 0x0a]);
		expect([...new TextEncoder().encode(await textOf(new Blob([bytes])))]).toEqual([...bytes]);
	});
	it("refuses what's empty, what isn't text, and what's too large", async () => {
		await expect(textOf(new Blob([]))).rejects.toThrow(/is empty/);
		await expect(textOf(new Blob([new Uint8Array([0xff, 0xfe, 0x00])]))).rejects.toThrow(/isn’t text/);
		await expect(textOf(new Blob([new Uint8Array(2 * 1024 * 1024 + 1)]))).rejects.toThrow(/more than 2 MB.*up to 256 KB/);
	});
});
