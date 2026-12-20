import { ApiError, type ToolCall } from '#lib/api/index.ts';
import { word, type Word } from '#lib/words.ts';

/**
 * The server's own sentences in the output of a call that failed. The API has no field for this, and what a
 * tool prints is in the same place, so a tool can say these things too.
 *
 * The warning is at the end, which the room leaves out when the error before it is long. How that message
 * begins is always there.
 */
const NEVER_RAN = /^It didn't run\./;
const MAY_HAVE_RUN = /It may have run, so check before repeating it\.$|^The call didn't complete: /;

type Call = Pick<ToolCall, 'status' | 'output' | 'class' | 'decidedAt'>;

/** What the output says about whether a failed call ran at all. Undefined when it says nothing about that. */
export function claimed(call: Call): 'never ran' | 'may have run' | undefined {
	if (call.status !== 'failed') return undefined;
	const said = call.output.trim();
	return MAY_HAVE_RUN.test(said) ? 'may have run' : NEVER_RAN.test(said) ? 'never ran' : undefined;
}

const changesNothing = (call: Call) => call.class === 'read';
const approvedAndDropped = (call: Call) => call.status === 'cancelled' && call.decidedAt !== null;

/**
 * How a call ended, in words. It's the word for its status, except where "Failed" leaves out what someone
 * has to know before they run it again: that it may have run. That it never ran is only what its output
 * says, so it stays "Failed", with those words kept apart in the sentence under it.
 */
export function ending(call: Call): Word {
	const usual = word('callStatus', call.status);
	const claim = claimed(call);
	if (claim === 'may have run')
		return {
			...{ label: 'May have run', tone: 'warn', shape: 'unknown' },
			means: 'Its answer got lost. Check what it did before anyone runs it again.'
		};
	if (claim === 'never ran') return { ...usual, means: 'Its output says that it never ran.' };
	if (approvedAndDropped(call))
		return { ...usual, label: 'Approved, but not run', means: 'Something changed after it was approved, so it was left alone.' };
	return usual;
}

/** One sentence under a call that didn't go as asked, with what to do about it. The output has the details. */
export function aftermath(call: Call): string | undefined {
	if (approvedAndDropped(call)) return call.output.trim().split('\n')[0] || undefined;
	switch (claimed(call)) {
		case 'may have run':
			return 'Nobody heard how it ended. Check what it did before anyone runs it again.';
		case 'never ran':
			return changesNothing(call)
				? 'Its output says that it never ran.'
				: 'Its output says that it never ran. Make sure of that before anyone runs it again.';
		default:
			return undefined;
	}
}

/**
 * Whether a tool may have run although asking for it failed. Firstline turns a call down before anything
 * runs, with a status in the 400s. Any other failure can come after it started: the connection broke, a
 * proxy gave up, or the result couldn't be read back.
 */
export const mayHaveRun = (error: unknown): boolean =>
	!(error instanceof ApiError) || error.status < 400 || error.status === 408 || error.status >= 500;
