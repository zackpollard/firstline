import { api, ApiError, call, type Passkey, type PasskeyAsk, type User } from './api/index.ts';
import { deviceName, handheld } from './people/devices.ts';

/** Why there's no point in offering a passkey here. */
export type Missing = 'address' | 'app' | 'browser';

/** What's in the way before anybody tries. `address` is where passkeys work, as the server says it. */
export function missing(address: string): Missing | undefined {
	if (address !== location.origin) return 'address';
	if ('PublicKeyCredential' in window && 'credentials' in navigator) return undefined;
	// Every phone's own browser has them. What an app shows its links in may not.
	return handheld(navigator.userAgent) ? 'app' : 'browser';
}

/** What makes it doubtful that a try will work. It may all the same, with a USB key or a password manager. */
export async function doubt(): Promise<'app' | 'browser' | undefined> {
	if (/; wv\)/.test(navigator.userAgent)) return 'app';
	try {
		const can = await PublicKeyCredential.getClientCapabilities?.();
		return can?.passkeyPlatformAuthenticator === false ? 'browser' : undefined;
	} catch {
		return undefined;
	}
}

const KEY = 'firstline-passkey';

/** Whether this browser added or used one here. Others would press the button and find nothing. */
export function usedHere(): boolean {
	return remembered() !== null;
}

function remembered(): string | null {
	try {
		return localStorage.getItem(KEY);
	} catch {
		return null; // Storage is blocked.
	}
}

function remember(what: 'used' | 'suggested' | undefined) {
	try {
		if (what) localStorage.setItem(KEY, what);
		else localStorage.removeItem(KEY);
	} catch {
		// Storage is blocked. The button is then where everybody else has it.
	}
}

/** As long as the server waits. A passkey that doesn't check who's there is no use: it stands in for a password. */
const common = { timeout: 5 * 60_000, userVerification: 'required' } as const;

/** Asks for a passkey and signs in with it. Says whether it came from another device, such as a phone. */
export async function signInWithPasskey(): Promise<{ elsewhere: boolean }> {
	const { challenge, domain } = await call(api.POST('/api/v1/auth/passkey/options'));
	// Nobody has to say who they are: the device lists what it has for this address.
	const used = await navigator.credentials.get({ publicKey: { ...common, challenge: bytes(challenge), rpId: domain } });
	const { userHandle } = (used as PublicKeyCredential).response as AuthenticatorAssertionResponse;
	const body = { ...said(used), user: base64(userHandle ?? new ArrayBuffer(0)) };
	await call(api.POST('/api/v1/auth/passkey', { body }));
	if (!usedHere()) remember('used');
	return { elsewhere: elsewhere(used) };
}

/** Has one of somebody's passkeys sign what the server asks for, for the header of the request that needs it. */
export async function sign(ask: PasskeyAsk, signal: AbortSignal): Promise<{ header: string; elsewhere: boolean }> {
	const used = await navigator.credentials.get({
		signal,
		publicKey: {
			...common,
			challenge: bytes(ask.challenge),
			rpId: ask.domain,
			allowCredentials: ask.keys.map((id) => ({ type: 'public-key', id: bytes(id) }))
		}
	});
	if (!usedHere()) remember('used');
	return { header: forWeb(btoa(JSON.stringify({ id: ask.id, ...said(used) }))), elsewhere: elsewhere(used) };
}

/** What a device answered, as the server reads it. */
function said(used: Credential | null) {
	const { rawId, response } = used as PublicKeyCredential;
	const { clientDataJSON, authenticatorData, signature } = response as AuthenticatorAssertionResponse;
	return {
		key: base64(rawId),
		clientData: base64(clientDataJSON),
		authData: base64(authenticatorData),
		signature: base64(signature)
	};
}

const elsewhere = (used: Credential | null) => (used as PublicKeyCredential).authenticatorAttachment === 'cross-platform';

/** Whether to suggest a passkey on this computer to somebody who used one from their phone. Only once. */
export async function suggestOneHere(): Promise<boolean> {
	if (remembered() === 'suggested') return false;
	if (!(await PublicKeyCredential.isUserVerifyingPlatformAuthenticatorAvailable())) return false;
	remember('suggested');
	return true;
}

