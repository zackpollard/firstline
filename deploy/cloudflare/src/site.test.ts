import assert from "node:assert/strict";
import { test } from "node:test";
import { keyFor } from "./site.ts";

test("an address leads to the file behind it", () => {
  for (const [address, key] of Object.entries({
    "/": "index.html",
    "/index.html": "index.html",
    "/incidents/1": "incidents/1/index.html",
    "/incidents/1/": "incidents/1/index.html",
    "/history/2026-12/index.html": "history/2026-12/index.html",
    "/assets/style.css": "assets/style.css",
    "/feed.rss": "feed.rss",
    "//status.json": "status.json",
  })) assert.equal(keyFor(address), key, address);
});

test("what isn't for visitors stays private", () => {
  for (const address of ["/.firstline-manifest.json", "/%2efirstline-manifest.json", "/a/../.firstline-manifest.json", "/%E0%A4%A"]) {
    assert.equal(keyFor(address), null, address);
  }
});
