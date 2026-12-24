const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;

/** "just now", "4 min ago", "in 2 h", "3 days ago", and after a week the date. */
export function relativeTime(at: string | Date, now = Date.now()): string {
	const time = new Date(at);
	const difference = time.getTime() - now;
	const size = Math.abs(difference);
	if (size < 45_000) return difference > 20_000 ? 'in under a minute' : 'just now';
	if (size >= 7 * DAY) return shortDate(time, now);

	let amount: string;
	if (size < 59.5 * MINUTE) amount = `${Math.max(1, Math.round(size / MINUTE))} min`;
	else if (size < 23.5 * HOUR) amount = `${Math.round(size / HOUR)} h`;
	else amount = plural(Math.round(size / DAY), 'day');
	return difference > 0 ? `in ${amount}` : `${amount} ago`;
}

/** "Sunday 20 December 2026 at 03:12:45 GMT", for the hover text of relative times. */
export function exactTime(at: string | Date): string {
	return new Date(at).toLocaleString(undefined, {
		weekday: 'long',
		day: 'numeric',
		month: 'long',
		year: 'numeric',
		hour: '2-digit',
		minute: '2-digit',
		second: '2-digit',
		timeZoneName: 'short'
	});
}

/** "03:12", or "03:12:45" with seconds. */
export function clockTime(at: string | Date, seconds = false): string {
	return new Date(at).toLocaleTimeString(undefined, {
		hour: '2-digit',
		minute: '2-digit',
		...(seconds && { second: '2-digit' })
	});
}

/** "20 Dec", with the year when it isn't this one. */
export function shortDate(at: string | Date, now = Date.now()): string {
	const date = new Date(at);
	const sameYear = date.getFullYear() === new Date(now).getFullYear();
	return date.toLocaleDateString(undefined, { day: 'numeric', month: 'short', ...(!sameYear && { year: 'numeric' }) });
}

/** "20 Dec, 03:12", for schedules, where the time of day matters as much as the day. */
export function dateAndTime(at: string | Date, now = Date.now()): string {
	return `${shortDate(at, now)}, ${clockTime(at)}`;
}

/** How long something has been as it is: "for 13 min", "for 2 days", and after a week "since 9 Dec". */
export function lasting(since: string | Date, now = Date.now()): string {
	const size = now - new Date(since).getTime();
	if (size >= 7 * DAY) return `since ${shortDate(since, now)}`;
	const ago = relativeTime(since, Math.max(now, new Date(since).getTime()));
	return ago.endsWith(' ago') ? `for ${ago.slice(0, -4)}` : ago;
}

/** "Today", "Tomorrow", "Saturday 27 December", and the year when it isn't this one. */
export function dayName(at: string | number | Date, now = Date.now()): string {
	const date = new Date(at);
	const midnight = (of: Date) => new Date(of.getFullYear(), of.getMonth(), of.getDate()).getTime();
	const away = Math.round((midnight(date) - midnight(new Date(now))) / DAY);
	if (away === 0) return 'Today';
	if (away === 1) return 'Tomorrow';
	if (away === -1) return 'Yesterday';
	const year = date.getFullYear() === new Date(now).getFullYear() ? {} : { year: 'numeric' as const };
	return date.toLocaleDateString(undefined, { weekday: 'long', day: 'numeric', month: 'long', ...year });
}

/** "45s", "12m 04s", "3h 20m", "2d 4h": the two largest units. */
export function duration(ms: number): string {
	const seconds = Math.max(0, Math.floor(ms / 1000));
	const [d, h, m, s] = [
		Math.floor(seconds / 86_400),
		Math.floor(seconds / 3600) % 24,
		Math.floor(seconds / 60) % 60,
		seconds % 60
	];
	if (d) return h ? `${d}d ${h}h` : `${d}d`;
	if (h) return m ? `${h}h ${pad(m)}m` : `${h}h`;
	if (m) return s ? `${m}m ${pad(s)}s` : `${m}m`;
	return `${s}s`;
}

/** A length of time in a sentence: "90 seconds", "5 minutes", "2 hours". */
export function spokenDuration(seconds: number): string {
	if (seconds && seconds % 86_400 === 0) return plural(seconds / 86_400, 'day');
	if (seconds && seconds % 3600 === 0) return plural(seconds / 3600, 'hour');
	if (seconds && seconds % 60 === 0) return plural(seconds / 60, 'minute');
	return plural(seconds, 'second');
}

export function plural(count: number, one: string, many = `${one}s`): string {
	return `${count.toLocaleString()} ${count === 1 ? one : many}`;
}

/** "Photos", "Photos and Mail", "Photos, Mail and 3 more". */
export function listed(items: readonly string[], most = 3): string {
	if (items.length <= 1) return items[0] ?? '';
	const shown = items.length > most ? items.slice(0, most - 1) : items.slice(0, -1);
	const rest = items.length - shown.length;
	return `${shown.join(', ')} and ${rest === 1 ? items.at(-1) : `${rest} more`}`;
}

/** "Critical · Internal": short facts in one line. The dot stays with what's before it when the line breaks. */
export function dotted(facts: readonly (string | false | null | undefined)[]): string {
	return facts.filter(Boolean).join('\u00a0· ');
}

/** "my-service" from "My Service", for forms that suggest a slug. */
export function slugify(name: string): string {
	return name
		.normalize('NFKD')
		.replace(/[\u0300-\u036f]/g, '')
		.toLowerCase()
		.replace(/[^a-z0-9]+/g, '-')
		.replace(/^-+|-+$/g, '')
		.slice(0, 64);
}

/** The value of a `datetime-local` input for an API time, in this browser's time zone. */
export function toLocalInput(at: string | Date): string {
	const date = new Date(at);
	return new Date(date.getTime() - date.getTimezoneOffset() * MINUTE).toISOString().slice(0, 16);
}

/** The API time for a `datetime-local` value, or undefined while it's empty. */
export function fromLocalInput(value: string): string | undefined {
	return value ? new Date(value).toISOString() : undefined;
}

/**
 * Sorts API times, the earliest first. Don't compare them as text: the server leaves out zeros at the
 * end, and as text ":00.5Z" comes before ":00Z".
 */
export function compareTimes(a: string, b: string): number {
	return Date.parse(a) - Date.parse(b);
}

/** An address that came from outside, if it's one for the web. Anything else, such as `javascript:`, isn't a link. */
export function webLink(address: string): string | undefined {
	const url = address.trim();
	return /^https?:\/\//i.test(url) && URL.canParse(url) ? url : undefined;
}

/**
 * Makes control and text-direction characters visible as escapes. Use it wherever text from an
 * agent, a host or an alert is shown for a decision, so what's shown is what would run.
 */
export function visible(text: string): string {
	return text.replace(/[\p{Cc}\p{Cf}\u2028\u2029]/gu, (char) => {
		if (char === '\n' || char === '\t') return char;
		return `\\u{${char.codePointAt(0)!.toString(16)}}`;
	});
}

/** `visible` for every text in some data, such as what a plugin says about itself. */
export const allVisible = <T>(data: T): T =>
	JSON.parse(JSON.stringify(data), (_, value: unknown) => (typeof value === 'string' ? visible(value) : value)) as T;

/** A tool argument for a decision, as JSON: text has quotes, so "false" isn't false, and nothing is left invisible. */
export function exactValue(value: unknown): string {
	return visible(JSON.stringify(value) ?? 'nothing');
}

function pad(n: number) {
	return String(n).padStart(2, '0');
}
