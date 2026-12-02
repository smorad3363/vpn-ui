#!/usr/bin/env python3
"""Source installer regression checks. No packages, network or root required."""
import pathlib
import subprocess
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
            'systemctl is-active --quiet "$unit"; then', "progress 100 ",
        ]
        offsets = [DEPLOY.index(m) for m in markers]
        self.assertEqual(offsets, sorted(offsets))

    def test_toolchain_and_source_cache(self):
        for marker in ('sha256sum -c -', 'git -C "$SRC" checkout --detach "$commit"',
                       'git -C "$SRC" submodule update --init --recursive',
                       'flock -n 9', 'GOTOOLCHAIN=local', 'VPNUI_BUILD_JOBS:-2'):
            self.assertIn(marker, DEPLOY)
        self.assertNotIn("pkill -x", DEPLOY)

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
