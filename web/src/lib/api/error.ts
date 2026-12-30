import type { ErrorModel } from './schema.d.ts';

/**
 * The only error the API client throws. `message` can be shown to people as it is.
 * `fields` maps a body path such as `name` or `steps[0].waitMinutes` to what's wrong with it.
 */
export class ApiError extends Error {
	override readonly name = 'ApiError';
	/** Signing in again is all it takes to be allowed this. */
	readonly signInAgain: boolean;

	constructor(
		/** The HTTP status, or 0 when the server couldn't be reached. */
		readonly status: number,
		message: string,
		readonly fields: Readonly<Record<string, string>> = {},
		options?: ErrorOptions & { signInAgain?: boolean }
	) {
		super(message, options);
		this.signInAgain = options?.signInAgain ?? false;
	}

	/** The same error for a form that calls the fields something else than the server does. */
	withFields(rename: (field: string) => string): ApiError {
		const fields = Object.fromEntries(Object.entries(this.fields).map(([field, text]) => [rename(field), text]));
		return new ApiError(this.status, this.message, fields, { cause: this });
	}

	static unreachable(cause: unknown) {
		return new ApiError(0, "Can't reach Firstline. Check your connection, then try again.", {}, { cause });
	}

	static async from(response: Response): Promise<ApiError> {
		const problem = await readProblem(response);
		if (!problem) return new ApiError(response.status, withoutDetails(response.status));

		const fields: Record<string, string> = {};
		const general: string[] = [];
		for (const { location = '', message = '' } of problem.errors ?? []) {
			// A missing property is reported on the object around it.
			const missing = /^expected required property (\S+) to be present$/.exec(message)?.[1];
			const path = missing ? `${location}.${missing}` : location;
			const said = missing ? 'Fill this in.' : plain(message);
			// A body that is a list has paths such as `body[2].name`.
			const field = /^body(?:\.|(?=\[))(.+)$/.exec(path)?.[1];
			if (field) fields[field] ??= said;
			else general.push(said);
		}
		// With field errors the detail is either generic or repeats them.
		const named = Object.values(fields);
		const message = general[0] ?? (named.length === 1 ? named[0] : undefined);
		if (message) return new ApiError(response.status, message, fields);
		if (named.length > 1) return new ApiError(response.status, `${named.length} things need fixing first.`, fields);
		return new ApiError(response.status, plain(problem.detail ?? problem.title ?? withoutDetails(response.status)), fields, {
			signInAgain: problem.signInAgain === true
		});
	}
}

/** Their passkey didn't agree to a request, so nothing was done. */
export class Unsigned extends ApiError {
	constructor(
		message: string,
		/** What would run by now, if that's not what they read. */
		readonly now?: string,
		/** Whether they tried and it didn't work, which has more reasons than a browser gives. */
		readonly tried = false
	) {
		super(403, message);
	}
}

/** Turns anything thrown into text for people. */
export function explain(error: unknown): string {
	if (error instanceof ApiError) return error.message;
	console.error(error);
	return 'Something went wrong in this page. Reload it and try again.';
}

async function readProblem(response: Response): Promise<ErrorModel | undefined> {
	if (!response.headers.get('content-type')?.includes('json')) return undefined;
	try {
		return (await response.json()) as ErrorModel;
	} catch {
		return undefined;
	}
}

/** For replies that didn't come from Firstline, such as a proxy's own error page. */
function withoutDetails(status: number): string {
	if (status === 502 || status === 503 || status === 504) return "Firstline isn't answering. It may be restarting.";
	if (status === 413) return "That's too large to send.";
	return `The server answered with an error (${status}).`;
}

/** The API's schema validator writes for programmers. These are the messages a form can trigger. */
const translations: [RegExp, (...found: string[]) => string][] = [
	[/^expected length >= 1$/, () => 'Fill this in.'],
	[/^expected length >= (\d+)$/, (n) => `Use at least ${n} characters.`],
	[/^expected length <= (\d+)$/, (n) => `Use at most ${n} characters.`],
	[/^expected number >= (\S+)$/, (n) => `Enter ${n} or more.`],
	[/^expected number <= (\S+)$/, (n) => `Enter ${n} or less.`],
	[/^expected array length >= 1$/, () => 'Add at least one.'],
	[/^expected array length >= (\d+)$/, (n) => `Add at least ${n}.`],
	[/^expected array length <= (\d+)$/, (n) => `Keep it to ${n} or fewer.`],
	[/^expected string to be RFC 5322 email/, () => 'Enter a full email address.'],
	[/^expected string to be RFC 3986 uri/, () => 'Enter a full address, starting with https://.'],
	[/^expected string to be RFC 3339/, () => 'Enter a date and time.'],
	[/^expected (number|integer)$/, () => 'Enter a number.'],
	[/^expected value to be one of/, () => 'Choose one of the options.'],
	[/^expected string to match pattern/, () => 'Use lowercase letters, digits and dashes.']
];

function plain(message: string): string {
	for (const [pattern, say] of translations) {
		const found = pattern.exec(message);
		if (found) return say(...found.slice(1));
	}
	return sentence(message);
}

function sentence(text: string): string {
	// The server's messages about a field go on from its name: "isn't the setup token".
	const trimmed = text.trim().replace(/^(?=(?:is|isn't|has|doesn't|must|can't|cannot|would)\b)/, 'this ');
	if (!trimmed) return 'Something went wrong.';
	// A place in somebody's file, such as `content.requests[0]`, keeps its spelling.
	if (/^[a-z][\w.[\]-]*: /.test(trimmed)) return trimmed;
	const capital = trimmed.charAt(0).toUpperCase() + trimmed.slice(1);
	return /[.!?]$/.test(capital) ? capital : `${capital}.`;
}
