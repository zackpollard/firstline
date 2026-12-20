/**
 * Patterns the way the server reads them (domain.Glob), for check rules and runbooks alike: `*` is anything, `?` one character, `[a-c]`
 * one of several, `\` takes the next character as it is. Case doesn't matter and the whole name has to match.
 */
export function glob(pattern: string, value: string): boolean {
	return compile(pattern)?.test(value.toLowerCase()) ?? false;
}

/** Whether the server could read the pattern. One it can't read matches nothing. */
export function isGlob(pattern: string): boolean {
	return compile(pattern) !== undefined;
}

const compiled = new Map<string, RegExp | undefined>();

function compile(pattern: string): RegExp | undefined {
	if (!compiled.has(pattern)) {
		if (compiled.size > 500) compiled.clear();
		compiled.set(pattern, translate([...pattern.toLowerCase()]));
	}
	return compiled.get(pattern);
}

function translate(chars: string[]): RegExp | undefined {
	let out = '';
	for (let i = 0; i < chars.length; i++) {
		const char = chars[i]!;
		if (char === '*') out += '.*';
		else if (char === '?') out += '.';
		else if (char === '[') {
			const found = oneOf(chars, i + 1);
			if (!found) return undefined;
			out += found.expression;
			i = found.end;
		} else if (char === '\\') {
			const next = chars[++i];
			if (next === undefined) return undefined;
			out += literal(next);
		} else out += literal(char);
	}
	return new RegExp(`^${out}$`, 'su');
}

/** The part after `[`, up to and including `]`. */
function oneOf(chars: string[], from: number): { expression: string; end: number } | undefined {
	let i = from;
	const not = chars[i] === '^';
	if (not) i++;
	let ranges = '';
	let count = 0;
	const member = () => {
		let char = chars[i++];
		if (char === '-' || char === ']') return undefined;
		if (char === '\\') char = chars[i++];
		return char;
	};
	while (chars[i] !== ']' || !count) {
		const low = member();
		let high = low;
		if (chars[i] === '-') {
			i++;
			high = member();
		}
		if (low === undefined || high === undefined) return undefined;
		count++;
		// A range that's the wrong way round matches nothing. JavaScript would refuse it.
		if (low <= high) ranges += `${point(low)}-${point(high)}`;
	}
	if (!ranges) return { expression: not ? '.' : '(?!)', end: i };
	return { expression: `[${not ? '^' : ''}${ranges}]`, end: i };
}

const point = (char: string) => `\\u{${char.codePointAt(0)!.toString(16)}}`;
const literal = (char: string) => (/[\^$\\.*+?()[\]{}|/]/.test(char) ? `\\${char}` : char);
