import { ApiError, type ToolCall } from '#lib/api/index.ts';
import { word, type Word } from '#lib/words.ts';

type Call = Pick<ToolCall, 'status' | 'ran' | 'output' | 'class' | 'decidedAt'>;

const approvedAndDropped = (call: Call) => call.status === 'cancelled' && call.decidedAt !== null;

/**
 * How a call ended, in words. It's the word for its status, except where that leaves out what someone has to know
 * before they run it again: whether it ran at all. `ran` says so. Only Firstline sets it, while the output is the
 * tool's, which can print anything.
 */
export function ending(call: Call): Word {
	const usual = word('callStatus', call.status);
	if (call.status === 'failed' && call.ran === 'unknown')
		return {
			...{ label: 'May have run', tone: 'warn', shape: 'unknown' },
			means: 'Its answer got lost, so nobody knows how it ended.'
		};
	if (call.status === 'failed' && call.ran === 'no')
		return {
			label: "Didn't run",
			tone: 'warn',
			shape: 'stop',
			means: 'It never got to the host or tool server, so nothing changed.'
		};
	if (approvedAndDropped(call))
		return { ...usual, label: 'Approved, but not run', means: 'Something changed after it was approved, so it was left alone.' };
	return usual;
}

/** One sentence under a call that didn't go as asked, with what to do about it. The output has the details. */
export function aftermath(call: Call): string | undefined {
	// When nothing ran, the output is Firstline's own reason. It starts with what the label says already.
	const reason = () =>
		call.output
			.trim()
			.split('\n')[0]!
			.replace(/^It didn't run\.\s*/, '');
	if (call.status === 'cancelled') return reason() || undefined;
	if (call.status !== 'failed') return undefined;
	if (call.ran === 'no') return reason() || 'It never got there, so nothing changed.';
	if (call.ran === 'yes') return undefined;
	return call.class === 'read'
		? "Nobody heard what it found. It only looks, so it's safe to run again."
		: 'Nobody heard how it ended. Check what it did before anyone runs it again.';
}

/** Whether the output is the tool's. When nothing ran it's Firstline's own reason, which `aftermath` gives. */
export const spoke = (call: Pick<ToolCall, 'ran'>): boolean => call.ran !== 'no';

/** Whether it ran, as a fact of its own. Undefined while it's running, which its status says already. */
export function didRun(call: Pick<ToolCall, 'status' | 'ran'>): string | undefined {
	if (call.status === 'running') return undefined;
	if (call.status === 'pending_approval' || call.status === 'approved') return 'Not yet';
	return { yes: 'Yes', no: 'No', unknown: 'Nobody knows' }[call.ran];
}

/**
 * Whether a tool may have run although asking for it failed. Firstline turns a call down before anything
 * runs, with a status in the 400s. Any other failure can come after it started: the connection broke, a
 * proxy gave up, or the result couldn't be read back.
 */
export const mayHaveRun = (error: unknown): boolean =>
	!(error instanceof ApiError) || error.status < 400 || error.status === 408 || error.status >= 500;
