#!/usr/bin/env bash
# MmD
set -euo pipefail

REPO="smorad3363/vpn-ui"
ASSET="vpn-ui-amd64"
DEST_DIR="/opt/vpn-ui"
DEST="$DEST_DIR/$ASSET"
# The DEFAULT systemd unit name, and ONLY a fallback. The operator can rename the
# service from the panel (settings key systemdServiceName), and `$DEST --systemd`
# below installs the unit under THAT name — so a literal pinned here would have this
# script configure one unit and then restart another. Every systemctl call goes
# through unit_name() instead; this is what it answers with when there is no binary
# to ask yet.
UNIT_FALLBACK="vpn-ui"
# The management menu (`vpn-ui`). Installed from INSIDE the binary we just placed
# ($DEST install-menu), never curled from the repo's default branch: that would pin
# a menu from a different release than the binary it drives.
MENU="/usr/bin/vpn-ui"

# The panel keeps its SQLite DB next to the binary (exe dir). Backups go beside it.
DB="$DEST_DIR/vpn-ui.db"
BACKUP_DIR="$DEST_DIR/backups"
# Real-SSL (Let's Encrypt via acme.sh: Cloudflare DNS-01 or standalone HTTP-01).
# DEPLOY_DOMAIN / DEPLOY_EMAIL preset these for a non-interactive issuance;
# otherwise prompted. DEPLOY_CF_TOKEN (+ optional DEPLOY_WILDCARD=1) picks the
# Cloudflare path, and is read by the sourced obtain_letsencrypt_cert itself.
#
# A DEPLOY_DOMAIN holding a public IP rather than a name issues a certificate for
# that address, for a host with no domain at all. That path needs nothing new here:
# obtain_letsencrypt_cert recognises the literal and switches itself. Read its
# caveats before using it in an unattended install. The short version is that such a
# certificate lasts 160 hours rather than 90 days, so it renews every few days, and
# TCP :80 has to be reachable each time.
CERT_DIR="$DEST_DIR/cert"
DOMAIN="${DEPLOY_DOMAIN:-}"
EMAIL="${DEPLOY_EMAIL:-}"

if [[ -t 1 && -z "${NO_COLOR:-}" ]]; then
    B=$'\e[1m'; D=$'\e[2m'; R=$'\e[0m'
    BLUE=$'\e[38;5;39m'; GREEN=$'\e[38;5;114m'; RED=$'\e[38;5;203m'
    YELLOW=$'\e[38;5;221m'; TEAL=$'\e[38;5;44m'; WHITE=$'\e[1;38;5;255m'
else
    B= D= R= BLUE= GREEN= RED= YELLOW= TEAL= WHITE=
fi

# ":: text"  bold-blue header + bold-white message (pacman's step style)
msg()  { printf '%s::%s %s%s%s\n' "$B$BLUE" "$R" "$WHITE" "$*" "$R"; }
# "  -> text"  blue action arrow
act()  { printf '  %s->%s %s\n' "$BLUE" "$R" "$*"; }
ok()   { printf '  %s->%s %s%s%s\n' "$GREEN" "$R" "$GREEN" "$*" "$R"; }
warn() { printf '%swarning:%s %s\n' "$B$YELLOW" "$R" "$*" >&2; }
die()  { printf '%serror:%s %s\n'   "$B$RED" "$R" "$*" >&2; exit 1; }
hr()   { printf '%s%s%s\n' "$D" "$(printf '%.0s-' {1..60})" "$R"; }

# Byte counts the way a human reads them (one decimal from KB up). Shared by the
# live download line and its final summary, so the two can never disagree about
# units. Integer-only maths: no awk/bc dependency for something this small.
fmt_bytes() {
    local b="$1" div unit
    if   (( b >= 1073741824 )); then div=1073741824; unit=GB
    elif (( b >= 1048576    )); then div=1048576;    unit=MB
    elif (( b >= 1024       )); then div=1024;       unit=KB
    else printf '%d B' "$b"; return 0
    fi
    printf '%d.%d %s' "$(( b / div ))" "$(( b * 10 / div % 10 ))" "$unit"
}

