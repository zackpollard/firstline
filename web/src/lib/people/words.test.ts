import { describe, expect, it } from 'vitest';
import { auditAction, auditDetails, nameInData } from './audit.ts';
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
		const said = (action: string, objectKind = '', objectId = '', name?: string) => {
			const { before, name: called = '', after = '' } = auditAction({ action, objectKind, objectId }, name);
			return before + called + after;
		};
		expect(said('settings.statusPage', 'settings', 'statusPage')).toBe('changed the status page settings');
		expect(said('rota.put', 'rota', 'rot_1', 'Primary')).toBe('saved the rota Primary');
		expect(said('rota.put', 'rota', 'rot_1')).toBe('saved the rota');
		expect(said('component.override', 'component', 'cmp_1', 'Photos')).toBe('set the status of Photos by hand');
		expect(said('user.update', 'user', 'usr_1')).toBe('changed the account of someone who left');
		const self = { kind: 'user' as const, id: 'usr_1' };
		expect(auditAction({ action: 'user.password', objectKind: 'user', objectId: 'usr_1', actor: self }, 'Priya')).toEqual({
			before: 'changed their password'
		});
		expect(said('new_thing.poke', 'new_thing', 'x')).toBe('new thing: poke');
	});

	it('keeps names apart from the other details', () => {
		expect(nameInData({ name: 'lyra', ttl: 60 })).toBe('lyra');
		expect(nameInData(null)).toBeUndefined();
		expect(auditDetails({ name: 'lyra', ttl: 60 })).toEqual([['ttl', '60']]);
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
		const channel = { enabled: true, urgentOnly: false, lastError: '' } as Parameters<typeof reach>[0][number];
		expect(reach([])).toBe('none');
		expect(reach([{ ...channel, enabled: false }])).toBe('none');
		expect(reach([{ ...channel, lastError: '403' }])).toBe('failing');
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
