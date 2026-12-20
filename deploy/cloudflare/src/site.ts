// Serves the copy of the status page that Firstline publishes to an R2 bucket. R2 can
// serve files by itself, but not a folder's index.html or a page for what's missing.

interface Env {
  PAGES: R2Bucket;
}

export default {
  async fetch(request: Request, env: Env): Promise<Response> {
    if (request.method !== "GET" && request.method !== "HEAD") {
      return new Response("Method not allowed", { status: 405, headers: { Allow: "GET, HEAD" } });
    }
    const url = new URL(request.url);
    const key = keyFor(url.pathname);
    const found = key === null ? null : await env.PAGES.get(key, { onlyIf: request.headers });
    if (found !== null) return answer(request, found, 200);
    return answer(request, await env.PAGES.get("404.html"), 404);
  },
} satisfies ExportedHandler<Env>;

/** Which file an address means, or null when nobody should get it. */
export function keyFor(pathname: string): string | null {
  let path: string;
  try {
    path = decodeURIComponent(pathname);
  } catch {
    return null;
  }
  const parts = path.split("/").filter((part) => part !== "");
  // The manifest, .firstline-manifest.json, is Firstline's own.
  if (parts.some((part) => part.startsWith("."))) return null;
  const last = parts.at(-1);
  if (last === undefined || !last.includes(".")) parts.push("index.html");
  return parts.join("/");
}

function answer(request: Request, file: R2Object | R2ObjectBody | null, status: number): Response {
  const headers = new Headers({
    "X-Content-Type-Options": "nosniff",
    "X-Frame-Options": "DENY",
    "Referrer-Policy": "same-origin",
  });
  if (file === null) return new Response("Not found", { status, headers });
  file.writeHttpMetadata(headers);
  headers.set("ETag", file.httpEtag);
  // Without a body, the visitor's copy is still the newest.
  if (!("body" in file)) return new Response(null, { status: 304, headers });
  return new Response(request.method === "HEAD" ? null : file.body, { status, headers });
}
