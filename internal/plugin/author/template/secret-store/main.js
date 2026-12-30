// The secrets in one Example name.
// What this can use: https://github.com/zackpollard/firstline/blob/main/docs/plugins-code.md

// fetch waits for the answer. expect throws for anything but a 2xx, with these words for people to read.
const ask = ({ address }, path) =>
  fetch(address + path)
    .expect({ 401: "it refused. Check the token", 404: "it has no secret with this name" })
    .json();

/** @type {SecretStore} */
exports.secrets = {
  // For "Test login". It throws if the settings don't work.
  check({ settings }) {
    ask(settings, "/api/me");
  },
  // What there is to choose from.
  list({ settings }) {
    return ask(settings, "/api/secrets").map((secret) => ({ key: secret.name }));
  },
  // The value of one secret. The key fits the pattern in plugin.yaml.
  fetch({ settings }, key) {
    return ask(settings, "/api/secrets/" + key).value;
  },
};