# Compact durations for the ETA and the elapsed time: "45s", "2m07s".
fmt_time() {
    local s="$1"
    if (( s >= 60 )); then printf '%dm%02ds' "$(( s / 60 ))" "$(( s % 60 ))"
    else printf '%ds' "$s"
    fi
}

# Real-SSL (Let's Encrypt via acme.sh) lives in ONE place: obtain_letsencrypt_cert
# in vpn-ui.sh, which is sourced further below once the menu script is installed.
# It used to be defined here and copied into the menu, which is exactly how two
# acme.sh flows drift apart. Sourcing (rather than running `vpn-ui ssl`) keeps it
# in THIS shell, so its DOMAIN/EMAIL prompts fill in the variables the completion
# message below prints.

# Acquire root: re-exec through sudo when not already root, so `./deploy.sh`
# just works. If invoked piped (no script file) or without sudo, bail with
# instructions instead of failing obscurely.
if [[ $EUID -ne 0 ]]; then
    if [[ -f "$0" ]] && command -v sudo >/dev/null 2>&1; then
        exec sudo -- bash "$0" "$@"
    fi
    die "must run as root — use: sudo $0   (piped: curl -fsSL <url> | sudo bash)"
fi

# Preflight
hr
printf '%s[%sVPN-UI%s]%s deploy\n' "$B$TEAL" "$GREEN" "$TEAL" "$R"
hr

command -v systemctl >/dev/null 2>&1 || die "systemctl not found — this host isn't running systemd."

arch="$(uname -m)"
[[ "$arch" == "x86_64" || "$arch" == "amd64" ]] || \
    die "unsupported architecture: $arch (amd64 required)"

# Fresh install vs in-place update: an already-installed binary means UPDATE. On
# update we must NOT re-randomize credentials (that would lock the operator out of
# their own panel) and we snapshot the DB before the new binary can migrate it.
MODE="install"; OLD_VER=""
if [[ -e "$DEST" || -f "$DB" ]]; then
    MODE="update"
fi
if [[ -x "$DEST" ]]; then
    OLD_VER="$("$DEST" -v 2>/dev/null | tr -d '[:space:]')" || OLD_VER="unknown"
fi

