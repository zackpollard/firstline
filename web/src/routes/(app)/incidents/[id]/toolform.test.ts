import { describe, expect, it } from 'vitest';
import type { ToolSpec } from '#lib/api/index.ts';
import { addedArguments, fieldsOf, hostsFor, needsReason, onHost, toArguments } from './toolform.ts';

const spec = (properties: object, required: string[] = [], name = 'docker_logs') =>
	({ name, class: 'read', description: '', schema: { type: 'object', properties, required } }) as ToolSpec;

const logs = spec(
	{
		lines: { type: 'integer' },
		container: { type: 'string', description: 'Name' },
		runner: { type: 'string', enum: ['atlas'] },
		incident: { type: 'integer' }
	},
	['container', 'runner', 'incident']
);

it("asks for the tool's own arguments, with the required ones first", () => {
	expect(fieldsOf(logs).map((f) => [f.name, f.type, f.required])).toEqual([
		['container', 'text', true],
		['lines', 'number', false]
	]);
});

it("keeps a tool's own argument apart from an added one of the same name", () => {
	const own = {
		runner: { type: 'string' },
		reason: { type: 'string' },
		incident: { type: 'string' },
		firstline_incident: { type: 'integer' }
	};
	expect(fieldsOf(spec(own, [], 'races__list')).map((f) => f.name)).toEqual(['runner', 'reason', 'incident']);
	const clash = { ...spec({ reason: {}, firstline_reason: {}, firstline_runner: {}, runner: {} }), class: 'operate' as const };
	expect(addedArguments(clash)).toEqual({ runner: 'firstline_runner', reason: 'firstline_reason', incident: 'incident' });
	expect(fieldsOf(clash).map((f) => f.name)).toEqual(['reason', 'runner']);
});

it('asks for a reason only where the schema does', () => {
	const restart = (required: string[]) =>
		({ ...spec({ container: { type: 'string' }, reason: { type: 'string' } }, required), class: 'operate' }) as ToolSpec;
	expect(needsReason(restart(['container', 'reason']))).toBe(true);
	expect(needsReason(restart(['container']))).toBe(false);
	expect(needsReason(logs)).toBe(false);
});

it('has room for a reason where the server added one to a tool that reads', () => {
	const own = { path: { type: 'string' } };
	const added = { runner: { enum: ['atlas'] }, reason: { type: 'string' }, incident: { type: 'integer' } };
	const listed = spec({ ...own, ...added }, ['path', 'runner'], 'read_file');
	for (const there of [listed, onHost(listed, spec(own, ['path'], 'read_file'))]) {
		expect(addedArguments(there).reason).toBe('reason');
		expect(needsReason(there)).toBe(false);
		expect(fieldsOf(there).map((f) => f.name)).toEqual(['path']);
	}
	// Nobody can be asked for the rest with any of these, so it's their own.
	for (const name of ['script_note', 'request_note', 'storage__note']) {
		const its = spec({ reason: { type: 'string' }, incident: { type: 'integer' } }, ['reason'], name);
		expect(addedArguments(its).reason).toBeUndefined();
		expect(fieldsOf(its).map((f) => f.name)).toEqual(['reason']);
	}
});

it('turns the Kubernetes tools into fields, with a checkbox for the previous logs', () => {
	const pods = spec(
		{
			...{ namespace: { type: 'string' }, pod: { type: 'string' }, previous: { type: 'boolean' }, tail: { type: 'integer' } },
			kind: { type: 'string', enum: ['deployments', 'statefulsets'] }
		},
		['pod', 'namespace'],
		'kube_logs'
	);
	expect(fieldsOf(pods).map((f) => [f.name, f.type, f.required])).toEqual([
		['namespace', 'text', true],
		['pod', 'text', true],
		['previous', 'boolean', false],
		['tail', 'number', false],
		['kind', 'choice', false]
	]);
});

