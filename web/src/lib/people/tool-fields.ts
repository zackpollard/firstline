/** One argument of a tool, as a form field. */
export interface ToolField {
	name: string;
	help: string;
	required: boolean;
	type: 'text' | 'number' | 'boolean' | 'choice' | 'json';
	/** What can be chosen, with the types the tool wants. */
	options: unknown[];
}

interface Property {
	type?: unknown;
	description?: string;
	enum?: unknown[];
}

/**
 * Whether Firstline added an argument to the tool, going by the name. When the tool has one of that name
 * itself, the added one has a prefix. The incident is chosen apart, and a reason decides nothing.
 */
function added(name: string, properties: object): boolean {
	if (name === 'firstline_reason' || name === 'firstline_incident') return true;
	return (name === 'reason' || name === 'incident') && !(`firstline_${name}` in properties);
}

/** The argument that says which host to use, whatever it's called. */
export const isHost = (field: ToolField, fields: readonly ToolField[]) =>
	field.name === 'firstline_runner' || (field.name === 'runner' && !fields.some((f) => f.name === 'firstline_runner'));

/** A tool's arguments from its JSON schema. What it can't make a simple field of is typed as JSON. */
export function toolFields(schema: unknown): ToolField[] {
	const { properties, required } = (schema ?? {}) as { properties?: Record<string, Property>; required?: string[] };
	return Object.entries(properties ?? {}).flatMap(([name, it]) => {
		if (added(name, properties!)) return [];
		const options = it.enum ?? [];
		const type = options.length
			? 'choice'
			: it.type === 'string'
				? 'text'
				: it.type === 'integer' || it.type === 'number'
					? 'number'
					: it.type === 'boolean'
						? 'boolean'
						: 'json';
		return [{ name, help: it.description ?? '', required: !!required?.includes(name), type, options }];
	});
}

/** The arguments to send for what was typed. Empty ones are left out; JSON that can't be read is named in the error. */
export function toolArgs(fields: readonly ToolField[], typed: Record<string, string | boolean>): Record<string, unknown> {
	const args: Record<string, unknown> = {};
	for (const field of fields) {
		const value = typed[field.name];
		if (field.type === 'boolean' && field.required) args[field.name] = value === true;
		else if (value === undefined || value === '') continue;
		else if (field.type === 'choice') args[field.name] = field.options.find((option) => String(option) === value);
		else if (field.type === 'number') args[field.name] = Number(value);
		else if (field.type === 'json') args[field.name] = JSON.parse(String(value));
		else args[field.name] = value;
	}
	return args;
}
