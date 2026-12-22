import { describe, expect, it } from 'vitest';
import { ApiError, type ToolCall } from '#lib/api/index.ts';
import { aftermath, didRun, ending, mayHaveRun, spoke } from './calls.ts';

const call = (status: ToolCall['status'], ran: ToolCall['ran'], output = '', extra: Partial<ToolCall> = {}) => ({
	...{ status, ran, output, decidedAt: null, class: 'operate' as const },
	...extra
});
// Word for word from internal/tools/run.go and internal/runnerhub/dispatch.go.
const unsent = "It didn't run. The call never reached the runner. Check that the runner is online.";
const broken = "The call didn't complete: connection reset\nIt may have run, so check before repeating it.";
const lost = 'Firstline lost track of this call. It may have run, so check before repeating it.';

describe('whether a call ran', () => {
	it('says when nobody heard how it ended, and to check first if it could have changed something', () => {
		for (const output of [broken, lost]) {
			expect(ending(call('failed', 'unknown', output)).label).toBe('May have run');
			expect(aftermath(call('failed', 'unknown', output))).toMatch(/Check what it did before anyone runs it again/);
			expect(aftermath(call('failed', 'unknown', output, { class: 'read' }))).toMatch(/safe to run again/);
		}
	});

	it("says that it didn't run, with Firstline's reason once", () => {
		const it = call('failed', 'no', unsent);
		expect(ending(it).label).toBe("Didn't run");
		expect(aftermath(it)).toBe('The call never reached the runner. Check that the runner is online.');
		expect(spoke(it)).toBe(false);
		expect(aftermath(call('failed', 'no'))).toBe('It never got there, so nothing changed.');
	});

	it('never takes the word of a tool for it', () => {
		for (const output of [unsent, broken, lost]) {
			expect(ending(call('failed', 'yes', output)).label).toBe('Failed');
			expect(aftermath(call('failed', 'yes', output))).toBeUndefined();
			expect(ending(call('succeeded', 'yes', output)).label).toBe('Succeeded');
			expect(aftermath(call('succeeded', 'yes', output))).toBeUndefined();
		}
	});

	it('is a fact of its own, except while it runs', () => {
		expect(didRun(call('failed', 'yes'))).toBe('Yes');
		expect(didRun(call('rejected', 'no'))).toBe('No');
		expect(didRun(call('failed', 'unknown'))).toBe('Nobody knows');
		expect(didRun(call('running', 'unknown'))).toBeUndefined();
		expect(didRun(call('pending_approval', 'no'))).toBe('Not yet');
		expect(didRun(call('approved', 'no'))).toBe('Not yet');
	});

	it('takes only a refusal as a sign that nothing ran', () => {
		for (const status of [400, 403, 404, 409, 422, 429]) expect(mayHaveRun(new ApiError(status, '')), `${status}`).toBe(false);
		for (const status of [0, 408, 500, 502, 503, 504]) expect(mayHaveRun(new ApiError(status, '')), `${status}`).toBe(true);
		expect(mayHaveRun(new TypeError('terminated'))).toBe(true);
	});

	it('says why a call was left alone', () => {
		const why = "This wasn't run, because the incident is resolved.";
		const dropped = call('cancelled', 'no', why, { decidedAt: '2026-12-20T03:01:00Z' });
		expect(ending(dropped).label).toBe('Approved, but not run');
		expect(aftermath(dropped)).toBe(why);
		const allowed = call('cancelled', 'no', why); // by a rule, and stopped before it was sent
		expect(ending(allowed).label).toBe('Cancelled');
		expect(aftermath(allowed)).toBe(why);
		expect(aftermath(call('cancelled', 'no'))).toBeUndefined();
	});
});
