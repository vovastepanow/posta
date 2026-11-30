# Development and production deployment

- `main`: production (posta.rocks). Existing cron and CI gating remain unchanged.
- `development`: local test installation, independent database, secrets and data.
- Both branches run Go and editor-browser CI; deployment selects only a successful
  push of its own branch and uses the existing append-only migration guard.
- Production-specific live SEO and scheduled audits keep their original triggers.

## Switch the existing local installation once

First allow the normal main updater to install the branch-aware updater.
On the LOCAL machine only, as the same non-root user that owns the existing cron:

```bash
cd /var/www/html/posta && bash deploy/switch-development.sh --local
```

The script holds the same deployment lock, checks the deployed revision,
refuses dirty/diverged checkouts and pending migrations, switches without
moving HEAD, then saves `development` in `~/.posta-auto-update-branch`.
The existing cron stays in place. If the branch-aware updater is not yet
installed, or CI is in progress, retry after the current update finishes.
Do not run the switch script on production. There is no automatic database
copying or credential transfer between environments.

Check with `git branch --show-current`, `cat ~/.posta-auto-update-branch`
and `tail -n 30 ~/posta-auto-update.log`.

## Release workflow

Commit experiments and fixes to development. After local and CI checks,
review the diff and open a PR from development to main. Merge only tested
changes. The production updater will still wait for main CI, not development CI.
Keep development synchronized with main after releases (fast-forward when
possible); never rewrite deployed history or edit an applied migration.

Development binaries and checkouts use direct external networking, regardless of saved proxy rows or credentials. Localhost/POSTA_DEV also selects direct mode. Production keeps its configured scraper and media pools. POSTA_PROXY_MODE=direct explicitly disables proxy use. The loopback relay for external tools is retained as a public-address safety boundary; it does not connect to a paid upstream in development.

## Local search verification

Open Administration → Diagnostics. The snapshot reports database status, public index counts, worker liveness, direct mode, and observed proxy counters. Enter a public search query and run the live probe to inspect source and post adapters, ranked candidates, and a lexical/media-index sample. The probe does not run the editorial classifier or admit posts; copy its JSON for independent review. The live CI test uses the same probe with a disposable database and no paid model keys. A network failure or empty ranked result is reported as a failure, not silently counted as a pass.
