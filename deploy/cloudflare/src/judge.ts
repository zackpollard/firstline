/** What the server's /watch endpoint says. */
export interface WatchReport {
  ok: boolean;
  leader: { held: boolean; heldForSeconds: number };
  loops: Record<string, { lastOk: string; lastError?: string; failures: number }> | null;
  paging: "ok" | "failing";
  /** Left out by an older server. */
  monitors?: "ok" | "late";
  version: string;
}

/** What's remembered between runs. Nothing is stored while all is well. */
export interface State {
  problem: string;
  since: number;
  pagedAt: number | null;
}

export interface Timing {
  afterMs: number;
  repeatMs: number;
}

export type Action = { kind: "page"; text: string } | { kind: "recovered"; text: string } | null;

/** The problem in plain words, or null when the server is fine. */
export function problemIn(report: WatchReport): string | null {
  if (!report.leader.held) return "It's answering, but nothing is doing the background work: no replica leads.";
  if (report.paging === "failing") return "It's trying to page someone and no message is getting through.";
  if (report.ok) return null;
  const stuck = Object.entries(report.loops ?? {}).filter(([, l]) => l.failures > 0).map(([name]) => name);
  if (stuck.length > 0) return `Part of it keeps failing: ${stuck.join(", ")}.`;
  return report.monitors === "late" ? "Its own monitors are running late." : "It says it isn't healthy.";
}

/** Decides what to do now. Pure, so every case can be tested. */
export function decide(problem: string | null, state: State | null, now: number, timing: Timing): { state: State | null; action: Action } {
  if (problem === null) {
    const paged = state !== null && state.pagedAt !== null;
    return { state: null, action: paged ? { kind: "recovered", text: `It was in trouble for ${minutes(now - state.since)}.` } : null };
  }
  const current = state ?? { problem, since: now, pagedAt: null };
  const next: State = { ...current, problem };
  const waited = now - current.since >= timing.afterMs;
  const due = current.pagedAt === null || now - current.pagedAt >= timing.repeatMs;
  if (!waited || !due) return { state: next, action: null };
  next.pagedAt = now;
  return { state: next, action: { kind: "page", text: `${problem} This has gone on for ${minutes(now - current.since)}.` } };
}

/** Whether the state is worth writing, to stay inside the free tier's daily writes. */
export function changed(a: State | null, b: State | null): boolean {
  return a?.problem !== b?.problem || a?.since !== b?.since || a?.pagedAt !== b?.pagedAt;
}

function minutes(ms: number): string {
  const n = Math.max(1, Math.round(ms / 60_000));
  return n === 1 ? "1 minute" : `${n} minutes`;
}
