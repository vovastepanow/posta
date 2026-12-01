#!/bin/sh
# One-time administrator setup for a deployment account. Unlike sudo, the
# resulting systemd authorization also works for clients with NoNewPrivileges.
set -eu

print_only=false
if [ "${1:-}" = --print-rule ]; then
    print_only=true
    shift
fi
account="${1:-${SUDO_USER:-}}"
[ "$#" -le 1 ] || { echo "Usage: $0 [--print-rule] USER" >&2; exit 1; }
case "$account" in
    ''|*[!A-Za-z0-9_.-]*) echo "Specify a deployment username, for example v0v4." >&2; exit 1 ;;
esac
account_uid="$(id -u "$account")"
[ "$account_uid" != 0 ] || { echo "Specify a non-root deployment account." >&2; exit 1; }

print_rule() {
    cat <<EOF
// Managed by Posta: authorize only this account's restart of this service.
polkit.addRule(function(action, subject) {
    if (subject.user === "$account" &&
        action.id === "org.freedesktop.systemd1.manage-units" &&
        action.lookup("unit") === "posta.service" &&
        action.lookup("verb") === "restart") {
        return polkit.Result.YES;
    }
});
EOF
}

if [ "$print_only" = true ]; then
    print_rule
    exit 0
fi
[ "$(id -u)" = 0 ] || { echo "Run once from an administrator terminal: sudo sh $0 $account" >&2; exit 1; }
command -v pkaction >/dev/null || { echo "polkit is not installed." >&2; exit 1; }
systemctl cat posta.service >/dev/null
rules_dir=/etc/polkit-1/rules.d
[ -d "$rules_dir" ] || install -d -o root -g root -m 0755 "$rules_dir"
rule_tmp="$(mktemp "$rules_dir/.posta-restart.XXXXXX")"
trap 'rm -f "$rule_tmp"' EXIT HUP INT TERM
print_rule > "$rule_tmp"
chown root:root "$rule_tmp"
chmod 0644 "$rule_tmp"
mv -f "$rule_tmp" "$rules_dir/49-posta-restart.rules"
# polkit watches rules.d and reloads rules automatically. The first restart is
# performed by this administrator; subsequent restarts need no elevation.
systemctl --no-ask-password restart posta.service
systemctl is-active --quiet posta.service
printf 'Installed restart permission for %s; posta.service is active.\n' "$account"
printf 'Future command: systemctl --no-ask-password restart posta.service\n'
