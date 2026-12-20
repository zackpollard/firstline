# Firstline on Cloudflare

Two small Workers for what shouldn't go down together with Firstline. Both fit in the free plan. Run `npm install` here first.

## Status page

Firstline publishes a copy of the status page to an R2 bucket each time something changes, and this Worker serves it. The page stays up when Firstline, or the place it runs in, doesn't.

1. Create the bucket: `npx wrangler r2 bucket create firstline-status`
2. In `status-page.jsonc`, set your page's address, then run `npm run deploy:status-page`.
3. In the Cloudflare dashboard, under **R2 > Manage API tokens**, create a token with **Object Read & Write** on that bucket only.
4. In Firstline, under **Settings > Publishing**, add an S3 target: the bucket's name, the endpoint `https://<account id>.r2.cloudflarestorage.com`, the region `auto`, and the token's two keys.

If Firstline itself serves the status page at that address, move it first: give `FIRSTLINE_STATUS_HOST` another name, or leave it out to serve the page at `FIRSTLINE_PUBLIC_URL`. Then set `FIRSTLINE_STATUS_URL` to the Worker's address, such as `https://status.example.com`, so that links in emails, feeds and the console lead to the copy. The copy can't take email sign-ups, so it doesn't offer them. Signing up, confirming and unsubscribing still happen on Firstline's own page, so subscribers have to be able to reach it.

## Watchdog

Watches Firstline when there's no second machine to run `firstline watchdog` on. It checks once a minute, pages through Pushover, ntfy or Telegram when Firstline has been in trouble for 3 minutes, repeats every 10, and says when it's over.

1. On the server, set `FIRSTLINE_WATCH_TOKEN` to a long random value.
2. In `watchdog.jsonc`, set `FIRSTLINE_URL`, then:

   ```sh
   npx wrangler secret put WATCH_TOKEN -c watchdog.jsonc      # the same value
   npx wrangler secret put PUSHOVER_TOKEN -c watchdog.jsonc   # and the others you use
   npm run deploy:watchdog
   ```

Test it by stopping Firstline for four minutes.
