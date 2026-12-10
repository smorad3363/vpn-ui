[English](/README.md) | [فارسی](/README_FA.md) | [العربية](/README_AR.md) | [中文](/README_ZH.md) | [Español](/README_ES.md) | [Русский](/README_RU.md) | [Türkçe](/README_TR.md)

<p align="center">
  <img src="./media/logo.png" alt="STARGATE-UI Logo" width="260">
</p>

本项目是 **[3X-UI](https://github.com/MHSanaei/3x-ui)** 面板（2.9.3 版本）的增强版。本项目旨在添加多种协议，并将其打造成一个支持 **Xray-core** 各项功能的综合性面板。

![总览](./media/overview.png)

## 新增协议

- PPTP
- L2TP (RAW)
- L2TP/IPsec
- OpenVPN
- OpenConnect (cisco)
- SSTP
- IKEv2
- WireGuard (C)
- AmneziaWG（混淆版 WireGuard）
- GRE（路由器之间的站点到站点隧道，可选择通过 IPsec 加密）
- MTProto Proxy (Telegram)
- SSH

## 新增功能

- **多管理员**，按 Inbound 授权，每个管理员只能看到分配给他的 Inbound
- **分销商**账户，流量额度由管理员充值计量，且只能消耗在分配给它的 Inbound 上
- 支持 **Client to Client** 功能，甚至可以实现 **Cross Inbound**（L2TP 用户与 OpenVPN 用户之间的内部互联）
- 为 **Shadowsocks** 协议新增了 **AES-256-GCM** 和 **AES-128-GCM** 两种 **Encryption**
- 在 **Inbound** 和 **Outbound** 中支持 **XHTTP Object**
- **[WARP-CLI](https://github.com/Sir-MmD/warp-cli)**（Cloudflare 官方版本）自动安装脚本
- 经过[补丁修复的 **Xray-core**](https://github.com/Sir-MmD/Xray-core) 修复 **Shadowsocks** 的「Unsupported Cipher」错误，并将 **AnyTLS**、**TUIC (v5)** 和 **NaiveProxy** 作为原生协议加入，使它们无需第二个核心即可使用按账户流量统计、速度限制、设备数量限制和在线连接检测
- 支持**服务器裸 IP 的真实 SSL**，即使没有域名也可以使用；Let's Encrypt 可以签发名称直接为该 IP 地址的证书
- 证书续期会在**不重启面板**的情况下生效，因此证书更新过程中不会导致用户连接中断
- 将所有文件（Geofile、Xray-core 以及 Backend 内核）打包进单个二进制文件中
- 以 **TXT** 和 **PDF** 格式导出账户链接
- 支持**冻结（Freeze）**账户
- 为客户端和 Inbound 新增 **checkbox**
- **Bulk Operation** 功能：
    * 批量修改账户流量
    * 批量修改账户时长
    * 批量启用/禁用账户
    * 批量删除账户
    * 批量删除 Inbound
    * 批量**冻结/解冻**账户


- AnyTLS
- TUIC (v5)
- NaiveProxy

此外，以下三个协议直接加入了补丁版 Xray-core，因此由核心本身提供服务，而不是依赖独立 daemon，并且同时支持作为 **Inbound** 和 **Outbound**：

## 本 Fork 的新增功能

在上游 STARGATE-UI 的基础上，本 Fork 增加了更多账户管理、共享凭据、Telegram 和 SSH 功能：

- **基于用户名/密码的协议共享 VPN 凭据**：SSH、OpenVPN、L2TP、PPTP、IKEv2、SSTP 和 OpenConnect 可以为同一个账户使用**统一的用户名和密码**，并在该账户的所有 Membership 之间共享。
- **集中式凭据管理**：在 Web 面板中修改共享用户名或密码后，新凭据会同步到该账户的其他 Membership，并保持各协议配置一致。
- **增强 Telegram Bot 自动化**：加入 Inline 菜单以及面向分销商的账户管理流程。
- **Telegram 分销商 Bot**：分销商可以查看余额和被分配的 Inbound，并直接通过 Telegram 创建、续费、修改流量/期限、重置流量、启用/禁用和删除账户。
- **分销商权限与账户归属控制**：分销商只能操作分配给自己的 Inbound 和所属账户。
- **Telegram 分销商绑定**：可在 Web 面板中为分销商绑定和管理 Telegram ID。
- **Telegram Subscription 链接**：分销商创建或续费账户时，可以同时收到该账户已配置的 Subscription 链接。
- **Telegram 到期提醒**：支持在账户到期前发送可配置的提醒，并可选择在到期时发送通知；每个提醒事件都会保存状态，避免重复发送。
- **Web 面板中的 Telegram 提醒设置**：提醒任务周期、预警天数以及到期通知均可在 Telegram 设置中修改。
- **可配置的 SSH 登录后消息**：交互式 SSH 认证成功后，可以显示可选消息，包括用户名、状态、到期时间、剩余时间、已用流量、剩余流量和客户端 IP。
- **Web 面板中的 SSH 消息控制**：可在 SSH 设置中启用/禁用该功能并编辑消息模板。
- **Account / Inbound 同步改进**：分销商操作或凭据修改后，账户级数据会继续与协议 Membership 保持同步。
- **Telegram 提醒状态持久化**：提醒发送状态保存到数据库，使定时任务重复运行时保持幂等。
- **修复 Telegram CPU 设置界面**中的控件标记问题。

> 使用密钥、证书、UUID、Secret 或其他协议专用认证方式的协议仍使用其原生凭据，不会被强制转换为用户名/密码模式。

## 已测试的操作系统


| | 发行版 |版本 |版本 |
|:---:|:---|:---:|:---:|
| <img src="https://cdn.simpleicons.org/ubuntu" width="32" height="32" alt="Ubuntu"> | **Ubuntu** | `24.04` | `26.04` |
| <img src="https://cdn.simpleicons.org/debian" width="32" height="32" alt="Debian"> | **Debian** | `12` | `13` |
| <img src="https://cdn.simpleicons.org/fedora" width="32" height="32" alt="Fedora"> | **Fedora** | `43` | `44` |
| <img src="https://cdn.simpleicons.org/almalinux/2F80ED" width="32" height="32" alt="AlmaLinux"> | **AlmaLinux** | `9` | `10` |
| <img src="https://cdn.simpleicons.org/rockylinux" width="32" height="32" alt="Rocky Linux"> | **Rocky Linux** | `9` | `10` |
| <img src="https://cdn.simpleicons.org/centos" width="32" height="32" alt="CentOS Stream"> | **CentOS Stream** | `9` | `10` |
| <img src="https://cdn.simpleicons.org/archlinux" width="32" height="32" alt="Arch Linux"> | **Arch Linux** | `Rolling` | |


> [!IMPORTANT]
> 强烈建议务必将面板安装在已测试的操作系统上；因为新内核在其他操作系统上无法正常工作的可能性很高！

> [!NOTE]
> **AmneziaWG 仅支持 Debian 12/13 与 Ubuntu 24.04/26.04。**
> 与其他所有协议不同，AmneziaWG 并未包含在任何发行版的内核中：面板会在初始化过程中在您的服务器上编译它的内核模块。该模块目前在两种情况下会编译失败。在**内核 7.1 及更新版本**（Fedora 43/44、Arch）上，内核已移除该模块仍在使用的 `ipv6_stub` 符号。在 **AlmaLinux、Rocky Linux 与 CentOS Stream** 上，回溯移植的 RHEL 内核与该模块的兼容层相互冲突，而 EL10 更是完全无法被其识别。这两者都是 AmneziaWG 原始模块自身的限制，相关修复在上游项目中仍未合并，因此并不是面板可以通过配置绕开的问题。
> 初始化过程会检测到这一点并提示您，而不会静默失败。**其他所有协议在全部已测试的操作系统上均可正常工作。**

## 安装面板

### 全新安装

请在使用 systemd 的 amd64 Linux 服务器上运行安装脚本。脚本会下载最新发布的二进制文件。

```bash
curl -Ls https://raw.githubusercontent.com/smorad3363/vpn-ui/refs/heads/main/deploy.sh | sudo bash
```

### 升级已安装的 Stargate

安装脚本会检查现有的 Stargate 二进制文件和数据库，并在升级前备份这两个文件。

```bash
curl -Ls https://raw.githubusercontent.com/smorad3363/vpn-ui/refs/heads/main/deploy.sh | sudo env REQUIRE_EXISTING=1 bash
```

## 卸载面板

```bash
sudo /opt/stargate-ui/stargate-ui-amd64 --uninstall
```

> [!NOTE]
> 数据库路径、systemd 服务以及所有默认端口均已更改，因此您可以将本面板与您的其他面板并存安装，而不会产生任何问题。

## 新增协议与 Xray-core 内核的交互方式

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

## RBridge 如何整合非 RADIUS 协议

WireGuard (C)、AmneziaWG 以及 IKEv2 的 **PSK** / **EAP-TLS** 模式使用公钥或证书进行认证，因此不会与 RADIUS 进行往返交互；若不加处理，它们将没有会话记录、没有流量计费，也没有 **User Limit** 限制。**RBridge**（Radius Bridge）正好弥补了这一空缺：在每个流量统计周期里，它的 **Sweeper** 会轮询（poll）每个协议的活动隧道，执行配额（quota）、禁用以及每账户的 **User Limit** K（并将多余者用 evict 驱逐），然后把存活的会话汇入 RADIUS 协议本就在用的同一套内置 **RADIUS** 会话注册表与 **nftables** 计费之中。如此一来，基于密钥的协议在用量、配额和设备数限制上表现完全一致，并通过同一个 Xray **dokodemo-door** 数据平面出网。

对于两个基于密钥的隧道协议，即 **WireGuard (C)** 和 **AmneziaWG**，取值为 K 的 **User Limit** 会为每个账户分配 K 个设备位：K 对密钥、K 份配置和 K 个互不相同的隧道 IP，每台设备一份配置。这与商业服务商采用的模型相同，也正因如此，同一个账户才能同时在手机、笔记本和路由器上使用，而不会让多台设备争抢同一把密钥。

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

## 从源码编译

```bash
git clone https://github.com/smorad3363/vpn-ui.git && cd vpn-ui
./build.sh
```

## E2E 测试

![E2E 测试](./media/test_unit.png)

本项目在 `test_unit` 文件夹中设计了一套完整的、使用 Python 编写的 **E2E** 测试，您可以直接使用它。步骤如下：

1. 进入 `test_unit` 文件夹，在 `config.toml` 中填写您想要的配置。
2. 运行 `setup.sh` 脚本。
3. 将编译好的二进制文件放入 `test_subject` 文件夹中。
4. 以 `sudo` 权限运行 `run.sh`。

> [!IMPORTANT]
> 完整的 E2E 测试非常耗时；如果您只对项目做了一处小改动，最好使用 `--tests` 开关只测试相应的那一部分：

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

如果只想在某一个特定的操作系统上进行测试，也可以使用 `--only` 开关：

```bash
sudo ./run.sh --only ubuntu-24
```

## 捐赠

🔹USDT-BEP20: ```0x068e3F9B46ffB7449E5b761764ebe2C3fA8A3292```

USDT-TRC20: ```TUXtcWyh5WjZBWZ1TEPLDEcZuKSZixsNX5```

USDT-ERC20: ```0x068e3F9B46ffB7449E5b761764ebe2C3fA8A3292```

TRX: ```TUXtcWyh5WjZBWZ1TEPLDEcZuKSZixsNX5```

LTC: ```ltc1qh34v0fky7dh940df4nrjwjh0nzdw3h0xdetulv```

BTC: ```bc1qyde5v9v8csenvwvardpr66u6pzlal4652kqvmv```

ETH: ```0x068e3F9B46ffB7449E5b761764ebe2C3fA8A3292```
