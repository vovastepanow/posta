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

## Traffic limits

The metered scraper transport negotiates gzip, Brotli and Zstandard. It
preserves the caller's decoded response size limit (up to 64 MiB), with
1 MiB of encoded-body headroom and 8 MiB of tunnel headroom across retries.
RSS and individual API callers retain their smaller existing limits.
An external metadata downloader invocation shares a 64 MiB tunnel budget.
These are upper bounds, not preallocated response buffers or target sizes.

An owner can associate proxies with a shared cumulative prepaid traffic
quota in Administration → Proxies → Traffic limit. The group is persisted in
PostgreSQL. Each metered connection reserves a bounded allowance atomically,
then returns unused bytes on close. A crashed process or failed refund keeps
the reservation charged, favoring a conservative stop rather than an overrun.
All proxies with the same group share the same limit. Increase the cumulative
limit after buying more traffic; there is no automatic monthly reset. Provider
handshakes and usage from outside Posta are not included, so reserve headroom
against the provider's actual invoice. A quota-exhausted proxy is not treated
as a failed network endpoint. Media proxies without a configured quota are
not subject to these scraper limits.
