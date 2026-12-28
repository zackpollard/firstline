/**
 * The parts of a rule's pattern that can differ from call to call, as internal/policy/blanks.go has them. Only
 * the server turns text with blanks into a pattern to save. Here it goes the other way, so that people read
 * `zpool status {name}` where a rule has the expression. A test holds both to the same examples.
 */
export const blanks = [
	{ name: '{name}', pattern: '[A-Za-z0-9_][A-Za-z0-9_.:@+-]*' },
	{ name: '{number}', pattern: '[0-9]+' },
	{ name: '{path}', pattern: '(?:/[A-Za-z0-9_][A-Za-z0-9_.:@+-]*)+' }
] as const;

const anyBlank = /(\{(?:name|number|path)\})/;
const quote = (text: string) => text.replace(/[\\.+*?()|[\]{}^$]/g, '\\$&');

/** Text with its blanks set apart, for showing them: `zpool status `, `{name}`. */
export const pieces = (template: string): { text: string; blank: boolean }[] =>
	template.split(anyBlank).flatMap((text, i) => (text ? [{ text, blank: i % 2 === 1 }] : []));

const compile = (template: string) =>
	pieces(template)
		.map(({ text, blank }) => (blank ? blanks.find((b) => b.name === text)!.pattern : quote(text)))
		.join('');

const compileAll = (values: readonly string[]) =>
	values.length === 1 ? compile(values[0]!) : `(?:${values.map(compile).join('|')})`;

/**
 * The values a pattern was made from, with blanks in them. Undefined for one that a person wrote in another way:
 * it only answers if the values give exactly this pattern again, so what people read is always the rule itself.
 */
export function templates(pattern: string): string[] | undefined {
	if (!pattern) return undefined;
	let parts = [pattern];
	if (pattern.startsWith('(?:') && pattern.endsWith(')')) {
		// A bar with a backslash before it stands for itself.
		const several = pattern
			.slice(3, -1)
			.replaceAll('\\|', '\0')
			.split('|')
			.map((part) => part.replaceAll('\0', '\\|'));
		if (several.length > 1) parts = several;
	}
	const values = parts.map(template);
	return values.every(Boolean) && compileAll(values) === pattern ? values : undefined;
}

function template(pattern: string): string {
	let text = '';
	let rest = pattern;
	while (rest) {
		const known = blanks.find((b) => rest.startsWith(b.pattern));
		if (known) {
			text += known.name;
			rest = rest.slice(known.pattern.length);
			continue;
		}
		if (rest.startsWith('\\') && rest.length > 1) rest = rest.slice(1);
		text += rest[0]!;
		rest = rest.slice(1);
	}
	return text;
}
