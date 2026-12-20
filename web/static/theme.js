// Kept in step with src/lib/theme.svelte.ts.
(function () {
	var choice = null;
	try {
		choice = localStorage.getItem('firstline-theme');
	} catch (e) {
		// Storage is blocked, so follow the system.
	}
	var dark = choice ? choice === 'dark' : matchMedia('(prefers-color-scheme: dark)').matches;
	document.documentElement.dataset.theme = dark ? 'dark' : 'light';
})();
