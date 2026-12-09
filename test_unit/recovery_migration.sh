#!/usr/bin/env bash
# Run only on a disposable GitHub-hosted VM.
set -euo pipefail
test "${GITHUB_ACTIONS:-}" = true
root="$(pwd)"
tmp="$(mktemp -d)"
cleanup() {
  for pid_file in "$tmp/client.pid" "$tmp/new-client.pid" "$tmp/udp-client.pid"; do
    if sudo test -f "$pid_file"; then sudo kill "$(sudo cat "$pid_file")" || true; fi
  done
  sudo systemctl stop stargate-ui || true
  git worktree remove --force "$tmp/old" || true
  rm -rf "$tmp"
}
trap cleanup EXIT
exe=/opt/stargate-ui/stargate-ui-amd64
sudo install -D -m755 build/out/stargate-ui-amd64 "$exe"
sudo "$exe" --random --systemd >"$tmp/setup.log"
git worktree add --quiet --detach "$tmp/old" v1.10.0-rc.3
cp test_unit/recovery_migration_fixture.go.txt "$tmp/old/web/service/migration_fixture_test.go"
(cd "$tmp/old" && MIGRATION_FIXTURE="$tmp" go test ./web/service -run '^TestExportPreviousRelease$' -count=1)
recovery=/opt/stargate-ui/recovery
restore_upload() {
  sudo "$exe" recovery uploaded "$1" >"$tmp/restore.log" || { tail -30 "$tmp/restore.log"; return 1; }
  sudo jq -e '.state == "restored"' "$recovery/upload-result.json"
  test ! -d "$(dirname "$1")"
}
sudo install -D -m600 "$tmp/previous.zip" "$recovery/web-upload-single/previous.zip"
restore_upload "$recovery/web-upload-single/previous.zip"

python3 - "$tmp" <<'PY'
from hashlib import sha256
from pathlib import Path
import json
import sys

