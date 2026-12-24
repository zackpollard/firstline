import type { Check, Component, Runbook } from '#lib/api/index.ts';
import { glob } from '../glob.ts';

export interface RunbookReach {
	components: Component[];
	/** Names in the runbook that no component has any more. */
	missing: string[];
	/** The checks that its patterns match now. */
	checks: Check[];
}

/** What a runbook is about: the responder gets it for incidents with any of these. */
export function runbookReach(
	runbook: Pick<Runbook, 'components' | 'checks'>,
	components: readonly Component[],
	checks: readonly Check[]
): RunbookReach {
	return {
		components: components.filter((c) => runbook.components.includes(c.slug)),
		missing: runbook.components.filter((slug) => !components.some((c) => c.slug === slug)),
		checks: checks.filter((c) => runbook.checks.some((pattern) => glob(pattern, c.name)))
	};
}

/** Components without a runbook, the critical ones first, to say where one would help most. */
export function uncovered(
	runbooks: readonly (Pick<Runbook, 'components' | 'checks'> & Partial<Pick<Runbook, 'draft' | 'paused'>>)[],
	components: readonly Component[],
	checks: readonly Check[]
): Component[] {
	const covered = new Set(
		runbooks.flatMap((runbook) => {
			if (runbook.draft || runbook.paused) return []; // the responder doesn't get it
			const reach = runbookReach(runbook, components, checks);
			return [...reach.components.map((c) => c.id), ...reach.checks.map((c) => c.componentId)];
		})
	);
	return components.filter((c) => !covered.has(c.id)).toSorted((a, b) => Number(b.critical) - Number(a.critical));
}

/** What a new runbook starts with: the questions that matter at three in the morning. */
export const startingText = `## What it is

Where it runs, what it needs, and what stops working without it.

## If it's down

1. What to look at first.
2. What usually fixes it.

## Leave alone

What must never be restarted or deleted without asking.
`;

/** The first line of text in a runbook, without its Markdown, to recognise it in a list. */
export function excerpt(body: string): string {
	const line = body
		.split('\n')
		.map((text) => text.trim())
		.find((text) => text && !/^(#|```|---|\|)/.test(text));
	const plain = (line ?? '')
		.replace(/^(?:[-*+>]|\d+[.)])\s+/, '')
		.replace(/\[([^\]]*)\]\([^)]*\)/g, '$1')
		.replace(/[*`]+/g, '')
		.replace(/(?<![\p{L}\p{N}])_+|_+(?![\p{L}\p{N}])/gu, '');
	return plain.length > 140 ? `${plain.slice(0, 139).trimEnd()}…` : plain;
}

/** A runbook's text for a page that already has its title as the heading. */
export function withoutTitle(body: string, title: string): string {
	const heading = /^\s*# +(.+?)\s*#*\s*(?:\n|$)/.exec(body);
	return heading?.[1]?.toLowerCase() === title.trim().toLowerCase() ? body.slice(heading[0].length) : body;
}
