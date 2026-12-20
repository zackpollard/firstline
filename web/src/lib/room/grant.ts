import { escapePattern } from '#lib/needs/collect.ts';

/** How widely one argument of an approved call may vary in later ones. */
export interface ArgumentRule {
	/** The approved value as the server compares it: text as it is, anything else as JSON. */
	value: string;
	/** A pattern that has to match all of the value. */
	pattern: string;
}

export interface Suggestion {
	label: string;
	pattern: string;
}

export const ANYTHING = '.*';

const DIGITS = '[0-9]+';
const DECIMAL = String.raw`[0-9]+(?:\.[0-9]+)?`;

/** One name in a path. Not `.` or `..`, which would lead out of the place it's meant to stay in. */
const NAME = String.raw`(?:[^/.]|\.[^/.]|\.\.[^/])[^/]*`;

/**
 * Useful ways to widen one value, the narrowest first, so that nobody has to know how to write a
 * pattern at night: "exactly 60G", "any number before G", "anything directly in tank/apps/", "anything".
 */
export function suggestions(value: string): Suggestion[] {
	const made: Suggestion[] = [{ label: `Exactly ${value || 'nothing'}`, pattern: escapePattern(value) }];

	const amount = /^(\D{0,12}?)(\d+(?:\.\d+)?)(\D{0,12})$/.exec(value);
	if (amount) {
		const [, before = '', number = '', after = ''] = amount;
		const digits = number.includes('.') ? DECIMAL : DIGITS;
		made.push({
			label: `Any number, written like ${value}`,
			pattern: `${escapePattern(before)}${digits}${escapePattern(after)}`
		});
	}
	const parent = /^(.*\/)[^/]+$/.exec(value)?.[1];
	if (parent && !/:\/\/$/.test(parent)) {
		made.push({ label: `Anything directly in ${parent}`, pattern: `${escapePattern(parent)}${NAME}` });
	}
	made.push({ label: 'Anything at all', pattern: ANYTHING });
	return made;
}

/** What's wrong with a pattern, or undefined when it's fine. The server checks again, with its own rules. */
export function patternProblem({ value, pattern }: ArgumentRule): string | undefined {
	let whole: RegExp;
	try {
		// The server's patterns have no look-around or back-references. Saying so here beats a refusal later.
		if (/\(\?<?[=!]|\\[1-9]/.test(pattern)) return "Look-around and back-references don't work here.";
		new RegExp(pattern);
		whole = new RegExp(`^(?:${pattern})$`, 's');
	} catch {
		return "This isn't a valid pattern.";
	}
	if (!whole.test(value)) return `It has to match the value you're approving, ${value || 'which is empty'}.`;
	return undefined;
}

/** What a pattern lets through, in words: "is exactly 60G", "can be anything", "is any number followed by G". */
export function patternInWords(pattern: string): string {
	if (pattern === ANYTHING) return 'can be anything';
	const exact = literal(pattern);
	if (exact !== undefined) return exact ? `is exactly ${exact}` : 'is empty';
	if (pattern.endsWith(NAME)) {
		const place = literal(pattern.slice(0, -NAME.length));
		if (place) return `is anything directly in ${place}`;
	}
	for (const digits of [DECIMAL, DIGITS]) {
		const [before, after, ...more] = pattern.split(digits).map(literal);
		if (before === undefined || after === undefined || more.length) continue;
		return `is ${before ? `${before} followed by ` : ''}any number${after ? ` followed by ${after}` : ''}`;
	}
	return `matches ${pattern}`;
}

/** The one text that a pattern without any freedom matches, or undefined when it has some. */
function literal(pattern: string): string | undefined {
	const text = pattern.replace(/\\([\\^$.*+?()[\]{}|])/g, '$1');
	return escapePattern(text) === pattern ? text : undefined;
}
