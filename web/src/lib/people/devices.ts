const systems: [RegExp, string][] = [
	[/iPhone/, 'iPhone'],
	[/iPad/, 'iPad'],
	[/Android/, 'Android'],
	[/CrOS/, 'ChromeOS'],
	[/Windows/, 'Windows'],
	[/Macintosh|Mac OS X/, 'Mac'],
	[/Linux|X11/, 'Linux']
];

// Order matters: most browsers also claim to be the ones further down.
const browsers: [RegExp, string][] = [
	[/Edg(?:e|A|iOS)?\//, 'Edge'],
	[/OPR\//, 'Opera'],
	[/SamsungBrowser\//, 'Samsung Internet'],
	[/Firefox\/|FxiOS\//, 'Firefox'],
	[/Chrome\/|CriOS\//, 'Chrome'],
	[/Safari\//, 'Safari']
];

export const browserName = (userAgent: string) => browsers.find(([pattern]) => pattern.test(userAgent))?.[1];

/** "Firefox on Linux", from what a browser says about itself. */
export function deviceName(userAgent: string): string {
	const browser = browserName(userAgent);
	const system = systems.find(([pattern]) => pattern.test(userAgent))?.[1];
	if (browser && system) return `${browser} on ${system}`;
	return browser ?? system ?? (userAgent.trim().slice(0, 60) || 'An unknown browser');
}

/** Phones and tablets, which are what people carry. */
export const handheld = (userAgent: string) => /iPhone|iPad|Android/.test(userAgent);
