# Proxy routing

## Administration

Open **Админка → Прокси**. Add one or several URLs, one per line:

```
http://user:password@proxy.example:8080
https://proxy.example:443
socks5://user:password@proxy.example:1080
```

These are examples, not working proxies. Percent-encode reserved characters in credentials.
Assign platform scopes. Specific scopes override `all`; the Russian environment gateway
is the last candidate for dzen, ok, vk and max. Without a matching rule traffic is direct.
Disabled proxies do not participate. If a configured pool is unavailable the request
fails closed rather than silently switching to the server's IP.

The existing secret key encrypts the entire URL with row-specific associated data.
Only the endpoint without user info, name, scopes and health data are returned by
the admin API. The list is cached for 30 seconds; changes invalidate the cache immediately.
Proxy checks contact https://ipwho.is/ through the selected proxy and store the observed
external IP, country code and elapsed HTTP time (not ICMP ping). A healthy check does
not guarantee the target platform is accessible.

## Environment fallback

Optionally add `POSTA_RU_PROXY_URL` to /etc/posta/posta.env and restart the service.
The value is read from the same configuration loader as OpenRouter. The installer
preserves the fallback when regenerating the environment file. Do not commit credentials.
The administrator UI needs no restart.

## Transport

- HTTP/HTTPS proxy: CONNECT to a validated public IPv4 address. HTTPS proxies use TLS
  with certificate validation; the destination still uses its own original hostname.
- SOCKS5: x/net/proxy with context cancellation and optional username/password.
- GET/HEAD: round-robin, at most three candidates per request, bounded by the original deadline.
  An additional leased autopilot request consumes the existing network budget.
  Transport failures and HTTP 403/429/407 are recorded; a proxy is cooled down per scope.
  An explicit Retry-After on HTTP 429 is returned to the caller, not retried through another IP.
- POST and other mutations: no automatic replay. Existing uncertain-publication handling
  is preserved.
- Untrusted public URLs still use local DNS validation and address pinning. This also means
  a domain that does not resolve locally cannot be accessed solely via remote DNS.
- OpenRouter, the configured site itself, local models and login/OAuth endpoints stay outside
  the automatic routing rules. Separate MTProto and LLM clients are not changed.

## Integration map

`internal/posta/http.go` — HTTPGet, HTTPPost, FetchPublic (including RSS and media).
`internal/posta/network_transport.go` — publication and API clients using the App context.
`internal/posta/network_token_adapters.go`, `network_oauth_adapters.go`,
`max_bot.go`, `facebook_publish.go`, `threads_publish.go`, `instagram_publish.go`
and platform read adapters — supply the App manager to the shared network transport.
`internal/posta/video.go`, `telegram_prepare.go`, `telegram.go` — HTTP media and bot API.
`internal/posta/proxy_relay.go`, `ytdlp.go`, `social_public.go` — disposable loopback HTTP
gateway for external programs. Only the local address appears in process arguments.
Each destination is independently validated; Chromium remains restricted to its platform.
A CONNECT tunnel cannot inspect the encrypted HTTP status inside an external program;
those tools retain their own application-level error handling. Network connect failures
can fail over before opening a tunnel. Unsupported subprocesses and MTProto do not
automatically inherit routing.

## API

All endpoints are owner-only and mutations require the normal X-Posta header.

- GET admin_proxies
- POST admin_proxy_import: {urls, name, platforms}
- POST admin_proxy_update: {id, name, enabled, platforms}
- POST admin_proxy_delete: {id}
- POST admin_proxy_check: {id}

The migration is internal/db/migrations/0050_proxies.sql and follows the existing startup
migration and backup mechanism.
