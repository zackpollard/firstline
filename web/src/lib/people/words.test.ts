import { describe, expect, it } from 'vitest';
import { auditAction, auditDetails, nameless } from './audit.ts';
import { channelConfig, reach, startValues } from './channels.ts';
import { deviceName } from './devices.ts';
import { isHost, toolArgs, toolFields } from './tool-fields.ts';

describe('a browser', () => {
	it.each([
		['Mozilla/5.0 (X11; Linux x86_64; rv:148.0) Gecko/20100101 Firefox/148.0', 'Firefox on Linux'],
		['Mozilla/5.0 (iPhone; CPU iPhone OS 20_2 like Mac OS X) AppleWebKit/605.1.15 Version/20.2 Safari/604.1', 'Safari on iPhone'],
		['Mozilla/5.0 (Windows NT 10.0) AppleWebKit/537.36 Chrome/143.0.0.0 Safari/537.36 Edg/143.0', 'Edge on Windows'],
		['curl/8.11', 'curl/8.11'],
		['', 'An unknown browser']
	])('%s', (agent, name) => expect(deviceName(agent)).toBe(name));
});

describe('the audit log', () => {
	it('puts actions in words, and spells out ones it doesn’t know', () => {
		const said = (action: string, objectKind = '', objectId = '', objectName = '') => {
			const { before, name = '', after = '' } = auditAction({ action, objectKind, objectId, objectName });
			return before + name + after;
		};
		expect(said('settings.statusPage', 'settings', 'statusPage', 'statusPage')).toBe('changed the status page settings');
		expect(said('user.delete', 'user', 'usr_1', 'Linus')).toBe('deleted the account of Linus');
		expect(said('runner_token.withdraw', 'runner_token', 'rtk_1', 'web-1')).toBe('withdrew the enrolment command for web-1');
		expect(said('rota.put', 'rota', 'rot_1', 'Primary')).toBe('saved the rota Primary');
		expect(said('rota.put', 'rota', 'rot_1')).toBe('saved the rota');
		expect(said('component.override', 'component', 'cmp_1', 'Photos')).toBe('set the status of Photos by hand');
		expect(said('user.update', 'user', 'usr_1')).toBe('changed the account of someone who left');
		const self = { kind: 'user' as const, id: 'usr_1' };
		const own = { action: 'user.password', objectKind: 'user', objectId: 'usr_1', objectName: 'Grace', actor: self };
		expect(auditAction(own)).toEqual({ before: 'changed their password' });
		expect(said('secret.use', 'secret', 'queue', 'queue')).toBe('read the secret queue for a request or a script');
		expect(said('secret.once', 'secret', 'queue', 'queue')).toBe('allowed one run of a script to get the secret queue');
		expect(said('store.search', 'store', 'keys', 'keys')).toBe('searched the names of the keys in the secret store keys');
		expect(said('request.try', 'request', 'try_1', 'queue-length')).toBe('tried the request queue-length');
		expect(said('monitor.try', 'monitor', 'try_1', '')).toBe('tried an app report before it was saved');
		expect(said('monitor.try', 'monitor', 'try_1', 'Library')).toBe('tried Library before it was saved');
		expect(said('store.test', 'store', 'keys', 'keys')).toBe('tested the login of the secret store keys');
		expect(said('requests.put', 'settings', 'namedRequests', 'Named requests')).toMatch(/^changed the requests.*stores$/);
		expect(said('plugins.unlock', 'settings', 'pluginsWithoutLock', 'Plugins')).toBe(
			"let plugins' code run without the lock around its process"
		);
		expect(said('plugin.look', 'plugin', 'acme', 'acme')).toBe('tried a file with code for the plugin acme');
		expect(said('approval.signed', 'toolcall', 'tc_1', 'docker_restart')).toBe('approved docker_restart with their passkey');
		expect(said('passkey.confirm', 'passkey', 'pky_1', 'Phone')).toBe('confirmed with the passkey Phone');
		expect(auditAction({ ...own, action: 'passkey.approvals' })).toEqual({
			before: 'changed whether approving takes their passkey'
		});
		expect(said('new_thing.poke', 'new_thing', 'x')).toBe('new thing: poke');
	});

	it('gives the ID of what has no name, unless the sentence says which one it was', () => {
		const entry = { objectKind: 'subscription', objectId: 'sub_1', objectName: '' };
		expect(nameless(entry)).toBe('sub_1');
		expect(nameless({ ...entry, objectName: 'Primary' })).toBe('');
		expect(nameless({ ...entry, objectKind: 'session' })).toBe('');
		expect(auditDetails({ scope: 'read', days: 60 })).toEqual([
			['scope', 'read'],
			['days', '60']
		]);
		// The rest is for checking the signature, and as long as a page.
		expect(auditDetails({ passkey: 'Phone', statement: '{}', authData: 'c2F5', signature: 'c2F5' })).toEqual([
			['passkey', 'Phone']
		]);
	});
});

