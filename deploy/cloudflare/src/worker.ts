import { changed, decide, problemIn, type Action, type State, type WatchReport } from "./judge.ts";

interface Env {
  STATE: KVNamespace;
  FIRSTLINE_URL: string;
  AFTER_MINUTES: string;
  REPEAT_MINUTES: string;
  WATCH_TOKEN: string;
  PUSHOVER_TOKEN?: string;
  PUSHOVER_USER?: string;
  NTFY_URL?: string;
  NTFY_TOKEN?: string;
  TELEGRAM_TOKEN?: string;
  TELEGRAM_CHAT?: string;
}

const KEY = "state";

export default {
  async scheduled(_event: ScheduledController, env: Env): Promise<void> {
    const before = await env.STATE.get<State>(KEY, "json");
    const { state, action } = decide(await look(env), before, Date.now(), {
      afterMs: Number(env.AFTER_MINUTES) * 60_000,
      repeatMs: Number(env.REPEAT_MINUTES) * 60_000,
    });
    // Send before saving: if this run dies in between, the next one sends again.
    if (action !== null) await tell(env, action);
    if (!changed(before, state)) return;
    if (state === null) await env.STATE.delete(KEY);
    else await env.STATE.put(KEY, JSON.stringify(state));
  },
} satisfies ExportedHandler<Env>;

async function look(env: Env): Promise<string | null> {
  try {
    const response = await fetch(new URL("/watch", env.FIRSTLINE_URL), {
      headers: { Authorization: `Bearer ${env.WATCH_TOKEN}` },
      redirect: "manual",
      signal: AbortSignal.timeout(15_000),
    });
    if (response.status === 401) return "It refused the watch token.";
    if (!response.ok) return `It answered with an error (${response.status}).`;
    return problemIn((await response.json()) as WatchReport);
  } catch {
    return "It isn't answering.";
  }
}

async function tell(env: Env, action: NonNullable<Action>): Promise<void> {
  const urgent = action.kind === "page";
  const title = urgent ? "Firstline itself is in trouble" : "Firstline is back";
  const sends: Promise<Response>[] = [];
  if (env.PUSHOVER_TOKEN && env.PUSHOVER_USER) {
    sends.push(post("https://api.pushover.net/1/messages.json", {
      token: env.PUSHOVER_TOKEN, user: env.PUSHOVER_USER, title, message: action.text, url: env.FIRSTLINE_URL,
      ...(urgent ? { priority: 2, retry: 60, expire: 1800 } : { priority: 0 }),
    }));
  }
  if (env.NTFY_URL) {
    const headers: Record<string, string> = { Title: title, Priority: urgent ? "5" : "3", Click: env.FIRSTLINE_URL };
    if (env.NTFY_TOKEN) headers.Authorization = `Bearer ${env.NTFY_TOKEN}`;
    sends.push(fetch(env.NTFY_URL, { method: "POST", headers, body: action.text }));
  }
  if (env.TELEGRAM_TOKEN && env.TELEGRAM_CHAT) {
    sends.push(post(`https://api.telegram.org/bot${env.TELEGRAM_TOKEN}/sendMessage`, { chat_id: env.TELEGRAM_CHAT, text: `${title}\n\n${action.text}` }));
  }
  const results = await Promise.allSettled(sends);
  const sent = results.filter((r) => r.status === "fulfilled" && r.value.ok).length;
  // Throwing keeps the old state, so the next run tries again.
  if (sent === 0) throw new Error(sends.length === 0 ? "no way to reach anyone is set up" : "nothing could be sent");
}

function post(url: string, body: unknown): Promise<Response> {
  return fetch(url, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body), signal: AbortSignal.timeout(15_000) });
}
