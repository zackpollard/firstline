import { api, call, type ApiToken, type User } from '#lib/api/index.ts';
import { listed } from '#lib/format.ts';

/** The API tokens that stop working once the person who made them can't make one any more. */
export function tokensOf(user: Pick<User, 'id'>, tokens: readonly ApiToken[], now = Date.now()): ApiToken[] {
	return tokens.filter(
		(token) => token.createdBy === user.id && !token.blocked && !(token.expiresAt && Date.parse(token.expiresAt) <= now)
	);
}

/** "2 of their API tokens stop working: CI deploys and Laptop agent." Undefined when there are none. */
export function tokensStop(found: readonly ApiToken[]): string | undefined {
	if (!found.length) return undefined;
	const which = found.length === 1 ? 'One of their API tokens stops' : `${found.length} of their API tokens stop`;
	return `${which} working: ${listed(
		found.map((token) => token.name),
		6
	)}.`;
}

/** The same, asked of the server now. Only admins may. */
export async function tokensThatStop(user: Pick<User, 'id'>): Promise<string | undefined> {
	return tokensStop(tokensOf(user, await call(api.GET('/api/v1/tokens'))));
}
