#!/usr/bin/env bash
# Explicitly run on the local test machine, never the production host.
set -Eeuo pipefail
fail() { printf 'ERROR: %s\n' "$*" >&2; exit 1; }
[ "${1:-}" = --local ] && [ "$#" -eq 1 ] || fail "Run only on the local machine: bash deploy/switch-development.sh --local"
[ "$(id -u)" -ne 0 ] || fail "Run as the normal deployment user, not root."
APP="${POSTA_DEPLOY_DIR:-/var/www/html/posta}"
cd "$APP"
[ -d .git ] || fail "Not a Posta checkout."
case "$(git remote get-url origin)" in
    https://github.com/vovastepanow/posta.git|https://github.com/vovastepanow/posta|git@github.com:vovastepanow/posta.git) ;;
    *) fail "Unexpected origin." ;;
esac
exec 9>"$HOME/.posta-auto-update.lock"
flock -n 9 || fail "An update is in progress; rerun when it finishes."
[ ! -e "$HOME/.posta-auto-update-migration-pending" ] || fail "A migration deployment is pending; resolve it first."
git diff --quiet && git diff --cached --quiet || fail "Tracked changes exist; refusing to overwrite."
current="$(git rev-parse HEAD)"
branch="$(git branch --show-current)"
case "$branch" in main|development) ;; *) fail "Expected main or development." ;; esac
# Switching before this shared updater is installed would strand the old
# cron script on a branch it does not understand.
git show HEAD:deploy/auto-update.sh | grep 'deployment_branch "' >/dev/null || fail "First let the normal main updater deploy the branch-aware updater."
[ "$(cat "$HOME/.posta-auto-update-deployed" 2>/dev/null || true)" = "$current" ] || fail "Current revision is not confirmed deployed; let the normal updater finish."
git fetch --quiet origin refs/heads/development:refs/remotes/origin/development
git merge-base --is-ancestor "$current" refs/remotes/origin/development || fail "Local revision is not an ancestor of development; manual review required."
if [ "$branch" = main ] && git show-ref --verify --quiet refs/heads/development; then
    [ "$(git rev-parse refs/heads/development)" = "$current" ] || fail "A different local development branch already exists; refusing to replace it."
fi
config="$HOME/.posta-auto-update-branch"
umask 077
tmp="$(mktemp "$HOME/.posta-auto-update-branch.XXXXXX")"
trap 'rm -f -- "$tmp"' EXIT
printf 'development\n' > "$tmp"
if [ "$branch" = main ]; then
    if git show-ref --verify --quiet refs/heads/development; then
        git switch development
    else
        # Start from the deployed revision, not the remote tip. The updater
        # must account for every intervening migration and build the binary.
        git switch -c development
    fi
fi
if ! mv -f -- "$tmp" "$config"; then
    if [ "$branch" = main ]; then git switch main || true; fi
    fail "Could not persist branch selection."
fi
git branch --set-upstream-to=origin/development development
printf 'Local updater now follows development. Current deployed commit: %s\n' "$current"
printf 'The existing 3-minute cron will apply green development revisions.\n'
printf 'Log: %s/posta-auto-update.log\n' "$HOME"
