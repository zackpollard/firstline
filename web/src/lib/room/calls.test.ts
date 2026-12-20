import { describe, expect, it } from 'vitest';
import { ApiError, type ToolCall } from '#lib/api/index.ts';
import { aftermath, ending, mayHaveRun } from './calls.ts';

const call = (status: ToolCall['status'], output = '', extra: Partial<ToolCall> = {}) => ({
	...{ status, output, decidedAt: null, class: 'operate' as const },
	...extra
});
// Word for word from internal/tools/run.go and internal/runnerhub/dispatch.go.
const unsent = "It didn't run. The call never reached the runner. Check that the runner is online.";
const broken = "The call didn't complete: connection reset\nIt may have run, so check before repeating it.";
const lost = 'Firstline lost track of this call. It may have run, so check before repeating it.';

describe('whether a call ran', () => {
	it('says when nobody heard how it ended, and to check first', () => {
		for (const output of [broken, lost]) {
			expect(ending(call('failed', output)).label).toBe('May have run');
			expect(aftermath(call('failed', output))).toMatch(/Check what it did before anyone runs it again/);
		}
	});

	it('says so as well when the warning is cut off at the end of a long error', () => {
		const long = `The call didn't complete: ${'x'.repeat(3000)}\nIt may have run, so check before repeating it.`;
		for (const output of [long, long.slice(0, 2000)]) expect(ending(call('failed', output)).label).toBe('May have run');
	});

	it('leaves it to the output to say that nothing ran, because a tool can print that too', () => {
		for (const kind of ['read', 'operate'] as const) {
			const unsentCall = call('failed', unsent, { class: kind });
			expect(ending(unsentCall)).toMatchObject({ label: 'Failed', means: 'Its output says that it never ran.' });
			expect(aftermath(unsentCall)).toMatch(/^Its output says that it never ran/);
		}
		expect(aftermath(call('failed', unsent))).toMatch(/Make sure of that before anyone runs it again/);
	});

	it('takes only a refusal as a sign that nothing ran', () => {
		for (const status of [400, 403, 404, 409, 422, 429]) expect(mayHaveRun(new ApiError(status, '')), `${status}`).toBe(false);
		for (const status of [0, 408, 500, 502, 503, 504]) expect(mayHaveRun(new ApiError(status, '')), `${status}`).toBe(true);
		expect(mayHaveRun(new TypeError('terminated'))).toBe(true);
	});

	it('leaves every other ending as it is', () => {
		expect(ending(call('failed', 'exit status 1')).label).toBe('Failed');
		expect(aftermath(call('failed', 'exit status 1'))).toBeUndefined();
		expect(ending(call('succeeded', lost)).label).toBe('Succeeded');
		expect(aftermath(call('succeeded', lost))).toBeUndefined();
	});

	it('says why an approved call was left alone', () => {
		const why = "This wasn't run, because the incident is resolved.";
		const dropped = call('cancelled', why, { decidedAt: '2026-12-20T03:01:00Z' });
		expect(ending(dropped).label).toBe('Approved, but not run');
		expect(aftermath(dropped)).toBe(why);
		expect(ending(call('cancelled')).label).toBe('Cancelled');
	});
});
