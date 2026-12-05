#!/usr/bin/env bash
set -euo pipefail

repo="$(git rev-parse --show-toplevel)"
tmp="$(mktemp -d)"
trap 'git -C "$repo" worktree remove --force "$tmp/original" 2>/dev/null || true; rm -rf "$tmp"' EXIT
base="$(git -C "$repo" rev-parse v1.9.4.1^{commit})"
test "$base" = 66678e38f380f4f6121b8bea1dd7a32882854ac9
git -C "$repo" worktree add --quiet --detach "$tmp/original" "$base"
cp "$repo/web/controller/legacy_contract_test.go" "$tmp/original/web/controller/"
export VPNUI_LOG_FOLDER="$tmp/logs"
(cd "$tmp/original" && VPNUI_API_CONTRACT_OUT="$tmp/original.json" go test ./web/controller -run '^TestLegacyHTTPContractFixture$' -count=1)
(cd "$repo" && VPNUI_API_CONTRACT_OUT="$tmp/candidate.json" go test ./web/controller -run '^TestLegacyHTTPContractFixture$' -count=1)
python3 - "$tmp/original.json" "$tmp/candidate.json" <<'PY'
import json
import sys
import difflib

original, actual = [json.load(open(name)) for name in sys.argv[1:]]
if original != actual:
    before, after = [json.dumps(value, indent=2, sort_keys=True).splitlines(keepends=True)
                     for value in (original, actual)]
    sys.stdout.writelines(difflib.unified_diff(before, after, "v1.9.4.1", "candidate"))
    raise SystemExit(1)
print(f"Matched {len(actual)} legacy HTTP and session observations.")
PY
