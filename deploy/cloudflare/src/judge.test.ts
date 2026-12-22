import assert from "node:assert/strict";
import { test } from "node:test";
import { changed, decide, problemIn, type State, type WatchReport } from "./judge.ts";

const timing = { afterMs: 3 * 60_000, repeatMs: 10 * 60_000 };
const healthy: WatchReport = { ok: true, leader: { held: true, heldForSeconds: 60 }, loops: {}, paging: "ok", version: "1" };
const at = (minute: number) => minute * 60_000;

test("names the problem", () => {
  assert.equal(problemIn(healthy), null);
  assert.match(problemIn({ ...healthy, ok: false, leader: { held: false, heldForSeconds: 0 } })!, /no replica leads/);
  assert.match(problemIn({ ...healthy, ok: false, paging: "failing" })!, /no message is getting through/);
  assert.match(problemIn({ ...healthy, ok: false, loops: { correlate: { lastOk: "", failures: 4 } } })!, /correlate/);
  assert.match(problemIn({ ...healthy, ok: false, monitors: "late" })!, /monitors are running late/);
  assert.notEqual(problemIn({ ...healthy, ok: false, loops: null }), null);
});

test("waits, pages once, repeats, then says it's over", () => {
  let state: State | null = null;
  const pages: number[] = [];
  for (let minute = 0; minute <= 14; minute++) {
    const result = decide("It isn't answering.", state, at(minute), timing);
    state = result.state;
    if (result.action?.kind === "page") pages.push(minute);
  }
  assert.deepEqual(pages, [3, 13]);
  const over = decide(null, state, at(15), timing);
  assert.equal(over.state, null);
  assert.equal(over.action?.kind, "recovered");
});

test("a blip pages nobody, and neither does its end", () => {
  const { state, action } = decide("It isn't answering.", null, at(0), timing);
  assert.equal(action, null);
  assert.equal(decide(null, state, at(2), timing).action, null);
});

test("writes only when something changed", () => {
  const first = decide("x", null, at(0), timing).state;
  assert.ok(changed(null, first));
  assert.ok(!changed(first, decide("x", first, at(1), timing).state));
  assert.ok(!changed(null, null));
});