root = Path(sys.argv[1])
data = (root / "previous.zip").read_bytes()
manifest = {"id": "fixture", "displayName": "previous", "zip": True, "parts": []}
part_size = min(45 * 2**20, (len(data) + 1) // 2)
for i, offset in enumerate(range(0, len(data), part_size), 1):
    part = data[offset:offset + part_size]
    name = f"{i:03d}_previous.zip.{i:03d}"
    (root / name).write_bytes(part)
    manifest["parts"].append({"name": name, "size": len(part), "sha256": sha256(part).hexdigest()})
(root / "previous.parts.json").write_text(json.dumps(manifest))
PY
sudo install -d -m700 "$recovery/web-upload-multipart"
sudo install -m600 "$tmp"/*_previous.zip.* "$tmp/previous.parts.json" "$recovery/web-upload-multipart/"
restore_upload "$recovery/web-upload-multipart/previous.parts.json"
connect_profile() {
  local profile="$1" log="$2" pid="$3"
  sudo "$root/backend/bin/amd64/openvpn" --config "$profile" --route-nopull --ifconfig-noexec --log "$log" --writepid "$pid" --daemon
  for attempt in $(seq 1 60); do
    if sudo grep -q 'Initialization Sequence Completed' "$log"; then return 0; fi
    sleep 1
  done
  sudo tail -35 "$log"
  sudo journalctl -u stargate-ui -n 40 --no-pager
  return 1
}
connect_profile "$tmp/original.ovpn" "$tmp/client.log" "$tmp/client.pid"

# Add another account via the installed panel while the restored tunnel is up.
port="$(sudo "$exe" info --get port)"
base="$(sudo "$exe" info --get webBasePath)"
panel="http://127.0.0.1:$port$base"
curl -fsS --max-time 10 -c "$tmp/cookies" -H 'X-Requested-With: XMLHttpRequest' \
  --data 'username=migration-admin&password=migration-admin-fixture' "${panel}login" | jq -e '.success'
api="${panel}panel/api/inbounds"
inbound="$(curl -fsS --max-time 10 -b "$tmp/cookies" -H 'X-Requested-With: XMLHttpRequest' "$api/list" \
  | jq -er '.obj[]|select(.protocol=="openvpn" and .port==21471)|.id')"
main_pid="$(systemctl show -p MainPID --value stargate-ui)"
openvpn_pid="$(pgrep -P "$main_pid" -f "openvpn.*server-$inbound/server-tcp.conf")"
xray_pid="$(pgrep -P "$main_pid" -f 'xray-linux-amd64 -c ')"
curl -fsS --max-time 20 -b "$tmp/cookies" -H 'X-Requested-With: XMLHttpRequest' \
  --data-urlencode "id=$inbound" \
  --data-urlencode 'settings={"clients":[{"id":"migration-next","password":"fixture-next","email":"migration-next","enable":true}]}' \
  "$api/addClient" | jq -e '.success'

sed -e 's/^migration$/migration-next/' -e 's/^fixture-only$/fixture-next/' \
  "$tmp/original.ovpn" > "$tmp/new.ovpn"
connect_profile "$tmp/new.ovpn" "$tmp/new-client.log" "$tmp/new-client.pid"
status="/var/run/openvpn/status-$inbound-tcp.log"
for attempt in $(seq 1 12); do
  if sudo grep -q $'^CLIENT_LIST\tmigration\t' "$status" && sudo grep -q $'^CLIENT_LIST\tmigration-next\t' "$status"; then break; fi
  sleep 1
done
sudo grep -q $'^CLIENT_LIST\tmigration\t' "$status"
sudo grep -q $'^CLIENT_LIST\tmigration-next\t' "$status"
test "$openvpn_pid" = "$(pgrep -P "$main_pid" -f "openvpn.*server-$inbound/server-tcp.conf")"
test "$xray_pid" = "$(pgrep -P "$main_pid" -f 'xray-linux-amd64 -c ')"
test "$(sudo grep -c 'Initialization Sequence Completed' "$tmp/client.log")" = 1
echo 'Both OpenVPN clients are connected to the original OpenVPN and Xray processes.'

# The merged panel-only UDP path must produce a usable personal profile while
# existing API consumers still receive a generic TCP profile and no UDP profile.
udp="${panel}panel/openvpn/$inbound/udp"
curl -fsS --max-time 10 -b "$tmp/cookies" -H 'X-Requested-With: XMLHttpRequest' \
  --data 'enable=true' "$udp/status" | jq -e '.success'
curl -fsS --max-time 10 -b "$tmp/cookies" -H 'X-Requested-With: XMLHttpRequest' \
  "$api/$inbound/ovpn/udp" | jq -e '.success == false'
curl -fsS --max-time 10 -b "$tmp/cookies" -H 'X-Requested-With: XMLHttpRequest' \
  "$api/$inbound/ovpn/tcp" -o "$tmp/generic.ovpn"
grep -Fxq 'auth-user-pass' "$tmp/generic.ovpn"
curl -fsS --max-time 20 -b "$tmp/cookies" -H 'X-Requested-With: XMLHttpRequest' \
  --data-urlencode "id=$inbound" \
  --data-urlencode 'settings={"clients":[{"id":"migration-udp","password":"fixture-udp","email":"migration-udp","enable":true}]}' \
  "$api/addClient" | jq -e '.success'
curl -fsS --max-time 10 -b "$tmp/cookies" -H 'X-Requested-With: XMLHttpRequest' \
  "$udp?email=migration-udp" -o "$tmp/udp.ovpn"
grep -Fxq 'proto udp' "$tmp/udp.ovpn"
grep -Fxq '<auth-user-pass>' "$tmp/udp.ovpn"
connect_profile "$tmp/udp.ovpn" "$tmp/udp-client.log" "$tmp/udp-client.pid"
test "$openvpn_pid" = "$(pgrep -P "$main_pid" -f "openvpn.*server-$inbound/server-tcp.conf")"
echo 'The panel-only UDP profile connects with its inline credentials and the original TCP daemon remains running.'
