#!/usr/bin/env bash
set -euo pipefail

repo="$(git rev-parse --show-toplevel)"
tmp="$(mktemp -d)"
trap 'git -C "$repo" worktree remove --force "$tmp/original" 2>/dev/null || true; rm -rf "$tmp"' EXIT
tag="${1:-v1.9.4.1}"
base="$(git -C "$repo" rev-parse "${tag}^{commit}")"
case "$tag" in
    v1.9.4.1) test "$base" = 66678e38f380f4f6121b8bea1dd7a32882854ac9 ;;
    v1.10.0-rc.1)
        test "$base" = 844715501c484ce303b231015b8875372eea909d
        export VPNUI_API_CONTRACT_RC=1
        ;;
    *) printf 'No reference commit is pinned for %s\n' "$tag" >&2; exit 1 ;;
esac
git -C "$repo" worktree add --quiet --detach "$tmp/original" "$base"
cp "$repo/web/controller/legacy_contract_test.go" "$tmp/original/web/controller/"
export VPNUI_LOG_FOLDER="$tmp/logs"
(cd "$tmp/original" && VPNUI_API_CONTRACT_OUT="$tmp/original.json" go test ./web/controller -run '^TestLegacyHTTPContractFixture$' -count=1)
(cd "$repo" && VPNUI_API_CONTRACT_OUT="$tmp/candidate.json" go test ./web/controller -run '^TestLegacyHTTPContractFixture$' -count=1)
python3 - "$tmp/original.json" "$tmp/candidate.json" "$tag" <<'PY'
import json
import sys
import difflib

original, actual = [json.load(open(name)) for name in sys.argv[1:3]]
if original != actual:
    before, after = [json.dumps(value, indent=2, sort_keys=True).splitlines(keepends=True)
                     for value in (original, actual)]
    sys.stdout.writelines(difflib.unified_diff(before, after, sys.argv[3], "candidate"))
    raise SystemExit(1)
print(f"Matched {len(actual)} HTTP and session observations against {sys.argv[3]}.")
PY
