// Everything on the page works without this. It adds "4 minutes ago" to times, fetches
// the page again every minute, and says when what's shown is too old to trust.
(function () {
  var doc = document, minute = 60000, tooOld = 30 * minute;
  var parts = ['signal', 'content'], shown = {}, fetched = Date.now(), expired = false, asked = 0;

  function style(page) { return page.querySelector('link[rel=stylesheet]').getAttribute('href'); }
  function icon(page) { return page.querySelector('link[rel=icon]'); }
  function part(id, from) { return (from || doc).getElementById(id); }
  parts.forEach(function (id) { shown[id] = part(id).innerHTML; });

  // A detail page keeps the time its content changed. Check the age of
  // the whole copy before warning that publication has stopped.
  var freshness = doc.body.dataset.freshness, checked;
  function checkCopy() {
    if (!freshness) return Promise.resolve();
    return fetch(freshness, { cache: 'no-cache' }).then(function (r) {
      if (!r.ok) throw r.status;
      return r.json();
    }).then(function (status) {
      var at = Date.parse(status.asOf);
      if (Number.isFinite(at)) checked = at;
    }).catch(function () {});
  }

  function age(page) {
    if (checked) return Date.now() - checked;
    var made = page.querySelector('#as-of time');
    return Date.now() - (made ? Date.parse(made.dateTime) : fetched);
  }

  function relative(ms) {
    var seconds = (ms - Date.now()) / 1000, size = Math.abs(seconds);
    if (size < 60) return seconds > 0 ? 'in a moment' : 'just now';
    var unit = size < 3600 ? ['minute', 60] : size < 86400 ? ['hour', 3600] : ['day', 86400];
    return new Intl.RelativeTimeFormat('en').format(Math.trunc(seconds / unit[1]), unit[0]);
  }

  function tick() {
    doc.querySelectorAll('time').forEach(function (t) {
      var at = Date.parse(t.dateTime);
      if (Math.abs(at - Date.now()) > 7 * 86400000) return;
      t.full = t.full || t.textContent;
      // Within a day, the time alone is enough.
      var short = Math.abs(at - Date.now()) < 86400000 ? t.full.split(', ').pop() : t.full;
      t.textContent = relative(at) + ' (' + short + ')';
    });
    expired = age(doc) >= tooOld;
    part('old').hidden = !expired;
    if (!expired) return;
    doc.querySelector('.signal').className = 'signal s-none';
    doc.querySelector('.sign use').setAttribute('href', '#none');
    icon(doc).href = icon(doc).getAttribute('href').replace(/\w+\.svg/, 'none.svg');
  }

  // Says which link or fold something is, so the same one can be found in new markup.
  function name(el) { return el.href || el.parentNode.id; }

  function replace(id, next, revived) {
    var el = part(id), fresh = part(id, next).innerHTML, open = {};
    if (fresh === shown[id] && !revived) return;
    var focus = el.contains(doc.activeElement) && name(doc.activeElement);
    el.querySelectorAll('details').forEach(function (d) { open[d.id] = d.open; });
    el.innerHTML = shown[id] = fresh;
    el.querySelectorAll('details').forEach(function (d) { if (d.id in open) d.open = open[d.id]; });
    if (focus) el.querySelectorAll('a, summary').forEach(function (f) { if (name(f) === focus) f.focus({ preventScroll: true }); });
  }

  function refresh() {
    if (doc.hidden) return;
    var turn = ++asked;
    checkCopy().then(function () { return fetch(location.href, { cache: 'no-cache' }); }).then(function (r) {
      // The site's own 404 takes the place of a page that was withdrawn. A proxy's has
      // no stylesheet, so reading it fails below and what's shown stays.
      if (!r.ok && r.status !== 404) throw r.status;
      return r.text();
    }).then(function (html) {
      if (turn !== asked) return; // a later answer is on its way, or already here
      var next = new DOMParser().parseFromString(html, 'text/html');
      if (style(next) !== style(doc)) return location.reload();
      fetched = Date.now();
      var revived = expired && age(next) < tooOld;
      parts.forEach(function (id) { replace(id, next, revived); });
      icon(doc).href = icon(next).getAttribute('href');
      if (doc.title === next.title) return;
      doc.title = next.title;
      part('news').textContent = next.querySelector('h1').textContent;
    }).catch(function () {}).then(tick);
  }

  checkCopy().then(tick);
  setInterval(refresh, minute);
  doc.addEventListener('visibilitychange', refresh);
})();