it('copes with schemas it has never seen', () => {
	const odd = spec({ a: { enum: ['x', 'y'] }, b: { type: 'array', items: { type: 'string' } }, c: { type: 'object' }, d: true });
	expect(fieldsOf(odd).map((f) => f.type)).toEqual(['choice', 'list', 'json', 'json']);
	expect(fieldsOf({ ...odd, schema: null })).toEqual([]);
});

describe('toArguments', () => {
	const fields = fieldsOf(
		spec(
			{
				text: { type: 'string' },
				number: { type: 'number' },
				on: { type: 'boolean' },
				list: { type: 'array', items: { type: 'string' } },
				json: { type: 'object' }
			},
			['text']
		)
	);

	it('gives every value its own type, and leaves out what was left empty', () => {
		expect(toArguments(fields, { text: ' as typed ', number: '20', on: true, list: 'a\n\n b ', json: '{"x":1}' })).toEqual({
			args: { text: ' as typed ', number: 20, on: true, list: ['a', 'b'], json: { x: 1 } },
			problems: {}
		});
		expect(toArguments(fields, { text: 'x' }).args).toEqual({ text: 'x' });
		expect(toArguments(fieldsOf(spec({ constructor: { type: 'string' } })), {}).args).toEqual({});
	});

	it('points at what has to change', () => {
		expect(toArguments(fields, { text: '', number: 'many', on: false, list: '', json: '{' }).problems).toEqual({
			text: 'Fill this in.',
			number: 'Enter a number.',
			json: 'This has to be JSON.'
		});
	});

	it('sends exactly what a script lists, even when that is nothing or has spaces around it', () => {
		const script = fieldsOf(
			spec(
				{
					mode: { type: 'string', enum: ['', ' x ', 'x'] },
					scope: { type: 'string', enum: ['', 'all'], default: 'all' },
					label: { type: 'string', default: 'nightly' }
				},
				['mode'],
				'script_copy'
			)
		);
		expect(toArguments(script, {})).toEqual({
			args: { scope: 'all', label: 'nightly' },
			problems: { mode: 'Fill this in.' }
		});
		expect(toArguments(script, { mode: ' x ', scope: '', label: '' })).toEqual({
			args: { mode: ' x ', scope: '', label: '' },
			problems: {}
		});
		expect(toArguments(script, { mode: '', scope: null }).args).toEqual({ mode: '', label: 'nightly' });
	});
});

it('offers the hosts that the schema lists', () => {
	expect(hostsFor(logs)).toEqual(['atlas']);
	for (const name of ['storage__list', 'request_restart', 'repo_read', 'read_web_page'])
		expect(hostsFor(spec({ incident: {} }, [], name))).toBeUndefined();
	expect(hostsFor(spec({ runner: { enum: [] } }))).toEqual([]);
	expect(hostsFor(spec({ runner: {} }, [], 'script_x'))).toEqual([]);
	const own = { runner: { type: 'string' }, firstline_runner: { enum: ['juno'] } };
	expect(hostsFor(spec(own, [], 'script_x'))).toEqual(['juno']);
});

it('describes a script as the chosen host has it', () => {
	const listed = {
		...spec(
			{
				...{ scope: { type: 'string' }, archive: { type: 'string' }, runner: { type: 'string' } },
				...{ firstline_runner: { enum: ['atlas', 'juno'] }, reason: { type: 'string' }, incident: { type: 'integer' } }
			},
			['firstline_runner', 'reason', 'incident'],
			'script_backup'
		),
		class: 'operate' as const
	};
	const own = {
		...spec({ archive: { type: 'string' }, runner: { type: 'string' } }, ['archive'], 'script_backup'),
		description: 'Send it away'
	};
	const there = onHost(listed, own);
	expect(there.description).toBe('Send it away');
	expect(fieldsOf(there).map((f) => [f.name, f.required])).toEqual([
		['archive', true],
		['runner', false]
	]);
	expect(hostsFor(there)).toEqual(['atlas', 'juno']);
	expect(needsReason(there)).toBe(false); // it only reads there
	expect(needsReason(onHost(listed, { ...own, class: 'write' }))).toBe(true);
	expect(onHost(listed, undefined)).toBe(listed);
});
