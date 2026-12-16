#!/usr/bin/env bash
# Upgrade an existing amd64 installation only. No account data is transferred.
set -euo pipefail
umask 077
expected=ddba525a8a0802f0506f452dc2f4cea9ff56014b801175979de83fcd328a9e53
core_expected=8995e6c64d1c91ddd6af71f01722455dcf68a37f71baf6b2525ce193917a545e
dir=/opt/stargate-ui
bin="$dir/stargate-ui-amd64"
db="$dir/stargate-ui.db"
[[ $(id -u) == 0 && $(uname -m) == x86_64 ]] || { echo "Run as root on Linux amd64" >&2; exit 1; }
[[ -x "$bin" && -f "$db" ]] || { echo "Existing installation required" >&2; exit 1; }
systemctl is-active --quiet stargate-ui || { echo "Existing service must be active" >&2; exit 1; }
command -v python3 >/dev/null
command -v sha256sum >/dev/null
tmp=$(mktemp -d)
staged="$dir/.stargate-ui-shared-test.new"
b="/root/vpnui-domain-deploy/shared-70a0e09-$(date -u +%Y%m%dT%H%M%SZ)-$$"
cleanup(){ rm -rf "$tmp"; rm -f "$staged"; }
trap cleanup EXIT
if [[ $# == 1 ]]; then
 cp -- "$1" "$tmp/panel"
elif [[ $# == 0 ]]; then
 echo "Fetching verified test binary from the existing build server. SSH authentication may be required."
 scp -p root@77.90.11.183:/root/vpnui-origin-build/stargate-ui-shared "$tmp/panel"
else
 echo "Usage: $0 [local-test-binary]" >&2; exit 1
fi
echo "$expected  $tmp/panel" | sha256sum -c
mkdir -p "$b"
cp -p "$bin" "$b/stargate-ui-amd64"
if [[ -f "$dir/bin/xray-linux-amd64" ]]; then cp -p "$dir/bin/xray-linux-amd64" "$b/xray-linux-amd64"; fi
cp "$tmp/panel" "$staged"
chmod --reference="$bin" "$staged"
chown --reference="$bin" "$staged"
rollback(){
 rc=$?
 trap - ERR
 echo "Upgrade failed; restoring previous executable from $b" >&2
 systemctl stop stargate-ui || true
 cp -p "$b/stargate-ui-amd64" "$staged"
 mv -f "$staged" "$bin"
 if [[ -f "$b/xray-linux-amd64" ]]; then cp -p "$b/xray-linux-amd64" "$dir/bin/xray-linux-amd64"; fi
 systemctl start stargate-ui || true
 exit "$rc"
}
trap rollback ERR
systemctl stop stargate-ui
python3 - "$db" "$b/stopped.db" <<'PY'
import sqlite3,sys
src=sqlite3.connect(sys.argv[1])
dst=sqlite3.connect(sys.argv[2])
src.backup(dst)
assert dst.execute("PRAGMA integrity_check").fetchone()[0]=="ok"
dst.close();src.close()
PY
mv -f "$staged" "$bin"
systemctl start stargate-ui
healthy=0
for ((i=0;i<45;i++)); do
 if systemctl is-active --quiet stargate-ui && [[ -f "$dir/bin/xray-linux-amd64" ]] && [[ $(sha256sum "$dir/bin/xray-linux-amd64" | cut -d' ' -f1) == "$core_expected" ]] && pgrep -x xray-linux-amd6 >/dev/null && "$bin" ctl ping >/dev/null 2>&1; then healthy=1; break; fi
 sleep 1
done
[[ "$healthy" == 1 ]]
echo "$expected  $bin" | sha256sum -c
python3 - "$db" <<'PY'
import sqlite3,sys
c=sqlite3.connect("file:"+sys.argv[1]+"?mode=ro",uri=True)
assert c.execute("PRAGMA quick_check").fetchone()[0]=="ok"
c.close()
PY
trap - ERR
echo "Installed test build 70a0e09 successfully. Backup: $b"
systemctl show stargate-ui -p ActiveState -p MainPID -p NRestarts
