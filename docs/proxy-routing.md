# Two-contour proxy routing

Use **Админка → Прокси**. Add one URL or a newline-separated list. Assign a role:
- scraper: lightweight JSON/HTML/feed reads, e.g. paid rotating gateways.
- media: images, covers, video, audio, downloadable attachments.
- both: explicitly shared unlimited gateway only.

Existing proxy rows keep their encrypted URL and IDs; migration 0051 sets role scraper,
priority 100. Reassign existing unlimited gateways to media before production use.
Smaller priority is preferred; same-priority proxies rotate. Specific platform rules
override all. No configured matching media pool means direct. Configured but unavailable
pools never fall back to direct. Explicit ScraperClient requires a matching pool;
legacy public HTTP reads can go direct when no scraper has been assigned.

The four fallback variables are used only when the proxies table is entirely empty:
POSTA_RU_SCRAPER_PROXY, POSTA_GLOBAL_SCRAPER_PROXY, POSTA_RU_MEDIA_PROXY,
POSTA_GLOBAL_MEDIA_PROXY. The legacy POSTA_RU_PROXY_URL is scraper-only.
RU means dzen, ok, vk, max; other platforms use GLOBAL. Never commit credentials.
All official authenticated posting and login transport remains direct.

HTTP/HTTPS CONNECT and SOCKS5 use pinned public destination IPs, TLS verification
and bounded deadlines. Gzip is enabled. Three attempts total for safe reads;
do not replay mutations. Respect explicit Retry-After on HTTP 429; each additional
leased autopilot request consumes its existing budget. Scraper refuses known media
response types before reading the body. Public FetchOpts.Media (or Dest) selects media;
explicit image loaders use Media. Redirects retain their original scope.

Metrics count tunnel bytes in both directions before decompression, including
destination TLS records, excluding initial proxy handshake and lower-level TCP
overhead. Counts are estimates, not provider billing. They are aggregated in
memory and flushed every five seconds and at graceful shutdown. A crash can lose
the unflushed tail. External HTTPS tunnels count connections, not individual
encrypted HTTP requests; status inside the tunnel cannot be inspected.
Environment-only proxy traffic is not stored per proxy in PostgreSQL.
Checks use https://ipinfo.io/json and store observed IP, country and HTTP duration.

yt-dlp download mode uses media; metadata-only mode uses scraper. The temporary
loopback relay hides upstream credentials from process arguments, pins each
destination and retains the original platform. Chromium fallback is disabled
when a scraper proxy is configured because its encrypted subresources cannot be
separated safely without TLS interception. MTProto and local AI are independent.

API: existing admin_proxies/admin_proxy_import/admin_proxy_update/admin_proxy_delete/
admin_proxy_check actions remain. REST aliases GET/POST /api/admin/proxies,
PUT/PATCH/DELETE /api/admin/proxies/{id}, POST /api/admin/proxies/{id}/check
share the same owner check and X-Posta mutation header.

## Compression and traffic accounting

The scraper transport negotiates gzip, Brotli and Zstandard and streams
decoded content without adding per-response, per-tunnel or downloader
byte caps. The existing per-parser safety policies remain in force.
Traffic counters are informational and do not enforce a prepaid package
limit; the provider's actual allowance remains authoritative. Media uses
the separate media pool. The application still closes unused retry bodies
and does not route known media through the scraper pool.
