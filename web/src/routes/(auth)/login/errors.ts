/** What the codes mean that single sign-on comes back with in `?error=`. */
const messages: Record<string, string> = {
	provider: "The sign-in provider isn't answering. Try again in a moment, or use a passkey or your password.",
	state: 'That sign-in took too long or was already used. Start again.',
	code: "The sign-in was cancelled, or your provider didn't allow it.",
	exchange: "Your provider didn't accept the sign-in. Try again. If it keeps happening, the client ID or secret may be wrong.",
	identity: "Firstline couldn't confirm who you are from what your provider sent. Try again.",
	account:
		"Your account can't sign in this way. It may be turned off, in no group that may use Firstline, or not linked yet. If you have a password or a passkey, use that and link single sign-on from your profile.",
	link: 'Your session ended before the link was made. Sign in, then link single sign-on from your profile again.',
	recent: "Your account isn't linked yet. Once you've signed in again, link it from your profile.",
	unasked: 'Your provider let you through without asking. Sign out there first, or use a passkey or your password.'
};

export function signInProblem(code: string | null): string | undefined {
	if (!code) return undefined;
	return (
		messages[code] ??
		`Single sign-on didn't work (${code.slice(0, 40)}). Try again, or ask whoever runs Firstline to check its log.`
	);
}
