#!/usr/bin/env bash
# CI-only: cache compiled dependencies, never the final panel or test results.
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p .ci-cache corebundle/core/amd64 backend/bin/amd64

core=corebundle/core/amd64/xray
backend=backend/bin/amd64
geo=corebundle/core
native_files=(xl2tpd xl2tpd-control openvpn pptpd pptpctrl ocserv ocserv-worker occtl telemt pptp openconnect vpnc-script sstp-pppd-plugin.so pppd-bundle.tgz libreswan-bundle.tgz accel-ppp-bundle.tgz sstpc-bundle.tgz strongswan-bundle.tgz)
geo_files=(geoip.dat geosite.dat geoip_IR.dat geosite_IR.dat geoip_RU.dat geosite_RU.dat geo.stamp)

manifest() {
    local dir="$1"; shift
    local f
    for f in "$@"; do
        [[ -s "$dir/$f" && ! -L "$dir/$f" ]] || return 1
        sha256sum "$dir/$f" || return 1
    done
}
valid() {
    local saved="$1"; shift
    [[ -s "$saved" ]] || return 1
    local actual
    actual="$(manifest "$@")" || return 1
    [[ "$actual" == "$(cat "$saved")" ]]
}
save() {
    local target="$1"; shift
    manifest "$@" > "$target.tmp"
    mv "$target.tmp" "$target"
}
build_core() {
    if valid .ci-cache/core.sha256 corebundle/core/amd64 xray && [[ -x "$core" ]]; then
        echo "Xray: verified cache hit"
    else
        echo "Xray: rebuilding missing or invalid cache"
        CORE_SKIP_GEO=1 CORE_FORCE=1 bash build/core/build.sh amd64
        save .ci-cache/core.sha256 corebundle/core/amd64 xray
    fi
    [[ -x "$core" ]]
    "$core" version
}
build_native() {
    if valid .ci-cache/backend.sha256 "$backend" "${native_files[@]}" &&
        [[ -x "$backend/openvpn" ]] &&
        [[ "$("$backend/openvpn" --version 2>&1 || true)" == *"[LZO]"*"[LZ4]"* ]]; then
        echo "Native bundle: verified cache hit"
    else
        echo "Native bundle: rebuilding missing or invalid cache"
        bash build/backend/build.sh amd64
        save .ci-cache/backend.sha256 "$backend" "${native_files[@]}"
    fi
}
build_geo() {
    if ! valid .ci-cache/geo.sha256 "$geo" "${geo_files[@]}"; then
        echo "Geo: clearing invalid cache"
        local f
        for f in "${geo_files[@]}"; do rm -f "$geo/$f"; done
    else
        # The cache archive may not preserve the source timestamps.
        local name stamp
        while IFS=$'\t' read -r name stamp; do
            case "$name" in
                geoip.dat|geosite.dat|geoip_IR.dat|geosite_IR.dat|geoip_RU.dat|geosite_RU.dat)
                    [[ "$stamp" =~ ^[0-9]+$ ]] && touch -d "@$stamp" "$geo/$name" ;;
            esac
        done < "$geo/geo.stamp"
    fi
    GEO_ONLY=1 bash build/core/build.sh amd64
    save .ci-cache/geo.sha256 "$geo" "${geo_files[@]}"
}

# Distinct output locations; wait for every child even if one fails.
build_core > .ci-cache/core.log 2>&1 & core_pid=$!
build_native > .ci-cache/backend.log 2>&1 & backend_pid=$!
build_geo > .ci-cache/geo.log 2>&1 & geo_pid=$!
failed=0
for item in "core:$core_pid" "backend:$backend_pid" "geo:$geo_pid"; do
    name="${item%%:*}"
    pid="${item#*:}"
    if ! wait "$pid"; then failed=1; fi
    echo "::group::$name build"
    cat ".ci-cache/$name.log"
    echo "::endgroup::"
done
(( failed == 0 ))
valid .ci-cache/core.sha256 corebundle/core/amd64 xray
valid .ci-cache/backend.sha256 "$backend" "${native_files[@]}"
valid .ci-cache/geo.sha256 "$geo" "${geo_files[@]}"
