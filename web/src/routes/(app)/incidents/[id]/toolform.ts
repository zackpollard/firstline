import type { ToolSpec } from '#lib/api/index.ts';

/** One argument of a tool, as a field in a form. */
export interface ToolField {
	name: string;
	help: string;
	required: boolean;
	type: 'text' | 'number' | 'boolean' | 'choice' | 'list' | 'json';
	choices: string[];
}

/** What a person typed: text for most fields, and true or false for switches. */
export type ToolValues = Record<string, string | boolean>;

/**
 * What the arguments are called that Firstline adds to a tool's own: where it runs, why, and for which
 * incident. The form asks for them in its own way. A tool's own argument of the same name keeps it, and
 * the added one gets a prefix.
 */
export function addedArguments(tool: ToolSpec): { runner?: string; reason?: string; incident: string } {
	const { properties } = read(tool.schema);
	const called = (name: string) => (`firstline_${name}` in properties ? `firstline_${name}` : name);
	const onServer = tool.name.includes('__') && !tool.name.startsWith('script_');
	const acts = tool.class !== 'read' && tool.class !== 'platform';
	return {
		...(!onServer && { runner: called('runner') }),
		...(acts && { reason: called('reason') }),
		incident: called('incident')
	};
}

/** Whether the tool's schema insists on a reason. */
export function needsReason(tool: ToolSpec): boolean {
	const { reason } = addedArguments(tool);
	return reason !== undefined && read(tool.schema).required.includes(reason);
}

/** The fields for a tool's own arguments, required ones first. */
export function fieldsOf(tool: ToolSpec): ToolField[] {
	const { properties, required } = read(tool.schema);
	const added = Object.values(addedArguments(tool));
	return Object.entries(properties)
		.filter(([name]) => !added.includes(name))
		.map(([name, schema]) => ({
			name,
			help: typeof schema['description'] === 'string' ? schema['description'] : '',
			required: required.includes(name),
			...typeOf(schema)
		}))
		.sort((a, b) => Number(b.required) - Number(a.required));
}

/** The names of the connected hosts that offer a tool, which its schema lists. Undefined when it doesn't run on one. */
export function hostsFor(tool: ToolSpec): string[] | undefined {
	const { runner } = addedArguments(tool);
	if (!runner) return undefined;
	const names = read(tool.schema).properties[runner]?.['enum'];
	return Array.isArray(names) ? names.filter((name) => typeof name === 'string') : [];
}

export const emptyValues = (fields: readonly ToolField[]): ToolValues =>
	Object.fromEntries(fields.map((f) => [f.name, f.type === 'boolean' ? false : '']));

/** Turns what was typed into arguments. What's left empty is left out, and the server says if that's wrong. */
export function toArguments(
	fields: readonly ToolField[],
	values: ToolValues
): { args: Record<string, unknown>; problems: Record<string, string> } {
	const args: Record<string, unknown> = {};
	const problems: Record<string, string> = {};
	for (const field of fields) {
		const value = values[field.name] ?? '';
		if (typeof value === 'boolean') {
			if (value || field.required) args[field.name] = value;
			continue;
		}
		const typed = field.type === 'text' ? value : value.trim();
		if (typed === '') {
			if (field.required) problems[field.name] = 'Fill this in.';
			continue;
		}
		switch (field.type) {
			case 'number':
				if (Number.isFinite(Number(typed))) args[field.name] = Number(typed);
				else problems[field.name] = 'Enter a number.';
				break;
			case 'list':
				args[field.name] = typed.split('\n').flatMap((line) => line.trim() || []);
				break;
			case 'json':
				try {
					args[field.name] = JSON.parse(typed);
				} catch {
					problems[field.name] = 'This has to be JSON.';
				}
				break;
			default:
				args[field.name] = typed;
		}
	}
	return { args, problems };
}

type Schema = Record<string, unknown>;

function read(schema: unknown): { properties: Record<string, Schema>; required: string[] } {
	const it = isObject(schema) ? schema : {};
	const properties = isObject(it['properties']) ? it['properties'] : {};
	return {
		properties: Object.fromEntries(Object.entries(properties).map(([name, value]) => [name, isObject(value) ? value : {}])),
		required: Array.isArray(it['required']) ? it['required'].filter((name) => typeof name === 'string') : []
	};
}

function typeOf(schema: Schema): Pick<ToolField, 'type' | 'choices'> {
	const choices = schema['enum'];
	if (Array.isArray(choices) && choices.every((c) => typeof c === 'string')) return { type: 'choice', choices };
	switch (schema['type']) {
		case 'string':
			return { type: 'text', choices: [] };
		case 'integer':
		case 'number':
			return { type: 'number', choices: [] };
		case 'boolean':
			return { type: 'boolean', choices: [] };
		case 'array':
			if (isObject(schema['items']) && schema['items']['type'] === 'string') return { type: 'list', choices: [] };
	}
	return { type: 'json', choices: [] };
}

const isObject = (value: unknown): value is Schema => typeof value === 'object' && value !== null && !Array.isArray(value);