describe('channels', () => {
	const kind = {
		fields: [
			{ name: 'server', label: 'Server', type: 'url' as const, required: false, default: 'https://ntfy.sh' },
			{ name: 'topic', label: 'Topic', type: 'text' as const, required: true },
			{ name: 'token', label: 'Token', type: 'secret' as const, required: false }
		]
	};

	it('start with the defaults, and send only what was filled in or is required', () => {
		expect(startValues(kind)).toEqual({ server: 'https://ntfy.sh', topic: '', token: '' });
		expect(channelConfig(kind, { server: ' ', topic: ' alerts ', token: '' })).toEqual({ topic: 'alerts' });
		expect(channelConfig(kind, {})).toEqual({ topic: '' });
	});

	it('say whether someone can be reached', () => {
		const channel = { kind: 'ntfy', enabled: true, urgentOnly: false, lastError: '' } as Parameters<typeof reach>[0][number];
		expect(reach([])).toBe('none');
		expect(reach([{ ...channel, enabled: false }])).toBe('none');
		expect(reach([{ ...channel, lastError: '403' }])).toBe('failing');
		expect(reach([{ ...channel, kind: 'gone' as never }])).toBe('failing');
		expect(reach([{ ...channel, urgentOnly: true }])).toBe('urgent-only');
		expect(reach([{ ...channel, urgentOnly: true }, channel])).toBe('ok');
	});
});

describe('the arguments of a tool', () => {
	const schema = {
		type: 'object',
		required: ['container', 'reason'],
		properties: {
			container: { type: 'string', description: 'Name' },
			lines: { type: 'integer' },
			follow: { type: 'boolean' },
			runner: { type: 'string', enum: ['atlas', 'juno'] },
			labels: { type: 'object' },
			reason: { type: 'string' }
		}
	};

	it('become fields, without the ones Firstline adds for itself', () => {
		expect(toolFields(schema).map((f) => [f.name, f.type, f.required])).toEqual([
			['container', 'text', true],
			['lines', 'number', false],
			['follow', 'boolean', false],
			['runner', 'choice', false],
			['labels', 'json', false]
		]);
		expect(toolFields(undefined)).toEqual([]);
	});

	it('keep the tool’s own when Firstline’s has a prefix, and the types of choices', () => {
		const own = {
			required: ['reason', 'force'],
			properties: {
				reason: { type: 'string' },
				firstline_reason: { type: 'string' },
				runner: { type: 'string' },
				firstline_runner: { type: 'string', enum: ['atlas'] },
				level: { enum: [1, 2] },
				force: { type: 'boolean' }
			}
		};
		const fields = toolFields(own);
		expect(fields.map((f) => f.name)).toEqual(['reason', 'runner', 'firstline_runner', 'level', 'force']);
		expect(fields.filter((f) => isHost(f, fields)).map((f) => f.name)).toEqual(['firstline_runner']);
		expect(toolArgs(fields, { reason: 'x', level: '2' })).toEqual({ reason: 'x', level: 2, force: false });
	});

	it('are sent with their types, without the empty ones', () => {
		const typed = { container: 'db', lines: '20', runner: '', labels: '{"a":1}' };
		expect(toolArgs(toolFields(schema), typed)).toEqual({ container: 'db', lines: 20, labels: { a: 1 } });
	});
});
