"""Local-only IPv4 source address regression for bundled L2TP."""
import pathlib
import socket
import struct
import subprocess
import sys
import tempfile
import time

binary = pathlib.Path(sys.argv[1]).resolve()
subprocess.run(["ip", "link", "set", "lo", "up"], check=True)

def avp(kind, value):
    return struct.pack("!HHH", 0x8000 | (6 + len(value)), 0, kind) + value

body = b"".join([
    avp(0, struct.pack("!H", 1)),
    avp(2, struct.pack("!H", 0x0100)),
    avp(3, struct.pack("!I", 3)),
    avp(7, b"local-regression-test"),
    avp(9, struct.pack("!H", 123)),
    avp(10, struct.pack("!H", 4)),
])
packet = struct.pack("!HHHHHH", 0xc802, 12 + len(body), 0, 0, 0, 0) + body

with tempfile.TemporaryDirectory() as td:
    p = pathlib.Path(td)
    (p / "conf").write_text(
        "[global]\nport = 31701\n"
        "[lns default]\nlocal ip = 10.77.0.1\n"
        "assign ip = no\nrequire authentication = yes\n"
    )
    with (p / "log").open("w+") as log:
        proc = subprocess.Popen(
            [str(binary), "-D", "-c", str(p / "conf"), "-p", str(p / "pid"),
             "-C", str(p / "control")], stdout=log, stderr=log)
        try:
            time.sleep(0.5)
            assert proc.poll() is None, "daemon exited"
            with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sock:
                sock.bind(("127.0.0.1", 0))
                sock.settimeout(3)
                sock.sendto(packet, ("127.0.0.2", 31701))
                data, addr = sock.recvfrom(4096)
                assert data and addr[0] == "127.0.0.2", addr
            print("L2TP multi-address regression passed")
        except Exception:
            log.flush()
            log.seek(0)
            print(log.read()[-4000:], file=sys.stderr)
            raise
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=3)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()
