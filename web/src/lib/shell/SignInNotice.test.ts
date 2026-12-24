import { cleanup, render, screen } from '@testing-library/svelte';
import { afterEach, expect, it, vi } from 'vitest';

const me = { signInEnds: undefined as string | undefined };
const signInAgain = vi.fn();
vi.mock('#lib/session.svelte.ts', () => ({ session: { me, signInAgain, can: () => true } }));
const { default: SignInNotice } = await import('./SignInNotice.svelte');

afterEach(cleanup);

it.each([
	['a week and an hour', 7 * 24 + 1, false],
	['a day less', 6 * 24, true],
	['an hour', 1, true]
])('%s before the sign-in ends', (_, hours, there) => {
	me.signInEnds = new Date(Date.now() + hours * 3_600_000).toISOString();
	render(SignInNotice);
	expect(screen.queryByText(/^Your sign-in here ends on/) !== null).toBe(there);
	if (!there) return;
	screen.getByRole('button', { name: 'Sign in again' }).click();
	expect(signInAgain).toHaveBeenCalled();
});

it('says nothing where a sign-in has no end', () => {
	me.signInEnds = undefined;
	render(SignInNotice);
	expect(screen.queryByRole('button')).toBeNull();
});
