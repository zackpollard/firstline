import { visible } from '#lib/format.ts';

export interface Line {
	number?: number;
	sign: string;
	text: string;
}

// A backslash that would read as an escape is one itself, so no text looks like a character it isn't.
export function reveal(text: string) {
	return visible(text.replace(/\\(?=u\{[0-9a-f]+\})/gi, '\\u{5c}')).replace(
		/[\t\p{Default_Ignorable_Code_Point}\p{Zs}]/gu,
		(c) => (c === ' ' ? c : `\\u{${c.codePointAt(0)!.toString(16)}}`)
	);
}

// Only interpret headers at file boundaries. A removal can itself start with "---".
export function readDiff(patch: string) {
	const files: { path: string; rows: (Line | Line[])[] }[] = [];
	let rows: (Line | Line[])[] = [];
	let context: Line[] = [];
	let before = 0,
		after = 0;
	function flush() {
		if (context.length > 6) rows.push(...context.slice(0, 2), context.slice(2, -2), ...context.slice(-2));
		else rows.push(...context);
		context = [];
	}
	const lines = patch.replace(/\n$/, '').split('\n');
	for (let i = 0; i < lines.length; i++) {
		const raw = lines[i]!;
		const header = /^diff --git a\/(\S+) b\/\1$/.exec(raw);
		const hunk = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(raw);
		if (header && lines[i + 1] === '--- a/' + header[1] && lines[i + 2] === '+++ b/' + header[1]) {
			flush();
			rows = [];
			files.push({ path: reveal(header[1]!), rows });
			i += 2;
		} else if (!files.length) return undefined;
		else if (hunk) {
			flush();
			before = Number(hunk[1]);
			after = Number(hunk[2]);
			rows.push({ sign: '', text: `From line ${after}${reveal(raw.slice(hunk[0].length))}` });
		} else if (raw.startsWith(' ')) {
			before++;
			context.push({ number: after++, sign: ' ', text: reveal(raw.slice(1)) });
		} else {
			flush();
			const sign = raw[0];
			if (sign === '-' || sign === '+')
				rows.push({ number: sign === '-' ? before++ : after++, sign, text: reveal(raw.slice(1)) });
			else rows.push({ sign: '', text: reveal(raw) });
		}
	}
	flush();
	return { files, hidden: reveal(patch) !== patch };
}
