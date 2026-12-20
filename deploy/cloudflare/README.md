# Watchdog on Cloudflare

Watches Firstline from Cloudflare Workers, for when there's no second machine to run `firstline watchdog` on. It checks once a minute, pages through Pushover, ntfy or Telegram when Firstline has been in trouble for 3 minutes, repeats every 10, and says when it's over. It fits in the free plan.

1. On the server, set `FIRSTLINE_WATCH_TOKEN` to a long random value.
2. Here, set `FIRSTLINE_URL` in `wrangler.jsonc`, then:

   ```sh
   npm install
   npx wrangler secret put WATCH_TOKEN      # the same value
   npx wrangler secret put PUSHOVER_TOKEN   # and the others you use
   npm run deploy
   ```

Test it by stopping Firstline for four minutes.
