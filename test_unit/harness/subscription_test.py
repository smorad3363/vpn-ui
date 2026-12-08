"""Subscription E2E (pure panel/HTTP API — no tunnels).

Turns the subscription server on, then for every protocol inbound gives an account a
subId + quota + expiry and fetches the account's subscription off the dedicated sub
server. Asserts, per feature × per protocol:

  * stats — the `Subscription-Userinfo` header carries the account's quota + expiry for
    EVERY protocol (the remaining-days/traffic the subscriber page renders);
  * raw link — every raw entry uses the inbound's actual protocol, and essential
    connection parameters are present (for example TUIC's `alpn=h3`);
  * HTML — file-based and manual VPNs have a download or connection settings on
    the subscriber page while their raw response contains no proxy entries;
  * clash — wg-c/awg appear in the Clash sub as `type: wireguard` (their full .conf,
    obfuscation included, only fits there);
  * json — the Xray-JSON sub carries the native protocols and cleanly OMITS the new
    ones (the guard that stops broken no-outbound entries).

Runs after backup-restore (it enables the sub + restarts the panel), before warp.
"""
from __future__ import annotations

import socket
import time
import uuid
from urllib.parse import unquote

from .model import SubTest, Status, PHASE_SUBSCRIPTION

GB = 1024 ** 3

RAW_PREFIX = {
    "mtproto": "tg://proxy?server=",
    "ssh": "ssh://",
    "wg-c": "wireguard://",
    "awg": "wireguard://",
    "anytls": "anytls://",
    "tuic": "tuic://",
    # `naive+https://` (h2) or `naive+quic://` (h3): the scheme half is decided by the
    # inbound's `network`, so match the prefix both share rather than pinning the one
    # this harness happens to configure.
    "naive": "naive+",
}
HTML_MARKER = {
    "openvpn": ".ovpn",
    "gre": "/configs/gre-",
    "l2tp": "L2TP",
    "pptp": "PPTP",
    "openconnect": "OpenConnect",
    "sstp": "SSTP",
    "ikev2": "IKEv2",
}
# TUIC's server side pins ALPN to h3, and sing-box / mihomo / the Rust tuic-client all
# default to sending NO ALPN, which fails the handshake with an opaque
# "tls: no application protocol" that names nothing an operator can act on. So the
# share link carrying alpn=h3 is not cosmetic, it is what makes the link usable at all,
# and it is asserted separately from the scheme above.
LINK_MUST_CARRY = {"tuic": ("alpn=h3",)}
CLASH_WG = {"wg-c", "awg"}


def _userinfo(headers) -> dict:
    """Parse `Subscription-Userinfo: upload=..; download=..; total=..; expire=..`."""
    out = {}
    for part in headers.get("Subscription-Userinfo", "").split(";"):
        part = part.strip()
        if "=" in part:
            k, v = part.split("=", 1)
            try:
                out[k.strip()] = int(v.strip())
            except ValueError:
                pass
    return out


