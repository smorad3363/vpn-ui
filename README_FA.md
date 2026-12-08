 [English](/README.md) | [فارسی](/README_FA.md) | [العربية](/README_AR.md) | [中文](/README_ZH.md) | [Español](/README_ES.md) | [Русский](/README_RU.md) | [Türkçe](/README_TR.md)

<p align="center">
  <img src="./media/logo.png" alt="STARGATE-UI Logo" width="260">
</p>

این پروژه، یک نسخه‌ی ارتقایافته از پنل **[3X-UI](https://github.com/MHSanaei/3x-ui)** (نسخه‌ی 2.9.3) هستش.  هدف این پروژه اضافه کردن پروتکل های مختلف و راه اندازی بصورت یک پنل جامعه با پشتیبانی از قابلیت های **Xray-core**  هستش

![نمای کلی](./media/overview.png)

## پروتکل‌های جدید

- PPTP
- L2TP (RAW)
- L2TP/IPsec
- OpenVPN
- OpenConnect (cisco)
- SSTP
- IKEv2
- WireGuard (C)
- AmneziaWG (نسخه‌ی مبهم‌سازی‌شده‌ی WireGuard)
- GRE (تونل‌های site-to-site بین روترها، در صورت نیاز روی IPsec)
- MTProto Proxy (Telegram)
- SSH

## امکانات جدید

- **چند مدیره** با دسترسی جداگانه به هر Inbound، هر مدیر فقط Inbound هایی را می‌بیند که به او داده‌اید
- حساب‌های **نماینده** با اعتبار ترافیک که مدیر آن را شارژ می‌کند و فقط روی Inbound های داده‌شده خرج می‌شود
- قابلیت **Client to Client** حتی بصورت **Cross Inbound** (اتصال داخلی کاربر L2TP به کاربر OpenVPN)
- اضافه‌شدن **Encryption** های **AES-256-GCM** و **AES-128-GCM** به پروتکل **Shadowsocks**
- پشتیبانی از **XHTTP Object** در **Inbound** و **Outbound**
- اسکریپت نصب خودکار **[WARP-CLI](https://github.com/Sir-MmD/warp-cli)** (نسخه‌ی رسمی Cloudflare)
- هسته‌ی [**Xray-core** پچ‌شده](https://github.com/Sir-MmD/Xray-core) که خطای «Unsupported Cipher» در **Shadowsocks** را برطرف می‌کند و **AnyTLS**، **TUIC (v5)** و **NaiveProxy** را به‌صورت native اضافه می‌کند؛ در نتیجه این پروتکل‌ها نیز بدون نیاز به هسته‌ی دوم از محاسبه‌ی ترافیک هر اکانت، محدودیت سرعت، محدودیت تعداد دستگاه و تشخیص اتصال آنلاین استفاده می‌کنند
- **SSL واقعی برای IP خام سرور** حتی بدون داشتن دامنه؛ Let's Encrypt می‌تواند گواهی‌ای صادر کند که خود آدرس IP نام آن باشد
- تمدید گواهی‌ها **بدون Restart کردن پنل** اعمال می‌شود، بنابراین هنگام تمدید گواهی اتصال کاربران قطع نمی‌شود
- باندل‌شدن همه‌ی فایل‌ها (Geofile، Xray-core و هسته‌های Backend) داخل یک فایل باینریِ واحد
- خروجی گرفتن لینک اکانت ها بصورت **TXT** و **PDF**
- قابلیت **Freez** کردن اکانت هات
- اضافه شدن **checkbox** به کلاینت و Inbound ها
- قابلیت **Bulk Operation**: 

    * تغییر گروهی حجم اکانت ها
    * تغییر گروهی روز اکانت ها
    * فعال سازی/غیر فعال سازی گروهی اکانت ها
    * حذف گروهی اکانت ها
    * حذف گروهی Inbound ها
    * قابلیت Freez/Un-Freez کردن گروهی اکانت ها


- AnyTLS
- TUIC (v5)
- NaiveProxy

همچنین سه پروتکل زیر مستقیماً به هسته‌ی Xray-core پچ‌شده اضافه شده‌اند، بنابراین به‌جای daemon جداگانه توسط خود هسته سرو می‌شوند و به‌عنوان **Inbound** و **Outbound** کار می‌کنند:

## قابلیت‌های اختصاصی این فورک

این فورک در کنار امکانات پروژه اصلی STARGATE-UI، قابلیت‌های بیشتری برای مدیریت اکانت، احراز هویت مشترک، ربات تلگرام و SSH اضافه می‌کند:

- **اعتبار ورود مشترک بین پروتکل‌های دارای نام کاربری/رمز عبور**: پروتکل‌های SSH، OpenVPN، L2TP، PPTP، IKEv2، SSTP و OpenConnect برای یک اکانت می‌توانند از **یک Username و Password یکسان** استفاده کنند و این اطلاعات بین تمام Membershipهای همان اکانت مشترک است.
- **مدیریت متمرکز Credential**: تغییر Username یا Password مشترک از پنل وب، اعتبار جدید را به Membershipهای دیگر همان اکانت منتقل کرده و تنظیمات پروتکل‌ها را همگام نگه می‌دارد.
- **اتوماسیون گسترده ربات Telegram** با منوهای Inline و گردش‌کارهای مدیریت اکانت برای نماینده‌ها.
- **ربات Telegram نماینده‌ها**: نماینده می‌تواند موجودی و Inboundهای مجاز خود را ببیند و از داخل تلگرام اکانت بسازد، تمدید کند، حجم و زمان را ویرایش کند، ترافیک را ریست کند، اکانت را فعال/غیرفعال کند و حذف کند.
- **کنترل دسترسی و مالکیت نماینده**: عملیات نماینده فقط روی Inboundها و اکانت‌هایی که به او اختصاص داده شده‌اند انجام می‌شود.
- **اتصال نماینده به Telegram**: شناسه Telegram نماینده از طریق پنل وب قابل ثبت و مدیریت است.
- **ارسال Subscription Link در Telegram**: هنگام ساخت یا تمدید اکانت توسط نماینده، لینک‌های Subscription تنظیم‌شده برای اکانت نیز می‌توانند ارسال شوند.
- **یادآوری انقضای اکانت در Telegram**: یادآوری قبل از انقضا و در صورت فعال بودن، اعلان هنگام انقضا؛ وضعیت ارسال هر رویداد ذخیره می‌شود تا پیام تکراری ارسال نشود.
- **تنظیمات یادآوری از داخل پنل وب**: زمان‌بندی Job، آستانه‌های هشدار و اعلان انقضا از بخش تنظیمات Telegram قابل تغییر هستند.
- **پیام قابل تنظیم پس از ورود SSH**: بعد از احراز هویت تعاملی SSH، پیام اختیاری می‌تواند اطلاعاتی مثل Username، وضعیت، زمان انقضا، زمان باقی‌مانده، مصرف ترافیک، ترافیک باقی‌مانده و IP کلاینت را نمایش دهد.
- **کنترل پیام SSH از پنل وب**: فعال/غیرفعال کردن این قابلیت و ویرایش Template پیام از تنظیمات SSH پنل انجام می‌شود.
- **بهبود همگام‌سازی Account و Inbound**: اطلاعات سطح Account پس از عملیات نماینده و تغییر Credential با Membershipهای پروتکل همگام می‌ماند.
- **ذخیره وضعیت یادآوری Telegram در دیتابیس**: وضعیت ارسال Reminderها ذخیره می‌شود تا اجرای دوره‌ای Job باعث ارسال تکراری نشود.
- **رفع مشکل رابط تنظیمات CPU تلگرام** در پنل وب.

> این قابلیت‌های اختصاصی روی پروژه اصلی STARGATE-UI اضافه شده‌اند و در همین فورک نگهداری می‌شوند. پروتکل‌هایی که از کلید، Certificate، UUID، Secret یا روش احراز هویت اختصاصی خودشان استفاده می‌کنند همچنان Credential مخصوص همان پروتکل را دارند و به اجبار به Username/Password تبدیل نمی‌شوند.

## سیستم‌عامل‌های تست شده


| | توزیع |نسخه |نسخه |
|:---:|:---|:---:|:---:|
| <img src="https://cdn.simpleicons.org/ubuntu" width="32" height="32" alt="Ubuntu"> | **Ubuntu** | `24.04` | `26.04` |
| <img src="https://cdn.simpleicons.org/debian" width="32" height="32" alt="Debian"> | **Debian** | `12` | `13` |
| <img src="https://cdn.simpleicons.org/fedora" width="32" height="32" alt="Fedora"> | **Fedora** | `43` | `44` |
| <img src="https://cdn.simpleicons.org/almalinux/2F80ED" width="32" height="32" alt="AlmaLinux"> | **AlmaLinux** | `9` | `10` |
| <img src="https://cdn.simpleicons.org/rockylinux" width="32" height="32" alt="Rocky Linux"> | **Rocky Linux** | `9` | `10` |
| <img src="https://cdn.simpleicons.org/centos" width="32" height="32" alt="CentOS Stream"> | **CentOS Stream** | `9` | `10` |
| <img src="https://cdn.simpleicons.org/archlinux" width="32" height="32" alt="Arch Linux"> | **Arch Linux** | `Rolling` | |


> [!IMPORTANT]
> پیشنهاد می‌شه حتماً پنل رو روی سیستم‌عامل‌های تست‌شده نصب کنید؛ چون احتمال این‌که هسته‌های جدید روی بقیه‌ی سیستم‌عامل‌ها درست کار نکنن بالاست!

> [!NOTE]
> **پروتکل AmneziaWG فقط روی Debian 12/13 و Ubuntu 24.04/26.04 کار می‌کنه.**
> برخلاف بقیه‌ی پروتکل‌ها، AmneziaWG توی هسته‌ی هیچ توزیعی نیست: پنل موقع راه‌اندازی، ماژول هسته‌اش رو روی سرور خودتون کامپایل می‌کنه. این ماژول فعلاً توی دو حالت بیلد نمی‌شه. روی **هسته‌ی 7.1 و بالاتر** (Fedora 43/44 و Arch) هسته سمبل `ipv6_stub` رو که ماژول هنوز ازش استفاده می‌کنه حذف کرده. روی **AlmaLinux، Rocky Linux و CentOS Stream** هم هسته‌های بک‌پورت‌شده‌ی RHEL با لایه‌ی سازگاری ماژول تداخل دارن و EL10 اصلاً براش شناخته‌شده نیست. هر دوی این‌ها محدودیت خودِ ماژول AmneziaWG هستن و رفعشون هنوز سمت پروژه‌ی اصلی بازه، پس چیزی نیست که پنل بتونه با تنظیمات دورش بزنه.
> فرایند راه‌اندازی این رو تشخیص می‌ده و بهتون خبر می‌ده، به‌جای این‌که بی‌صدا شکست بخوره. **بقیه‌ی پروتکل‌ها روی همه‌ی سیستم‌عامل‌های تست‌شده به‌طور عادی کار می‌کنن.**

## نصب پنل

### نصب روی سرور تازه

دستور را روی سرور لینوکسی amd64 دارای systemd اجرا کنید. نصب‌کننده باینری همان نسخه را دانلود و صحت آن را بررسی می‌کند.

```bash
curl -fsSL https://raw.githubusercontent.com/smorad3363/vpn-ui/v1.10.0-rc.4/deploy.sh | sudo env VPNUI_RELEASE=v1.10.0-rc.4 bash
```

### ارتقای نصب فعلی Stargate

نصب‌کننده وجود باینری و دیتابیس فعلی را بررسی می‌کند و پیش از ارتقا از هر دو فایل نسخهٔ پشتیبان می‌گیرد.

```bash
curl -fsSL https://raw.githubusercontent.com/smorad3363/vpn-ui/v1.10.0-rc.4/deploy.sh | sudo env REQUIRE_EXISTING=1 VPNUI_RELEASE=v1.10.0-rc.4 bash
```

## حذف پنل

```bash
sudo /opt/stargate-ui/stargate-ui-amd64 --uninstall
```

> [!NOTE]
> مسیر دیتابیس، سرویس systemd و همه‌ی پورت‌های پیش‌فرض تغییر کرده‌اند، پس می‌تونید این پنل رو بدون هیچ مشکلی کنار پنل‌های دیگه‌تون نصب کنید.

## نحوه‌ی تعامل پروتکل‌های جدید با هسته‌ی Xray-core

```mermaid
flowchart TB
  Client["VPN Client<br/>(L2TP/IPsec · PPTP · OpenVPN · OpenConnect · SSTP · IKEv2 · WireGuard (C) · AmneziaWG)"]
  TGC["Telegram Client<br/>(MTProto Proxy)"]
  SSHC["SSH Client<br/>(ssh -D dynamic SOCKS · badvpn-udpgw for UDP)"]
  GREC["Customer Router<br/>(GRE · IP protocol 47 · optional IPsec / FOU)"]

  subgraph PANEL["stargate-ui panel — root process"]
    PROC["procmgr<br/>supervises the daemons"]
    RAD["in-binary RADIUS<br/>127.0.0.1:1812 auth · :1813 acct"]
    HOOK["OpenVPN hooks<br/>auth / connect / disconnect / evict"]
    CONF["writes Xray config:<br/>dokodemo-door inbound +<br/>per-account source-IP routing"]
    STAT["reads Xray stats (gRPC)<br/>enforces traffic / device limits"]
    SSHSRV["in-binary SSH gateway (x/crypto/ssh)<br/>no daemon, no bundle: direct-tcpip + udpgw"]
  end

  subgraph DAEMON["Bundled VPN daemons (panel children)"]
    D["xl2tpd + strongSwan/charon · pptpd · openvpn · ocserv · accel-ppp<br/>(pppd for L2TP/PPTP · accel-ppp for SSTP · charon for IKEv2 and GRE-over-IPsec)"]
    MT["telemt (MTProto Proxy)<br/>userspace relay: no tunnel, no pool IP"]
  end

  subgraph KERNEL["Linux kernel data plane"]
    IFACE["ppp0 / tun0 / wgc0 / awg0 / gre-*<br/>client is assigned a pool IP"]
    NFT["nftables mark:<br/>UDP → TPROXY · TCP → REDIRECT"]
    RULE["ip rule fwmark 1 → table 100"]
  end

  subgraph XRAY["Xray-core (bundled, panel-managed)"]
    DOKO["dokodemo-door inbound<br/>sockopt tproxy, mark 255"]
    SOCKS["socks inbound (loopback)<br/>tag = MTProto / SSH inbound<br/>username = account"]
    ROUTE{"routing:<br/>match source IP → account<br/>or socks username → account"}
    OUT["outbound<br/>freedom / proxy / WARP"]
  end

  NET["Internet"]

  %% control plane
  Client -->|"tunnel + credentials"| D
  Client -.->|"WireGuard (C): in-kernel wgc, no daemon"| IFACE
  Client -.->|"AmneziaWG: in-kernel awg (DKMS module), no daemon<br/>obfuscated handshake: Jc/Jmin/Jmax · S1/S2 · H1-H4"| IFACE
  GREC -.->|"GRE: in-kernel tunnel, no daemon and no credentials<br/>peer pinned by its public IP, or learned from its first packets<br/>optional ESP transport on the shared charon · FOU for peers behind NAT"| IFACE
  TGC -->|"obfuscated2 / dd / FakeTLS secret"| MT
  SSHC -->|"username + password (checked in-process, no RADIUS)"| SSHSRV
  D -.->|"MS-CHAPv2 Access-Request"| RAD
  RAD -.->|"Accept + pool IP"| D
  D -.->|"user-pass / client-connect"| HOOK
  HOOK -.->|"lease per-account IP"| D
  PROC --- D
  CONF --> DOKO
  CONF --> ROUTE

  %% data plane
  D -->|"decapsulated packets"| IFACE
  IFACE --> NFT --> RULE --> DOKO
  DOKO --> ROUTE --> OUT --> NET
  MT -->|"relayed TCP, socks user = account"| SOCKS
  SSHSRV -->|"direct-tcpip → socks CONNECT · udpgw → socks UDP ASSOCIATE<br/>socks user = account"| SOCKS
  SOCKS --> ROUTE

  %% accounting + return
  OUT -.->|"per-account counters"| STAT
  MT -.->|"per-account octets (Prometheus scrape)"| STAT
  SSHSRV -.->|"per-account octets (in-process counters)"| STAT
  STAT -.->|"disconnect over-limit"| RAD
  NET -.->|"replies (symmetric path back)"| OUT
```

## نحوه‌ی کار RBridge با پروتکل‌های بدون RADIUS

برای دو پروتکل tunnel مبتنی بر کلید، یعنی **WireGuard (C)** و **AmneziaWG**، مقدار K در **User Limit** به هر اکانت تعداد K جای دستگاه می‌دهد: K جفت‌کلید، K فایل config و K آدرس IP متفاوت داخل tunnel، یعنی برای هر دستگاه یک config جداگانه. این همان مدلی است که سرویس‌های تجاری استفاده می‌کنند و باعث می‌شود یک اکانت همزمان روی موبایل، لپ‌تاپ و روتر کار کند، بدون اینکه دستگاه‌ها سر یک کلید با هم تداخل پیدا کنند.

```mermaid
flowchart TB
  subgraph SRC["Non-RADIUS protocols (public-key / certificate auth, no RADIUS round-trip)"]
    WG["WireGuard (C)<br/>in-kernel, wgctrl-managed"]
    AWG["AmneziaWG<br/>in-kernel amneziawg (DKMS), obfuscated"]
    IKE["IKEv2 PSK / EAP-TLS<br/>strongSwan charon"]
  end

  subgraph BRIDGE["RBridge, the Radius Bridge (one pass per traffic tick)"]
    SWEEP["Sweeper.Tick()"]
    P1["1 · Poll live tunnels via each Adapter"]
    P2["2 · Enforce quota + disable<br/>+ User-Limit K + strategy"]
    P3["3 · Reconcile survivors into the Sink"]
  end

  subgraph SINK["Sink, the existing RADIUS session model"]
    REG["in-binary RADIUS<br/>session registry"]
    ACCT["nftables per-account counters<br/>→ client_traffics (usage / quota)"]
  end

  XRAY["Xray-core<br/>source-IP routing → outbound → Internet"]

  %% control plane
  WG -.->|"peers + last-handshake"| P1
  AWG -.->|"peers + last-handshake"| P1
  IKE -.->|"active SAs + Framed-IP"| P1
  SWEEP --> P1 --> P2 --> P3
  P2 -.->|"evict: remove peer / terminate SA"| WG
  P2 -.->|"evict: remove peer"| AWG
  P2 -.->|"evict: terminate SA"| IKE
  P3 -->|"tunnel IP → account"| REG
  P3 -->|"add / remove counters"| ACCT
  ACCT -.->|"disabled / over-quota"| P2

  %% data plane
  WG ==> XRAY
  AWG ==> XRAY
  IKE ==> XRAY
  ACCT -.- XRAY
```

## کامپایل از سورس

```bash
git clone https://github.com/smorad3363/vpn-ui.git && cd vpn-ui
./build.sh
```

## تست E2E

![تست E2E](./media/test_unit.png)

یک تست **E2E** کامل با Python داخل فولدر `test_unit` برای این پروژه طراحی شده که می‌تونید ازش استفاده کنید. مراحلش این‌طوریه:

1. وارد فولدر `test_unit` بشید و تنظیمات دلخواه‌تون رو توی `config.toml` وارد کنید.
2. اسکریپت `setup.sh` رو اجرا کنید.
3. فایل باینریِ کامپایل‌شده رو داخل فولدر `test_subject` قرار بدید.
4. `run.sh` رو با دسترسی `sudo` اجرا کنید.

> [!IMPORTANT]
> تست کامل E2E به‌شدت زمان‌بره؛ اگه فقط یه تغییر کوچیک توی پروژه دادید، بهتره با سویچ `--tests` فقط همون بخش رو تست کنید:

| Test ID | Description |
| :--- | :--- |
| `core-init` | provision kernel modules + packages + xray core |
| `server-setup` | create inbounds + accounts + source-IP routing rules |
| `openvpn` | connect variants + checks + peer reachability (OpenVPN) |
| `l2tp` | connect variants + checks + peer reachability (L2TP/IPsec) |
| `pptp` | connect variants + checks + peer reachability (PPTP) |
| `openconnect` | connect variants + checks + peer reachability + same-NAT user-limit (OpenConnect/ocserv) |
| `sstp` | connect variants + checks + peer reachability (SSTP/accel-ppp, PPP-over-TLS) |
| `ikev2` | connect + checks + peer reachability (IKEv2/IPsec, strongSwan charon; eap-mschapv2 + psk + eap-tls) |
| `wg-c` | connect + checks + peer reachability + per-account usage/termination (WireGuard C, in-kernel wgctrl, gateway /29, + preshared-key mode) |
| `awg` | connect + checks + peer reachability + per-account usage/termination (AmneziaWG, in-kernel amneziawg DKMS module, obfuscation params, + preshared-key mode) |
| `gre` | connect + checks + peer reachability + per-account usage/termination (GRE site-to-site, in-kernel ip_gre; raw / IPsec / FOU peer modes, static and dynamic peers) |
| `mtproto` | alias: runs every MTProto phase below (MTProto Proxy, telemt) |
| `mtproto-classic` | handshake + relay to a real Telegram DC + wrong-secret control + usage (obfuscated2) |
| `mtproto-secure` | same, "dd" random-padding secret |
| `mtproto-tls` | same + FakeTLS ServerHello HMAC verified, "ee" secret |
| `mtproto-toggle` | editing an account's modes takes effect on the RUNNING daemon (no restart) |
| `mtproto-termination` | quota auto-disables the account AND the proxy stops relaying for it |
| `mtproto-adtag` | an ad tag forces middle-proxy egress and drops the inbound's Xray routing, and clearing it restores both |
| `ssh` | connect + checks + routing + user-limit + both strategies + per-account usage/termination (SSH relay, in-binary Go gateway) |
| `ssh-udp` | UDP through the relay: udpgw terminated in-process and bridged to Xray via SOCKS5 UDP ASSOCIATE, plus accounting |
| `bulk-ops` | bulk client add/sub/enable/disable + TXT/PDF export via API |
| `backup-restore` | DB export + import round-trip |
| `warp-socks` | Cloudflare warp-cli SOCKS install + egress |
| `random-cfg` | `--random` switch: randomize port + creds + webpath, then restore |
| `systemd` | `--systemd` switch: install + run the panel as a systemd unit |
| `uninstall` | `--uninstall` switch: install everything, tear down, assert clean host |
| `export-js` | host-side Node TXT/PDF export test (no VM) |

برای تست روی فقط یک سیستم‌عامل خاص هم می‌تونید از سویچ `--only` استفاده کنید:

```bash
sudo ./run.sh --only ubuntu-24
```

## دونیت

USDT-BEP20: ```0x068e3F9B46ffB7449E5b761764ebe2C3fA8A3292```

USDT-TRC20: ```TUXtcWyh5WjZBWZ1TEPLDEcZuKSZixsNX5```

USDT-ERC20: ```0x068e3F9B46ffB7449E5b761764ebe2C3fA8A3292```

TRX: ```TUXtcWyh5WjZBWZ1TEPLDEcZuKSZixsNX5```

LTC: ```ltc1qh34v0fky7dh940df4nrjwjh0nzdw3h0xdetulv```

BTC: ```bc1qyde5v9v8csenvwvardpr66u6pzlal4652kqvmv```

ETH: ```0x068e3F9B46ffB7449E5b761764ebe2C3fA8A3292```


