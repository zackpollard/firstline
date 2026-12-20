import { describe, expect, it } from 'vitest';
import type { ToolSpec } from '#lib/api/index.ts';
import { addedArguments, emptyValues, fieldsOf, hostsFor, needsReason, toArguments } from './toolform.ts';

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
		expect(toArguments(fields, { ...emptyValues(fields), text: 'x' }).args).toEqual({ text: 'x' });
	});

	it('points at what has to change', () => {
		expect(toArguments(fields, { text: '', number: 'many', on: false, list: '', json: '{' }).problems).toEqual({
			text: 'Fill this in.',
			number: 'Enter a number.',
			json: 'This has to be JSON.'
		});
	});
});

it('offers the hosts that the schema lists', () => {
	expect(hostsFor(logs)).toEqual(['atlas']);
	expect(hostsFor(spec({}, [], 'storage__list'))).toBeUndefined();
	expect(hostsFor(spec({ runner: {} }, [], 'script_x'))).toEqual([]);
	const own = { runner: { type: 'string' }, firstline_runner: { enum: ['juno'] } };
	expect(hostsFor(spec(own, [], 'script_x'))).toEqual(['juno']);
});
