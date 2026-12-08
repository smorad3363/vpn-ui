#!/usr/bin/env python3
"""Exercise the real upgrade control flow in an isolated temp directory."""
import hashlib
import os
import pathlib
import sqlite3
import subprocess
import tempfile
import unittest

SOURCE = pathlib.Path(__file__).resolve().parents[1] / "deploy.sh"

def executable(path, text):
    path.write_text(text)
    path.chmod(0o755)

class UpgradeTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = pathlib.Path(self.temp.name)
        self.dest = self.root / "install"
        self.dest.mkdir()
        self.bin = self.dest / "stargate-ui-amd64"
        self.db = self.dest / "stargate-ui.db"
        self.menu = self.root / "menu"
        self.menu.write_text("original menu")
        self.state = self.root / "state"
        self.state.write_text("active")
        self.trace = self.root / "trace"
        self.trace.write_text("")
        self.mock = self.root / "mock"
        self.mock.mkdir()
        self.new = self.root / "new"
        c = self.root / "stub.c"
        c.write_text(r'''
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
int main(int argc, char **argv) {
    if (argc > 1 && !strcmp(argv[1], "-v")) { puts(VERSION); return 0; }
    if (argc > 1 && !strcmp(argv[1], "info")) { puts("stargate-ui"); return 0; }
    if (argc > 1 && !strcmp(argv[1], "install-menu")) {
        FILE *f = fopen(getenv("TEST_MENU"), "w");
        if (!f) return 1;
        fputs(VERSION, f);
        return fclose(f);
    }
    return 99;
}
''')
        for path, version in ((self.bin, "1.9.4"), (self.new, "1.9.4.1")):
            subprocess.run(["cc", '-DVERSION="' + version + '"', str(c), "-o", str(path)], check=True)
        with sqlite3.connect(self.db) as db:
            db.execute("create table clients (email text, traffic integer)")
            db.execute("insert into clients values ('test@example.invalid', 12345)")
        self.original_db = self.db.read_bytes()
        self.original_bin = self.bin.read_bytes()
        script = SOURCE.read_text()
        script = script.replace('DEST_DIR="/opt/stargate-ui"', f'DEST_DIR="{self.dest}"')
        script = script.replace('MENU="/usr/bin/stargate-ui"', f'MENU="{self.menu}"')
        assert f'DEST_DIR="{self.dest}"' in script and f'MENU="{self.menu}"' in script
        self.script = self.root / "deploy.sh"
        self.script.write_text(script)
        executable(self.mock / "curl", r'''#!/bin/bash
set -eu
if [[ "$*" == */SHA256SUMS* ]]; then
    if [[ "${TEST_BAD_CHECKSUM:-0}" == "1" ]]; then
        printf '%064d  stargate-ui-amd64\n' 0
    else
        sha256sum "$TEST_NEW" | awk '{ print $1 "  stargate-ui-amd64" }'
    fi
    exit 0
fi
if [[ "$*" == *releases/latest/download/* || "$*" == *releases/download/*/stargate-ui-amd64* ]] &&
   [[ "$*" != *" -I"* && "$*" != *"-fsIL"* ]]; then
    while (( $# )); do
        if [[ "$1" == "-o" ]]; then cp "$TEST_NEW" "$2"; exit; fi
        shift
    done
fi
if [[ "$*" == *"%{url_effective}"* ]]; then
    echo "https://github.com/smorad3363/vpn-ui/releases/tag/v1.9.4.1"
else
    printf 'Content-Length: %s\r\n' "$(stat -c %s "$TEST_NEW")"
fi
''')
        executable(self.mock / "systemctl", r'''#!/bin/bash
set -eu
printf '%s\n' "$*" >> "$TEST_TRACE"
case "$1" in
    show)
        case "$*" in
            *LoadState*) echo loaded ;;
            *ExecStart*) echo "$TEST_BIN" ;;
            *Environment*) : ;;
            *) exit 2 ;;
        esac ;;
    is-active) [[ "$(cat "$TEST_STATE")" == active ]] ;;
    stop) echo inactive > "$TEST_STATE" ;;
    start)
        if [[ "${FAIL_NEW:-0}" == 1 && "$("$TEST_BIN" -v)" == 1.9.4.1 ]]; then
            printf corrupted > "$TEST_DB"
            exit 1
        fi
        echo active > "$TEST_STATE" ;;
    *) exit 2 ;;
esac
''')
        self.env = dict(os.environ, PATH=str(self.mock) + ":" + os.environ["PATH"],
            TEST_NEW=str(self.new), TEST_BIN=str(self.bin), TEST_MENU=str(self.menu),
            TEST_DB=str(self.db), TEST_STATE=str(self.state), TEST_TRACE=str(self.trace),
            REQUIRE_EXISTING="1", NO_COLOR="1")
        self.env.pop("VPNUI_DB_FOLDER", None)
        self.env.pop("VPNUI_RELEASE", None)

    def deploy(self, fail=False, **variables):
        result = subprocess.run(["bash", str(self.script)],
                                env=dict(self.env, FAIL_NEW=str(int(fail)), **variables),
                                stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, timeout=90)
        return result

    def test_existing_database_preserved(self):
        r = self.deploy()
        self.assertEqual(r.returncode, 0, r.stdout)
        self.assertEqual(self.db.read_bytes(), self.original_db)
        self.assertEqual(self.bin.read_bytes(), self.new.read_bytes())
        self.assertEqual(self.menu.read_text(), "1.9.4.1")
        snapshot, = (self.dest / "backups").glob("migration-*")
        self.assertEqual((snapshot / "database").read_bytes(), self.original_db)
        self.assertEqual((snapshot / "binary").read_bytes(), self.original_bin)
        self.assertEqual(self.state.read_text().strip(), "active")
        self.assertIn("release: v1.10.0-rc.7", r.stdout)

    def test_failed_upgrade_restores_previous_database_and_binary(self):
        r = self.deploy(fail=True)
        self.assertNotEqual(r.returncode, 0, r.stdout)
        self.assertEqual(self.db.read_bytes(), self.original_db)
        self.assertEqual(self.bin.read_bytes(), self.original_bin)
        self.assertEqual(self.menu.read_text(), "original menu")
        self.assertEqual(self.state.read_text().strip(), "active")

    def test_missing_database_does_not_stop_existing_service(self):
        self.db.unlink()
        r = self.deploy()
        self.assertNotEqual(r.returncode, 0, r.stdout)
        self.assertNotIn("stop ", self.trace.read_text())
        self.assertEqual(self.bin.read_bytes(), self.original_bin)

    def test_pinned_release_checks_the_binary(self):
        r = self.deploy(VPNUI_RELEASE="v1.10.0-rc.2")
        self.assertEqual(r.returncode, 0, r.stdout)
        self.assertEqual(self.bin.read_bytes(), self.new.read_bytes())
        self.assertIn("release: v1.10.0-rc.2", r.stdout)

    def test_pinned_checksum_failure_preserves_the_installed_version(self):
        r = self.deploy(VPNUI_RELEASE="v1.10.0-rc.2", TEST_BAD_CHECKSUM="1")
        self.assertNotEqual(r.returncode, 0, r.stdout)
        self.assertIn("Release checksum mismatch", r.stdout)
        self.assertEqual(self.bin.read_bytes(), self.original_bin)
        self.assertEqual(self.db.read_bytes(), self.original_db)
        self.assertNotIn("stop ", self.trace.read_text())

    def test_preview_installs_verified_local_binary(self):
        executable(self.mock / "curl", "#!/bin/bash\nexit 9\n")
        r = self.deploy(VPNUI_PREVIEW_BINARY=str(self.new),
                        VPNUI_PREVIEW_SHA256=hashlib.sha256(self.new.read_bytes()).hexdigest())
        self.assertEqual(r.returncode, 0, r.stdout)
        self.assertEqual(self.bin.read_bytes(), self.new.read_bytes())
        self.assertEqual(self.db.read_bytes(), self.original_db)
        self.assertIn("Local preview checksum verified", r.stdout)

    def test_preview_checksum_mismatch_keeps_service_running(self):
        r = self.deploy(VPNUI_PREVIEW_BINARY=str(self.new), VPNUI_PREVIEW_SHA256="0" * 64)
        self.assertNotEqual(r.returncode, 0, r.stdout)
        self.assertIn("Preview checksum mismatch", r.stdout)
        self.assertEqual(self.bin.read_bytes(), self.original_bin)
        self.assertNotIn("stop ", self.trace.read_text())

if __name__ == "__main__":
    unittest.main(verbosity=2)