# Source builds are isolated from operator checkouts and the live panel.
# All percentages are completed milestones, not fabricated time estimates.
progress() { printf '[%3d%%] %s\n' "$1" "$2"; }
BUILD_ROOT="/var/lib/vpn-ui-build"
SRC="$BUILD_ROOT/source"
GO_ROOT="$BUILD_ROOT/toolchains"
tmp=""; go_tmp=""
replaced=0; deploy_ok=0; stopped_units=()
cleanup() {
    local rc=$? u
    if (( rc != 0 && ! replaced )); then
        for u in "${stopped_units[@]}"; do
            systemctl start "$u" || warn "Could not restart previous service: $u"
        done
    elif (( rc != 0 && ! deploy_ok && replaced )); then
        warn "Deployment failed after replacement. Previous binary and database snapshot (if present): $BACKUP_DIR"
    fi
    [[ -z "$tmp" ]] || rm -f -- "$tmp"
    [[ -z "$go_tmp" ]] || rm -rf -- "$go_tmp"
    return 0
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
umask 077
install -d -m 0700 "$BUILD_ROOT" "$GO_ROOT"
command -v flock >/dev/null || die "flock (util-linux) is required."
exec 9>"$BUILD_ROOT/deploy.lock"
flock -n 9 || die "another VPN-UI installation/update is running."
unit_name() {
    local u=""
    if [[ -x "$DEST" ]]; then
        u="$("$DEST" info --get systemdUnit 2>/dev/null | tr -d '[:space:]')" || u=""
    fi
    if [[ -n "$u" ]]; then printf '%s' "$u"; else printf '%s' "$UNIT_FALLBACK"; fi
}

# Only apt-install missing capabilities. Never run a general OS upgrade.
ensure_packages() {
    (( $# )) || return 0
    if [[ "${VPNUI_APT_UPDATED:-0}" != 1 ]]; then
        apt-get update
        export VPNUI_APT_UPDATED=1
    fi
    apt-get install -y --no-install-recommends "$@"
}
hash_file() { sha256sum "$1" | cut -d' ' -f1; }
# A marker is valid only for the exact installed bytes, not just a version label.
matches_binary() {
    local manifest="$1" key="$2" binary="$3" saved_key saved_hash extra
    [[ -s "$manifest" && -x "$binary" ]] || return 1
    read -r saved_key saved_hash extra < "$manifest" || return 1
    [[ "$saved_key" == "$key" && "$saved_hash" =~ ^[0-9a-f]{64}$ ]] || return 1
    [[ "$(hash_file "$binary")" == "$saved_hash" ]]
}
save_binary_marker() {
    local manifest="$1" key="$2" binary="$3" hash
    hash="$(hash_file "$binary")" || return 1
    printf '%s %s\n' "$key" "$hash" > "$manifest.new"
    mv -f "$manifest.new" "$manifest"
}
progress 0 "Preparing $MODE"
command -v apt-get >/dev/null || die "source installer currently supports Ubuntu and Debian only."
export DEBIAN_FRONTEND=noninteractive
export GOTOOLCHAIN=local
packages=()
command -v git >/dev/null || packages+=(git)
command -v curl >/dev/null || packages+=(curl)
[[ -s /etc/ssl/certs/ca-certificates.crt ]] || packages+=(ca-certificates)
ensure_packages "${packages[@]}"
progress 10 "Source prerequisites ready"

if [[ ! -d "$SRC/.git" ]]; then
    [[ ! -e "$SRC" ]] || die "Build cache exists but is not a Git checkout: $SRC"
    git clone --progress --no-checkout --single-branch --branch main "https://github.com/$REPO.git" "$SRC"
    commit="$(git -C "$SRC" rev-parse refs/remotes/origin/main)"
else
    [[ "$(git -C "$SRC" remote get-url origin)" == "https://github.com/$REPO.git" ]] ||
        die "Unexpected origin in private build cache."
    git -C "$SRC" fetch --progress origin main
    commit="$(git -C "$SRC" rev-parse FETCH_HEAD)"
fi
ver="${commit:0:12}"
force="${VPNUI_FORCE_REBUILD:-0}"
[[ "$force" == 0 || "$force" == 1 ]] || die "VPNUI_FORCE_REBUILD must be 0 or 1."
if [[ "$force" == 0 && -s "$DB" && -x "$MENU" &&
      -s "$BUILD_ROOT/installed-menu.sha256" &&
      -z "${PANEL_TLS:-}" && -z "$DOMAIN" && -z "${DEPLOY_CF_TOKEN:-}" ]] &&
   matches_binary "$BUILD_ROOT/installed" "$commit" "$DEST" &&
   [[ "$(hash_file "$MENU")" == "$(cat "$BUILD_ROOT/installed-menu.sha256")" ]]; then
    unit="$(unit_name)"
    if ! systemctl is-active --quiet "$unit"; then
        systemctl start "$unit" || die "Existing panel could not be started."
        systemctl is-active --quiet "$unit" || die "Existing panel is not active."
    fi
    progress 100 "Already up to date ($ver); no build, install or restart needed"
    deploy_ok=1
    exit 0
fi

if [[ "$(git -C "$SRC" rev-parse HEAD 2>/dev/null || true)" != "$commit" ]] ||
   ! git -C "$SRC" diff --quiet HEAD --; then
    git -C "$SRC" checkout --detach "$commit"
fi
progress 20 "Source ready: $ver"

cached_binary="$SRC/build/out/$ASSET"
if [[ "$force" == 0 ]] && matches_binary "$BUILD_ROOT/built" "$commit" "$cached_binary"; then
    progress 70 "Verified compiled binary reused; no build prerequisites needed"
else
    packages=()
    if ! command -v gcc >/dev/null || ! command -v g++ >/dev/null ||
       ! command -v make >/dev/null || [[ ! -r /usr/include/stdio.h ]]; then
        packages+=(build-essential)
    fi
    command -v pkg-config >/dev/null || packages+=(pkg-config)
    command -v file >/dev/null || packages+=(file)
    ensure_packages "${packages[@]}"
    git -C "$SRC" submodule sync --recursive
    git -C "$SRC" submodule update --init --recursive --progress
# Install the Go version declared by the source, without changing system Go.
# Include pinned submodules' requirements and any explicit toolchain directive.
go_version="$(
    for mod in "$SRC/go.mod" "$SRC/third_party/Xray-core/go.mod"; do
        [[ ! -f "$mod" ]] || awk '$1 == "go" {print $2} $1 == "toolchain" {sub(/^go/,"",$2); print $2}' "$mod"
    done | sort -V | tail -n 1
)"
[[ "$go_version" =~ ^[0-9]+\.[0-9]+(\.[0-9]+)?$ ]] || die "Invalid Go requirement: $go_version"
if [[ "$go_version" =~ ^[0-9]+\.[0-9]+$ ]]; then go_version="$go_version.0"; fi
go_dir="$GO_ROOT/$go_version"
compatible_go() {
    local executable="$1" version_line installed
    [[ -x "$executable" ]] || return 1
    version_line="$(GOTOOLCHAIN=local "$executable" version 2>/dev/null)" || return 1
    [[ "$version_line" =~ ^go\ version\ go([0-9]+\.[0-9]+(\.[0-9]+)?)\ linux/amd64$ ]] || return 1
    installed="${BASH_REMATCH[1]}"
    [[ "$(printf '%s\n' "$go_version" "$installed" | sort -V | head -n1)" == "$go_version" ]]
}
go_bin=""
if compatible_go "$(command -v go || true)"; then
    go_bin="$(command -v go)"
elif compatible_go "$go_dir/go/bin/go"; then
    go_bin="$go_dir/go/bin/go"
else
    command -v python3 >/dev/null || ensure_packages python3

    go_tmp="$(mktemp -d "$BUILD_ROOT/go.XXXXXX")"
    asset="go${go_version}.linux-amd64.tar.gz"
    msg "Downloading Go $go_version (verified SHA-256)"
    curl --fail --location --retry 3 --progress-bar "https://go.dev/dl/$asset" -o "$go_tmp/$asset"
    curl -fsSL --retry 3 'https://go.dev/dl/?mode=json&include=all' -o "$go_tmp/releases.json"
    checksum="$(python3 - "$go_tmp/releases.json" "$asset" <<'PY'
import json, sys
with open(sys.argv[1]) as f:
    versions = json.load(f)
matches = [a["sha256"] for v in versions for a in v["files"] if a["filename"] == sys.argv[2]]
if len(matches) != 1:
    raise SystemExit("Go checksum missing or ambiguous")
print(matches[0])
PY
)"
    [[ "$checksum" =~ ^[0-9a-f]{64}$ ]] || die "Invalid Go checksum."
    (cd "$go_tmp"; printf '%s  %s\n' "$checksum" "$asset" | sha256sum -c -)
    mkdir "$go_tmp/extracted"
    tar -xzf "$go_tmp/$asset" -C "$go_tmp/extracted"
    [[ "$("$go_tmp/extracted/go/bin/go" version)" == "go version go$go_version linux/amd64" ]] ||
        die "Go version check failed."
    rm -rf -- "$go_dir"
    mv "$go_tmp/extracted" "$go_dir"
    rm -rf -- "$go_tmp"; go_tmp=""
    go_bin="$go_dir/go/bin/go"
fi
export PATH="$(dirname "$go_bin"):$PATH"
export GOTOOLCHAIN=local
export GOMAXPROCS="${VPNUI_BUILD_JOBS:-2}"
[[ "$GOMAXPROCS" =~ ^[1-9][0-9]*$ ]] || die "Invalid VPNUI_BUILD_JOBS."
export GOFLAGS="-p=$GOMAXPROCS"
export DOCKER_NET="--cpus=$GOMAXPROCS --env CARGO_BUILD_JOBS=$GOMAXPROCS --env CMAKE_BUILD_PARALLEL_LEVEL=$GOMAXPROCS"
export VPNUI_DEPLOY_PROGRESS=1
export VPNUI_GEO_CACHE_ONLY=1
progress 30 "Go ready: $(go version)"

# Reuse compiled dependencies, but force a complete daemon rebuild if its
# recipes or the telemt pin change. Write the marker only on successful build.
bundle_key="$(git -C "$SRC" rev-parse HEAD:build/backend HEAD:third_party/telemt | sha256sum | cut -d' ' -f1)"
build_args=(--arch amd64 --skip-submodules)
if [[ "$force" == 1 ]]; then
    build_args+=(--force)
elif [[ "$(cat "$BUILD_ROOT/bundle-key" 2>/dev/null || true)" != "$bundle_key" ]]; then
    build_args+=(--force-bundle)
fi
msg "Building custom VPN-UI (the running panel is not stopped during build)"
(cd "$SRC"; bash build.sh "${build_args[@]}")
printf '%s\n' "$bundle_key" > "$BUILD_ROOT/bundle-key"
    save_binary_marker "$BUILD_ROOT/built" "$commit" "$cached_binary"
fi
install -d -m 0755 "$DEST_DIR"
tmp="$(mktemp "${DEST}.XXXXXX")"
install -m 0755 "$SRC/build/out/$ASSET" "$tmp"
[[ -s "$tmp" ]] || die "Built binary is empty."
if command -v file >/dev/null; then
    file -b "$tmp" | grep -qi 'ELF.*x86-64' || die "Built binary is not an amd64 ELF."
fi
"$tmp" -v >/dev/null || die "Built binary failed its version check."
progress 80 "Custom binary built and validated; preparing installation"
umask 022

# The panel's systemd unit name, resolved LAZILY (once per call) rather than pinned
# at the top of the script, because the answer changes underneath us: before the
# download there may be no binary to ask, and `$DEST --systemd` further below writes
# the unit under whatever name the operator configured. `info --get <field>` is the
# stable CLI contract for shells (it needs root, which we already have) and prints the
# very name the panel acts on. Anything it cannot answer — no binary, a DB it cannot
# open — falls back to the default name, so a broken read degrades to the historical
# behaviour instead of a `systemctl restart ""`.
#
# Deliberately NOT named panel_unit: vpn-ui.sh, sourced below for
# obtain_letsencrypt_cert, defines a panel_unit() of its own that warns and returns
# non-zero with no fallback. Sourcing would silently replace ours, and this set -e
# script would then die at the restart on any host whose panel could not be read.

# Install the binary (stop the unit first if we're upgrading in place).
#
# This runs BEFORE the new binary is in place, so the name comes from the OLD binary
# on an update and from the fallback on a fresh install. Both are stopped when they
# differ: an install renamed after its first deploy can still have a stale
# default-named unit holding the web port, and leaving that one running would collide
# with the unit we start further below.
stop_unit_if_active() {
    systemctl is-active --quiet "$1" 2>/dev/null || return 0
    act "stopping running ${1} for replacement"
    systemctl stop "$1" || die "Could not stop $1; binary not replaced."
    stopped_units+=("$1")
}
old_unit="$(unit_name)"
stop_unit_if_active "$old_unit"
if [[ "$old_unit" != "$UNIT_FALLBACK" ]]; then
    stop_unit_if_active "$UNIT_FALLBACK"
fi
# Do not terminate processes by a shared executable name. A manually launched
# copy of the installed binary must be stopped by its operator.
for proc in /proc/[0-9]*/exe; do
    if [[ "$(readlink "$proc" 2>/dev/null || true)" == "$DEST" ]]; then
        die "Installed panel is still running outside its systemd unit; stop it and retry."
    fi
done

# Safety net: on update, snapshot the DB (timestamped + tagged with the outgoing
# version) before the new binary can touch or migrate it. The service is already
# stopped above, so copy the SQLite WAL/SHM sidecars alongside it for a consistent
# set. Abort if the copy fails — never replace the binary without a good backup.
if [[ "$MODE" == "update" && -f "$DB" ]]; then
    install -d -m 0755 "$BACKUP_DIR"
    ts="$(date +%Y%m%d-%H%M%S)"
    backup="$BACKUP_DIR/vpn-ui_${OLD_VER:-unknown}_${ts}.db"
    cp -p "$DB" "$backup" || die "DB backup failed ($DB -> $backup) — aborting before replacing the binary."
    for side in wal shm; do
        if [[ -f "$DB-$side" ]]; then
            cp -p "$DB-$side" "$backup-$side" || die "DB sidecar backup failed; binary not replaced."
        fi
    done
    ok "backed up DB -> $backup"
fi

if [[ "$MODE" == "update" && -f "$DEST" ]]; then
    install -d -m 0700 "$BACKUP_DIR"
    cp -p "$DEST" "$BACKUP_DIR/$ASSET.previous" || die "Binary backup failed."
fi
chmod +x "$tmp"
mv -f "$tmp" "$DEST"
replaced=1
tmp=""
progress 90 "Binary installed; configuring service"
ok "installed -> $DEST"

# Install/refresh the management menu on BOTH paths (fresh install and update), so
# `vpn-ui` always matches the binary that ships it. Must come before the TLS step
# below, which sources the menu for obtain_letsencrypt_cert.
msg "Installing the ${MENU} management menu"
# VPNUI_BIN is what the menu (and the sourced SSL function) resolve the panel
# binary from, so a non-default DEST_DIR carries through instead of falling back to
# the compiled-in /opt/vpn-ui default.
export VPNUI_BIN="$DEST"
if "$DEST" install-menu >/dev/null 2>&1 && [[ -r "$MENU" ]]; then
    ok "management menu -> ${MENU}  (run: ${TEAL}vpn-ui${R})"
    # Bring in obtain_letsencrypt_cert: the single implementation, shared rather
    # than copied. vpn-ui.sh does nothing at top level when sourced (its menu is
    # behind a sourced/executed guard), so this only defines functions.
    # shellcheck source=vpn-ui.sh
    source "$MENU"
else
    warn "could not install ${MENU}, so the 'vpn-ui' menu is unavailable on this host."
    # Keep the TLS branch below honest instead of letting an undefined function
    # abort the whole deploy: real SSL simply isn't on offer without the menu.
    obtain_letsencrypt_cert() { warn "real SSL needs ${MENU}, which failed to install. Skipping."; return 1; }
fi

# Configure + install/refresh the systemd unit. Fresh installs get randomized
# credentials (--random); updates DO NOT, so the operator's existing port, login
# and web path survive the upgrade.
if [[ "$MODE" == "install" ]]; then
    # Optional migration: import an existing 3x-ui (or vpn-ui) backup database before
    # the panel is configured, so an operator moving over keeps their inbounds,
    # clients, traffic and admin logins. The import preserves THIS install's own
    # port/path/TLS/secret, so only the operator's data comes across. This is
    # opt-in through IMPORT_DB only: the deploy never asks, so a plain install
    # always starts fresh without an extra question.
    imported=""
    import_path="${IMPORT_DB:-}"
    if [[ -n "$import_path" ]]; then
        if [[ -r "$import_path" ]]; then
            msg "Importing database from $import_path"
            if "$DEST" import --from "$import_path"; then
                imported="1"
                ok "Imported existing data. You will log in with that panel's credentials."
            else
                warn "Import failed, continuing with a fresh database."
            fi
        else
            warn "Cannot read '$import_path', continuing with a fresh database."
        fi
    fi

    # Panel transport: HTTP (default) or self-signed HTTPS. Honour PANEL_TLS when
    # preset (selfsign/https -> TLS; http -> plain); otherwise ask on the
    # controlling terminal. A piped, non-interactive install with no PANEL_TLS set
    # falls back to HTTP so `curl ... | sudo bash` never hangs on a prompt.
    tls_choice="http"
    case "${PANEL_TLS:-}" in
        letsencrypt|le|acme|real)        tls_choice="letsencrypt" ;;
        selfsign|https|self-signed|yes)  tls_choice="selfsign" ;;
        http|plain|0|no)                 tls_choice="http" ;;
        "")
            # A preset DEPLOY_DOMAIN or DEPLOY_CF_TOKEN implies a non-interactive
            # real-cert request; the sourced SSL function picks the challenge.
            if [[ -n "$DOMAIN" || -n "${DEPLOY_CF_TOKEN:-}" ]]; then
                tls_choice="letsencrypt"
            elif [[ -r /dev/tty ]]; then
                {
                    printf '%s::%s %sPanel access mode%s\n' "$B$BLUE" "$R" "$WHITE" "$R"
                    printf "    %s1)%s HTTPS  (real cert via Let's Encrypt: Cloudflare token, manual, or this server's IP)\n" "$GREEN" "$R"
                    printf '    %s2)%s HTTPS  (self-signed certificate)\n'                "$GREEN" "$R"
                    printf '    %s3)%s HTTP   (no TLS) %s[default]%s\n'                    "$GREEN" "$R" "$D" "$R"
                    printf '  choose [1/2/3]: '
                } > /dev/tty
                read -r _ans < /dev/tty || _ans=""
                case "$_ans" in
                    1) tls_choice="letsencrypt" ;;
                    2) tls_choice="selfsign" ;;
                esac
            fi
            ;;
        *) warn "unrecognized PANEL_TLS='${PANEL_TLS}' — defaulting to HTTP." ;;
    esac

    # Enable the chosen cert BEFORE --random so the randomized run sees the TLS
    # setting and prints an https:// URL. A failed Let's Encrypt attempt falls back
    # to plain HTTP rather than aborting the whole install.
    if [[ "$tls_choice" == "selfsign" ]]; then
        msg "Generating self-signed TLS certificate (HTTPS)"
        "$DEST" cert -selfsign
    elif [[ "$tls_choice" == "letsencrypt" ]]; then
        obtain_letsencrypt_cert || tls_choice="http"
    fi

    # Panel login / access: randomize everything (default) or enter custom values.
    # Ask on the controlling terminal; a piped, non-interactive install (curl ... |
    # sudo bash) has no tty and falls back to --random, so it never hangs on the
    # prompt nor installs empty credentials. The binary applies either choice with
    # the same work-safe stop/apply/restart envelope (--random / --user...--path).
    cred_mode="random"
    if [[ "$imported" == "1" ]]; then
        # The import brought its own admin login; randomizing now would throw it
        # away. Keep it and just install the unit (the port was preserved too).
        cred_mode="keep"
    elif [[ -r /dev/tty ]]; then
        {
            printf '%s::%s %sPanel login / access%s\n' "$B$BLUE" "$R" "$WHITE" "$R"
            printf '    %s1)%s Randomize  (port, username, password, web path) %s[default]%s\n' "$GREEN" "$R" "$D" "$R"
            printf '    %s2)%s Custom     (enter each value yourself)\n' "$GREEN" "$R"
            printf '  choose [1/2]: '
        } > /dev/tty
        read -r _cans < /dev/tty || _cans=""
        [[ "$_cans" == "2" ]] && cred_mode="custom"
    fi

    if [[ "$cred_mode" == "keep" ]]; then
        msg "Installing systemd unit (keeping the imported panel's login)"
        "$DEST" --systemd
    elif [[ "$cred_mode" == "custom" ]]; then
        msg "Enter panel login / access details (leave a field blank to keep the default)"
        printf '  %susername%s: ' "$BLUE" "$R" > /dev/tty; read -r  C_USER < /dev/tty || C_USER=""
        printf '  %spassword%s: ' "$BLUE" "$R" > /dev/tty; read -rs C_PASS < /dev/tty || C_PASS=""; printf '\n' > /dev/tty
        printf '  %sport%s: '     "$BLUE" "$R" > /dev/tty; read -r  C_PORT < /dev/tty || C_PORT=""
        printf '  %sweb path%s: ' "$BLUE" "$R" > /dev/tty; read -r  C_PATH < /dev/tty || C_PATH=""
        msg "Applying custom login / access + installing systemd unit"
        "$DEST" --user "$C_USER" --pass "$C_PASS" --port "$C_PORT" --path "$C_PATH" --systemd
    else
        msg "Configuring credentials + installing systemd unit"
        warn "--random sets a fresh port, username, password and web path — note them below."
        "$DEST" --random --systemd
    fi
