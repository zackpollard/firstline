// Only this page can post a form outside Firstline. The console's sign-in and credential forms stay same-origin.
const saved = sessionStorage.getItem('github-manifest');
sessionStorage.removeItem('github-manifest');
const pending = JSON.parse(saved);
if (pending?.expires > Date.now()) {
	const form = document.querySelector('form');
	form.action = pending.address;
	form.elements.namedItem('manifest').value = pending.manifest;
	form.submit();
} else {
	document.querySelector('p').textContent = 'Start a new connection from Connected tools.';
}
