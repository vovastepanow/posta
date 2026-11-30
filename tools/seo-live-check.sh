#!/usr/bin/env bash
# Read-only public checks; no credentials, no cookies, no guest sessions.
set -u
base=https://posta.rocks
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
fail=0
check() {
  local url="$1" agent="$2" code
  if ! code=$(curl -sS --connect-timeout 8 --max-time 25 -A "$agent" -D "$tmp/headers" -o "$tmp/body" -w '%{http_code} %{time_starttransfer} %{time_total} %{size_download}' "$url"); then
    echo "ERROR $url ($agent): DNS/TLS/HTTP transport"; fail=1; return 1
  fi
  echo "$url ($agent): status/TTFB/total/bytes $code"
  if [[ ${code%% *} != 200 ]]; then fail=1; return 1; fi
  if grep -Ei '^X-Robots-Tag:.*(noindex|none)' "$tmp/headers"; then fail=1; return 1; fi
  if grep -qi '^Set-Cookie:' "$tmp/headers"; then echo 'Unexpected session cookie on public page'; fail=1; return 1; fi
}
# Diagnose the served frontend independently of the current checkout.
# Only public revision and boolean markers are printed; no HTML or cookies.
echo 'Running server revision:'
curl -sS --connect-timeout 8 --max-time 20 -H 'Cache-Control: no-cache' "$base/server-version" | head -c 200 || true
echo
for asset in / /js/account.js /js/public-entry.js /css/app.css; do
  if curl -fsS --connect-timeout 8 --max-time 20 -H 'Cache-Control: no-cache' "$base$asset" -o "$tmp/asset"; then
    echo "$asset: bytes=$(wc -c < "$tmp/asset")"
    for marker in 'Новый вход для этого профиля' 'data-profile-auth' 'profile-modal-2' 'dark-boot-1' 'posta-spin' 'auth-dialog-5'; do
      if grep -Fq "$marker" "$tmp/asset"; then echo "  marker present: $marker"; fi
    done
  else
    echo "$asset: unavailable"
  fi
done
if check "$base/" 'Posta SEO diagnostics'; then
  grep -Fq 'rel="canonical" href="https://posta.rocks/"' "$tmp/body" || { echo 'Missing homepage canonical (possibly old deployment)'; fail=1; }
  grep -qi '<h1>' "$tmp/body" || { echo 'Missing homepage H1'; fail=1; }
fi
if check "$base/robots.txt" 'Posta SEO diagnostics'; then
  grep -Fq "Sitemap: $base/sitemap.xml" "$tmp/body" || { echo 'Missing sitemap directive'; fail=1; }
  if grep -Eq '^Disallow:[[:space:]]*/[[:space:]]*$' "$tmp/body"; then echo 'Root crawl restriction found'; fail=1; fi
fi
if check "$base/sitemap.xml" 'Posta SEO diagnostics'; then
  grep -qi '^Content-Type:.*xml' "$tmp/headers" || { echo 'Wrong sitemap content type'; fail=1; }
  cp "$tmp/body" "$tmp/sitemap"
  mapfile -t urls < <(grep -oE '<loc>https://posta\.rocks/[^<]*</loc>' "$tmp/sitemap" | sed -e 's#<loc>##' -e 's#</loc>##')
  if (( ${#urls[@]} < 10 )); then echo 'Missing expected public pages or old deployment'; fail=1; fi
  for url in "${urls[@]}"; do
    for agent in 'Posta SEO diagnostics' 'Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)' 'Mozilla/5.0 (compatible; YandexBot/3.0; +http://yandex.com/bots)'; do
      if check "$url" "$agent"; then
        grep -Fq "rel=\"canonical\" href=\"$url\"" "$tmp/body" || { echo 'Missing or incorrect canonical'; fail=1; }
        grep -qi '<h1>' "$tmp/body" || { echo 'Missing H1'; fail=1; }
      fi
    done
  done
fi
for url in http://posta.rocks/ https://www.posta.rocks/; do
  echo "Redirect check: $url"
  if result=$(curl -sS -L --max-redirs 5 --connect-timeout 8 --max-time 25 -o /dev/null -w '%{http_code} %{url_effective}' "$url"); then
    echo "$result"
    if [[ "$result" != "200 $base/" ]]; then echo 'Canonical redirect not confirmed'; fail=1; fi
  else fail=1; fi
done
exit "$fail"