else
    # Update: only touch TLS when explicitly requested (PANEL_TLS=letsencrypt, or a
    # DEPLOY_DOMAIN / DEPLOY_CF_TOKEN is set), so routine binary updates never change
    # the transport.
    if [[ "${PANEL_TLS:-}" =~ ^(letsencrypt|le|acme|real)$ || -n "$DOMAIN" || -n "${DEPLOY_CF_TOKEN:-}" ]]; then
        obtain_letsencrypt_cert || true
    fi
    msg "Refreshing systemd unit (existing credentials preserved)"
    "$DEST" --systemd
fi

# Resolved only NOW, from the binary that is finally in place and has just written
# its unit: on a renamed install this is the operator's own name, and the whole
# start/verify/report tail below has to speak it.
unit="$(unit_name)"
msg "Starting ${unit}"
systemctl restart "$unit"
sleep 1
if systemctl is-active --quiet "$unit"; then
    ok "${unit} is running"
else
    die "${unit} failed to start — inspect with: journalctl -u ${unit} -e"
fi

# Done
hr
deploy_ok=1
if [[ -x "$MENU" ]]; then
    hash_file "$MENU" > "$BUILD_ROOT/installed-menu.sha256.new"
    mv -f "$BUILD_ROOT/installed-menu.sha256.new" "$BUILD_ROOT/installed-menu.sha256"
    save_binary_marker "$BUILD_ROOT/installed" "$commit" "$DEST"
