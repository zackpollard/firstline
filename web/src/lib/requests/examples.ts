export function examples(text: string) {
	const paths = new Set<string>();
	function visit(value: unknown, path: string[], depth: number) {
		if (depth > 16 || paths.size >= 100) return;
		if (Array.isArray(value)) {
			for (const v of value.slice(0, 20)) visit(v, [...path, '*'], depth + 1);
		} else if (value && typeof value === 'object') {
			for (const [key, v] of Object.entries(value)) if (/^[\w-]+$/.test(key)) visit(v, [...path, key], depth + 1);
		} else if (path.length) paths.add(path.join('.'));
	}
	try {
		visit(JSON.parse(text), [], 0);
		return [...paths];
	} catch {
		return [];
	}
}