def run(panel, sc, cfg: dict, result, log=None) -> None:
    log = log or (lambda *_: None)
    phase = result.phase(PHASE_SUBSCRIPTION)

    def subtest(name, body):
        st = phase.add(SubTest(name))
        try:
            ok, detail = body()
            st.status = Status.PASS if ok else Status.FAIL
            st.detail = detail
        except Exception as e:  # noqa: BLE001
            st.status, st.detail = Status.ERROR, str(e)[:200]
        log(f"-> {st.name} [{st.status.value}] {st.detail}")
        return st.status

    panel_timeout = cfg.get("vm", {}).get("panel_timeout", 300)
    server_ip = sc.server_ip
    expiry_ms = (int(time.time()) + 30 * 86400) * 1000
    total = 10 * GB
    state = {}

    # --- 1. enable the sub server + restart so it binds --------------------
    def _enable():
        panel.enable_subscription()
        # The sub server only binds when subEnable is true; confirm it persisted.
        chk = panel.get_all_settings()
        se = chk.get("subEnable")
        if se not in (True, "true", "True", 1, "1"):
            return False, f"subEnable did not persist through the settings update (got {se!r})"
        state["port"] = int(chk.get("subPort", 2097))
        state["sub"] = chk.get("subPath", "/sub/")
        state["json"] = chk.get("subJsonPath", "/json/")
        state["clash"] = chk.get("subClashPath", "/clash/")
        panel.restart_panel_service()
        time.sleep(9)                       # 3s SIGHUP delay + the in-process restart
        panel.wait_up(panel_timeout)
        panel.login()
        # The sub server binds a moment after the panel on the SIGHUP restart; poll its
        # port until it accepts a connection rather than racing the first fetch.
        deadline = time.time() + 45
        while time.time() < deadline:
            try:
                socket.create_connection((server_ip, state["port"]), timeout=3).close()
                return True, f"sub server up on {server_ip}:{state['port']} (raw {state['sub']}, json {state['json']}, clash {state['clash']})"
            except OSError:
                time.sleep(2)
        return False, f"sub server never came up on {server_ip}:{state['port']} after the panel restart"

    if subtest("enable+restart", _enable) is not Status.PASS:
        log("-> subscription: sub server not up, skipping the rest")
        return

    port = state["port"]

    # --- 2. native vmess: raw vmess:// + JSON outbound + Clash proxy + stats
    def _vmess():
        sid = "e2esubvmess"
        vs = {"clients": [{"id": str(uuid.uuid4()), "email": "e2e-sub-vmess",
                           "subId": sid, "totalGB": total, "expiryTime": expiry_ms,
                           "enable": True}]}
        panel.add_inbound("e2e-sub-vmess", 24680, "vmess", vs)
        rc, rt, rh = panel.fetch_sub(server_ip, port, state["sub"], sid)
        ui = _userinfo(rh)
        raw_ok = rc == 200 and "vmess://" in rt
        stat_ok = ui.get("total") == total and ui.get("expire") == expiry_ms // 1000
        jc, jt, _ = panel.fetch_sub(server_ip, port, state["json"], sid)
        json_ok = jc == 200 and "vmess" in jt
        cc, ct, _ = panel.fetch_sub(server_ip, port, state["clash"], sid)
        clash_ok = cc == 200 and "vmess" in ct
        ok = raw_ok and stat_ok and json_ok and clash_ok
        return ok, f"raw={raw_ok} stats={stat_ok}(total={ui.get('total')},expire={ui.get('expire')}) json={json_ok} clash={clash_ok}"
    subtest("native-vmess raw+json+clash+stats", _vmess)

    # --- 3. every protocol inbound: stats for ALL + right representation ----
    for proto, ib in list(sc.inbounds.items()):
        sid = "e2esub" + proto.replace("-", "")

        def _one(proto=proto, ib=ib, sid=sid):
            panel.set_client_subscription(ib.inbound_id, sid, total, expiry_ms)
            clash_ok = True
            if proto in CLASH_WG:
                # wg-c/awg also belong in the Clash sub: only there does the full config
                # fit (keys, DNS, and awg's obfuscation block).
                cc, ct, ch = panel.fetch_sub(server_ip, port, state["clash"], sid)
                if cc != 200:
                    return False, f"clash sub HTTP {cc}"
                clash_ok = "type: wireguard" in ct
            rc, rt, rh = panel.fetch_sub(server_ip, port, state["sub"], sid)
            if rc != 200:
                return False, f"raw sub HTTP {rc}"
            ui = _userinfo(rh)
            # The remaining-days/traffic stats must be present for EVERY protocol.
            stat_ok = ui.get("total") == total and ui.get("expire") == expiry_ms // 1000
            lines = [line.strip() for line in rt.splitlines() if line.strip()]
            if proto in HTML_MARKER:
                marker = HTML_MARKER[proto]
                hc, ht, _ = panel.fetch_sub(server_ip, port, state["sub"], f"{sid}?html=1")
                raw_ok = not lines
                html_ok = hc == 200 and marker in ht
            else:
                marker = RAW_PREFIX.get(proto, "__unmapped__")
                raw_ok = bool(lines) and all(line.startswith(marker) for line in lines)
                html_ok = True
            # Per-protocol parameters a link is USELESS without (see LINK_MUST_CARRY).
            decoded = unquote(rt)
            missing = [p for p in LINK_MUST_CARRY.get(proto, ()) if p not in decoded]
            return (stat_ok and raw_ok and html_ok and clash_ok and not missing,
                    f"stats={stat_ok}(total={ui.get('total')},expire={ui.get('expire')}) "
                    f"marker={marker!r} raw={raw_ok} html={html_ok} clash={clash_ok} "
                    f"missing_link_params={missing}")

        subtest(f"{proto} sub", _one)

    # --- 4. the JSON sub cleanly omits a new protocol (the no-broken-entry guard)
    if "mtproto" in sc.inbounds:
        def _json_omits():
            jc, jt, _ = panel.fetch_sub(server_ip, port, state["json"], "e2esubmtproto")
            # mtproto has no Xray outbound; the JSON sub must not emit an entry for it (a
            # mtproto-only subId yields an empty/400 JSON sub, never a broken config).
            ok = "mtproto" not in jt
            return ok, f"json has no mtproto entry (HTTP {jc}, len={len(jt)})"
        subtest("json omits new-protocol", _json_omits)