/** Has a device make a passkey for somebody, and adds it to their account. */
export async function addPasskey(user: Pick<User, 'id' | 'email' | 'name'>): Promise<Passkey> {
	const { id, challenge, domain, exclude, userId } = await call(api.POST('/api/v1/me/passkeys/options'));
	// The key would have this person's name on it, and belong to the other one.
	if (userId !== user.id) throw new ApiError(409, 'Somebody else signed in with this browser meanwhile. Load the page again.');
	const made = (await navigator.credentials.create({
		publicKey: {
			rp: { id: domain, name: 'Firstline' },
			// The names are for the device's own list. Firstline gets only the ID back.
			user: { id: new TextEncoder().encode(user.id), name: user.email, displayName: user.name },
			challenge: bytes(challenge),
			pubKeyCredParams: [
				{ type: 'public-key', alg: -7 },
				{ type: 'public-key', alg: -257 }
			],
			authenticatorSelection: { residentKey: 'required', requireResidentKey: true, userVerification: common.userVerification },
			excludeCredentials: (exclude ?? []).map((id) => ({ type: 'public-key', id: bytes(id) })),
			attestation: 'none',
			timeout: common.timeout
		}
	})) as PublicKeyCredential;
	const response = made.response as AuthenticatorAttestationResponse;
	const publicKey = response.getPublicKey?.();
	if (!publicKey)
		throw new ApiError(0, "This browser or password manager doesn't give out what Firstline needs. Use another one.");
	const added = await call(
		api.POST('/api/v1/me/passkeys', {
			body: {
				id: id!,
				name: nameOf(made, response),
				clientData: base64(response.clientDataJSON),
				authData: base64(response.getAuthenticatorData()),
				publicKey: base64(publicKey)
			}
		})
	);
	if (!usedHere()) remember('used');
	return added;
}

/** What to call it until its owner says something better. */
function nameOf({ authenticatorAttachment }: PublicKeyCredential, response: AuthenticatorAttestationResponse): string {
	const ways = authenticatorAttachment === 'cross-platform' ? (response.getTransports?.() ?? []) : [];
	if (ways.includes('hybrid')) return 'Phone';
	if (ways.includes('usb') || ways.includes('nfc')) return 'Security key';
	return deviceName(navigator.userAgent);
}

/**
 * Tells the browser which passkeys are left, so that it stops offering the others. Only for a list that was just
 * loaded, because whatever is missing from it may be deleted.
 */
export async function tellBrowser(address: string, user: Pick<User, 'id'>, all: readonly Passkey[]) {
	if (missing(address)) return; // It would be about the passkeys of another address.
	const left = all.filter((it) => it.works);
	if (!left.length) remember(undefined);
	try {
		await PublicKeyCredential.signalAllAcceptedCredentials?.({
			rpId: location.hostname,
			userId: forWeb(btoa(user.id)),
			allAcceptedCredentialIds: left.map((it) => forWeb(it.credential))
		});
	} catch {
		// It goes on offering them. Firstline refuses them all the same.
	}
}

/**
 * What to say after a try that didn't work. A browser gives the same error for a wrong finger, for "Cancel" and
 * where there's no passkey, so `otherwise` has to fit all of them.
 */
export function explainPasskey(error: unknown, otherwise: string): string {
	if (error instanceof ApiError) return error.message;
	if (!(error instanceof DOMException)) console.error(error);
	else if (/certificate/i.test(error.message))
		return "Your browser doesn't trust this page's certificate. Passkeys work once that's fixed.";
	else if (error.name === 'InvalidStateError') return 'There is a passkey of yours on this device already.';
	return otherwise;
}

const bytes = (text: string) => Uint8Array.from(atob(text), (c) => c.charCodeAt(0));
const base64 = (buffer: ArrayBuffer) => btoa(String.fromCharCode(...new Uint8Array(buffer)));
/** The alphabet that addresses can hold, which browsers want here. */
const forWeb = (text: string) => text.replaceAll('+', '-').replaceAll('/', '_').replaceAll('=', '');
