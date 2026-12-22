import { describe, expect, it } from 'vitest';
import { signInResult as say } from './sign-in.ts';

const engine = {
	name: 'claude-code',
	title: 'Claude Code',
	installed: true,
	installing: false,
	signedIn: false,
	models: ['sonnet']
};

const signInResult = (of: Parameters<typeof say>[0]) => say(of, 'Claude Code', 'a Claude account');

describe('signInResult', () => {
	it('says when the account is signed in', () => {
		const { ok, text } = signInResult({ ...engine, signedIn: true, signInMethod: 'account' });
		expect(ok).toBe(true);
		expect(text).toContain('signed in to a Claude account');
	});

	it('says when nobody is signed in yet', () => {
		expect(signInResult(engine)).toEqual({ ok: false, text: expect.stringContaining("isn't signed in yet") });
	});

	it("doesn't take an API key for the account", () => {
		const { ok, text } = signInResult({ ...engine, signedIn: true, signInMethod: 'api_key' });
		expect(ok).toBe(false);
		expect(text).toContain('stored API key');
	});

	it("passes on why Claude Code can't be asked", () => {
		const problem = "Claude Code is installed but doesn't answer.";
		expect(signInResult({ ...engine, problem })).toEqual({ ok: false, text: problem });
	});

	it('says when there is nothing to sign in', () => {
		for (const missing of [undefined, { ...engine, installed: false }])
			expect(signInResult(missing)).toEqual({ ok: false, text: expect.stringContaining("isn't installed") });
	});
});
