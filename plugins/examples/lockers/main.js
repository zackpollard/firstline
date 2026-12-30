// Secrets from Acme's lockers, which have a number and a label.
const ask = ({ address }, path) =>
  fetch(address + path).expect({ 401: "it refused. Check the token", 404: "it has no locker with this number" }).json()

exports.lockers = {
  check({ settings }) { ask(settings, "/me") },
  list({ settings }) { return ask(settings, "/lockers").map((l) => ({ key: l.number, name: l.label })) },
  fetch({ settings }, number) { return ask(settings, "/lockers/" + number).secret },
}
