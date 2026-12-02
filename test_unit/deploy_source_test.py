#!/usr/bin/env python3
"""Source installer regression checks. No packages, network or root required."""
import pathlib
import subprocess
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[1]
DEPLOY = (ROOT / "deploy.sh").read_text()


class DeployTests(unittest.TestCase):
    def test_shell_syntax(self):
        for name in ("deploy.sh", "build.sh", "vpn-ui.sh"):
            subprocess.run(["bash", "-n", str(ROOT / name)], check=True)

    def test_fork_only(self):
        self.assertIn('REPO="smorad3363/vpn-ui"', DEPLOY)
        self.assertNotIn("Sir-MmD/vpn-ui", DEPLOY)
        self.assertIn("smorad3363/vpn-ui/main/deploy.sh", (ROOT / "vpn-ui.sh").read_text())
        self.assertIn('panelRepo      = "smorad3363/vpn-ui"', (ROOT / "web/service/panelupdate.go").read_text())

    def test_stage_order(self):
        markers = [
            "progress 0 ", "progress 10 ", "progress 20 ", "progress 30 ",
            "progress 80 ", "stop_unit_if_active \"$old_unit\"",
            'cp -p "$DB" "$backup"', 'cp -p "$DEST" "$BACKUP_DIR/$ASSET.previous"',
            'mv -f "$tmp" "$DEST"', "progress 90 ",
            '\nif systemctl is-active --quiet "$unit"; then', 'progress 100 "Deployment complete;',
        ]
        offsets = [DEPLOY.index(m) for m in markers]
        self.assertEqual(offsets, sorted(offsets))

    def test_toolchain_and_source_cache(self):
        for marker in ('sha256sum -c -', 'git -C "$SRC" checkout --detach "$commit"',
                       'git -C "$SRC" submodule update --init --recursive',
                       'flock -n 9', 'GOTOOLCHAIN=local', 'VPNUI_BUILD_JOBS:-2'):
            self.assertIn(marker, DEPLOY)
        self.assertNotIn("pkill -x", DEPLOY)

    def test_verified_binary_cache(self):
        code = DEPLOY[DEPLOY.index("hash_file() {"):DEPLOY.index('progress 0 "Preparing')]
        with tempfile.TemporaryDirectory() as d:
            script = code + """
set -eu
cd "$1"
printf '#!/bin/sh\\nexit 0\\n' > binary
chmod +x binary
save_binary_marker marker abc binary
matches_binary marker abc binary
if matches_binary marker def binary; then exit 1; fi
printf '# changed\\n' >> binary
if matches_binary marker abc binary; then exit 1; fi
"""
            subprocess.run(["bash", "-c", script, "_", d], check=True)

    def test_packages_only_when_missing(self):
        code = DEPLOY[DEPLOY.index("ensure_packages() {"):DEPLOY.index("hash_file() {")]
        script = code + """
set -eu
VPNUI_APT_UPDATED=0
apt-get() { printf '%s\\n' "$*"; }
ensure_packages
ensure_packages git
ensure_packages curl
"""
        result = subprocess.run(["bash", "-c", script], text=True, capture_output=True, check=True)
        self.assertEqual(result.stdout.splitlines(), [
            "update", "install -y --no-install-recommends git",
            "install -y --no-install-recommends curl",
        ])

    def test_noop_precedes_expensive_work(self):
        no_op = DEPLOY.index('progress 100 "Already up to date')
        for action in ('git -C "$SRC" submodule sync', 'bash build.sh', 'stop_unit_if_active "$old_unit"'):
            self.assertLess(no_op, DEPLOY.index(action))
        self.assertNotIn("apt-get upgrade", DEPLOY)
        self.assertNotIn("docker.io", DEPLOY)
        build = (ROOT / "build.sh").read_text()
        self.assertLess(build.index("elif (( bundle_stale )); then"), build.index("apt-get install -y --no-install-recommends docker.io"))

    def test_compatible_go(self):
        code = DEPLOY[DEPLOY.index("compatible_go() {"):DEPLOY.index('go_bin=""')]
        with tempfile.TemporaryDirectory() as d:
            script = code + """
set -eu
cd "$1"
go_version=1.26.2
for version in 1.26.2 1.26.3 1.27.0 1.25.9; do
    printf '#!/bin/sh\\necho "go version go%s linux/amd64"\\n' "$version" > fake-go
    chmod +x fake-go
    if [[ "$version" == 1.25.9 ]]; then
        if compatible_go ./fake-go; then exit 1; fi
    else
        compatible_go ./fake-go
    fi
done
"""
            subprocess.run(["bash", "-c", script, "_", d], check=True)

    def test_failure_cleanup(self):
        # Exercise the actual exit trap with fake systemctl. The previous
        # service is restarted only when replacement has not happened.
        code = DEPLOY[DEPLOY.index("cleanup() {"):DEPLOY.index("umask 077")]
        for replaced, success, want in ((0, 0, "start old-unit"),
                                        (1, 0, "WARN"),
                                        (1, 1, "")):
            with self.subTest(replaced=replaced, success=success):
                prefix = """
set -eu
tmp=''; go_tmp=''; BACKUP_DIR='/tmp/example'
stopped_units=(old-unit)
systemctl() { echo "$*"; }
warn() { echo WARN; }
"""
                script = prefix + f"\nreplaced={replaced}; deploy_ok={success}\n" + code
                result = subprocess.run(["bash", "-c", script + "\nexit 9"], text=True, capture_output=True)
                self.assertEqual(result.returncode, 9)
                self.assertEqual(result.stdout.strip(), want)


if __name__ == "__main__":
    unittest.main()
