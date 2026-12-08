#!/usr/bin/env bash
# Run only on a disposable GitHub-hosted VM.
set -euo pipefail
test "${GITHUB_ACTIONS:-}" = true
root="$(pwd)"
tmp="$(mktemp -d)"
trap 'sudo systemctl stop stargate-ui || true; git worktree remove --force "$tmp/old" || true; rm -rf "$tmp"' EXIT
exe=/opt/stargate-ui/stargate-ui-amd64
sudo install -D -m755 build/out/stargate-ui-amd64 "$exe"
sudo "$exe" --random --systemd >"$tmp/setup.log"
git worktree add --quiet --detach "$tmp/old" v1.10.0-rc.3
cp test_unit/recovery_migration_fixture.go.txt "$tmp/old/web/service/migration_fixture_test.go"
(cd "$tmp/old" && MIGRATION_FIXTURE="$tmp" go test ./web/service -run '^TestExportPreviousRelease$' -count=1)
sudo "$exe" recovery restore --installed --bundle "$tmp/previous.zip" >"$tmp/restore.log" || { tail -30 "$tmp/restore.log"; exit 1; }
log="$tmp/client.log"
sudo "$root/backend/bin/amd64/openvpn" --config "$tmp/original.ovpn" --route-nopull --ifconfig-noexec --log "$log" --writepid "$tmp/client.pid" --daemon
for attempt in $(seq 1 80); do
  if sudo grep -q 'Initialization Sequence Completed' "$log"; then
    sudo kill "$(sudo cat "$tmp/client.pid")"
    exit 0
  fi
  sleep 1
done
sudo tail -35 "$log"
sudo journalctl -u stargate-ui -n 40 --no-pager
exit 1