fi
progress 100 "Deployment complete; service is active"
msg "Deploy complete"
if [[ "$MODE" == "install" ]]; then
    if [[ "${cred_mode:-random}" == "keep" ]]; then
        act "sign in with the username / password from the panel you imported"
    elif [[ "${cred_mode:-random}" == "custom" ]]; then
        act "your custom login (port / user / password / web path) was applied — see above"
    else
        act "the randomized login (port / user / password / web path) is printed above"
    fi
    if [[ "${tls_choice:-http}" == "letsencrypt" ]]; then
        act "panel serves ${GREEN}HTTPS${R} with a real cert for ${TEAL}${DOMAIN}${WILDCARD_SAN:+ + ${WILDCARD_SAN}}${R}, no browser warning"
        act "auto-renew runs via acme.sh (cron); SSTP can reuse ${TEAL}$CERT_DIR/fullchain.pem${R} + ${TEAL}$CERT_DIR/privkey.pem${R}"
    elif [[ "${tls_choice:-http}" == "selfsign" ]]; then
        act "panel serves ${GREEN}HTTPS${R} with a self-signed cert — the browser warns once; accept it to continue"
    fi
else
    act "updated to commit ${GREEN}${ver:-latest}${R} — your existing port / login / web path are unchanged"
    # `[[ … ]] && act …` would return 1 when there was no backup, and under set -e
    # that ends the script right here, swallowing the status/logs lines below on
    # any update that found no DB to snapshot.
    if [[ -n "${backup:-}" ]]; then
        act "DB backup: ${TEAL}${backup}${R}"
    fi
fi
if [[ -x "$MENU" ]]; then
    act "manage:  ${TEAL}vpn-ui${R}  (update, login, start/stop, Xray, SSL)"
fi
act "status:  ${TEAL}systemctl status ${unit}${R}"
act "logs:    ${TEAL}journalctl -u ${unit} -f${R}"
hr
