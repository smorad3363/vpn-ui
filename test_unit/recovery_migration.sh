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
