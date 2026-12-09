<div align="center">

# NodePanel

**Self-Hosted VPN Control Panel — Single Go Binary, Apple HIG Design, Zero-Hassle Setup**

Share secure connections with family and friends in seconds — no Linux expertise required

**English** · [简体中文](README.md)

[![Live Demo](https://img.shields.io/badge/Live%20Demo-Try%20Now-0071e3)](https://enteral11.github.io/nodepanel/en/)
[![License](https://img.shields.io/badge/License-GPL--3.0-blue)](LICENSE)
[![OS](https://img.shields.io/badge/OS-Debian%2012%2B%20%7C%20Ubuntu%2022.04%2B-orange)](#quick-start)
[![Arch](https://img.shields.io/badge/Arch-amd64%20%7C%20arm64-green)](#quick-start)
[![Docker](https://img.shields.io/badge/Docker-GHCR%20Multi--Arch-2496ed)](#docker-compose-deployment)

[**Live Demo (EN)**](https://enteral11.github.io/nodepanel/en/) · [Quick Start](#quick-start) · [Docker Deployment](#docker-compose-deployment) · [CLI Reference](#cli-commands) · [Changelog](CHANGELOG.md)

</div>

---

[![Overview](docs/images/dashboard-en.png)](https://enteral11.github.io/nodepanel/en/)

---

## Why NodePanel?

NodePanel turns any Linux VPS (even 128 MB – 256 MB RAM) into a private, modern multi-protocol proxy server powered by **sing-box** and a **pure-static Go single binary (~14 MB, ~20 MB RSS)**:

- **Zero Python / pip / Node dependencies**: Instant single-binary installation with strict SHA-256 verification.
- **Apple Human Interface Guidelines UI**: Two-layer Liquid Glass navigation + opaque grouped canvas, automatic Light/Dark/High-Contrast/Reduced-Motion support, strict CSP (zero inline JS/CSS, zero external CDNs), and **built-in English / Chinese bilingual UI**.
- **Built for real-world sharing**: Separate step-by-step setup guide link + one-time access code, universal smart subscription URL (auto-detects Karing, sing-box, Clash Verge, v2rayN/NG), traffic quotas, monthly auto-reset, and expiration auto-pause.

## Quick Start

### Option 1: Interactive VPS Installer (Debian 12+ / Ubuntu 22.04+, systemd)

Run as `root`:

```bash
bash <(curl -fsSL https://raw.githubusercontent.com/Enteral11/nodepanel/main/install.sh)
```

Takes **30 seconds – 2 minutes** (supports both public IPv4 servers with automatic Let's Encrypt HTTPS and NAT VPS environments).

<details>
<summary><b>Non-interactive Direct Installer</b></summary>

```bash
bash <(curl -fsSL https://raw.githubusercontent.com/Enteral11/nodepanel/main/install-webui.sh)
```
</details>

### Option 2: Docker Compose Deployment (Plug-and-Play Embedded `sing-box`)

NodePanel v2.3+ includes an **embedded in-process `sing-box` supervisor** (`--manage-singbox`, auto-enabled in non-systemd containers). On first boot it automatically initializes admin credentials, REALITY keys, fastest SNI, and proxy certificates, then supervises and restarts `sing-box` cleanly on every panel change:

```bash
git clone https://github.com/Enteral11/nodepanel.git
cd nodepanel
docker compose up -d
docker compose logs -f nodepanel   # Shows generated login path & initial admin password
```

Pre-built multi-arch (`linux/amd64`, `linux/arm64`) images are published automatically to `ghcr.io/enteral11/nodepanel:latest`.

## Key Features

<table>
<tr>
<td width="50%" valign="top">

**User & Traffic Management**

- Create, pause, resume, rotate credentials, and zero traffic
- Per-user **traffic quota (GB)**, **monthly auto-reset day (1–28)**, **custom notes**, and **expiration date** with automatic enforcement
- Real `total` & `expire` fields in `Subscription-Userinfo` headers
- Instant search & Apple segmented status filters (`All / Online / Paused / Expiring`)
- Pure-SVG **7-day traffic trend chart**, silent live refresh, and one-click connectivity health check

</td>
<td width="50%" valign="top">

**Protocols & Routing**

- **VLESS + REALITY + Vision** (primary, resilient to DPI)
- **Hysteria2** (QUIC-based for high packet-loss networks)
- **AnyTLS** & **TUIC** (optional fallback / low-latency)
- **Stackable Relay & Residential Proxy Egress**: `Client → Entry → Landing → Residential Proxy → Target` (user links never change)
- Custom **node name prefix** & **custom domain** support

</td>
</tr>
<tr>
<td valign="top">

**Security & Alerts**

- Built-in **RFC 6238 TOTP 2FA** (QR setup + 8 one-time recovery codes)
- **Sign Out All Devices** (session epoch invalidation)
- **Telegram Bot & JSON Webhook alerts** (80% quota warning, auto-pause, repeated failed sign-ins, expiring HTTPS cert)
- Uniform **404 stealth mode** for all unauthenticated panel routes
- Zero-downtime **HTTPS certificate hot-reload**

</td>
<td valign="top">

**Operations & Reliability**

- One-click **WAL-safe SQLite backup download & validated restore** in Web UI
- Collapsible **Sign-In & Admin Audit Logs** viewer
- Self-update with strict **SHA-256 verification** & atomic rollback (`nodepanel update`)
- Clean uninstaller (`nodepanel uninstall`, preserves data unless `--purge`)
- **English / Chinese bilingual UI** (auto-detects browser language + header toggle)

</td>
</tr>
</table>

## Supported Clients

| Platform | Recommended Clients | Notes |
| :--- | :--- | :--- |
| iOS / iPadOS | Karing, sing-box MT | Deep-link import & App Store links built in |
| Android | Karing, v2rayNG | Direct APK download links built in |
| Windows | sing-box, v2rayN | Universal subscription URL |
| macOS | sing-box, v2rayN | Apple Silicon & Intel supported |
| Clash Verge / Mihomo | Supported | Auto-detected YAML + dedicated `?target=clash` QR |

## Local Preview (Zero Setup)

Build and launch an interactive local demo with seeded realistic data in seconds:

```bash
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o nodepanel ./cmd/nodepanel
./nodepanel preview --addr 127.0.0.1:18443
```

## CLI Commands

| Command | Description |
| :--- | :--- |
| `nodepanel info` | Display panel login URL, admin username, and required firewall ports |
| `nodepanel reset-password` | Reset admin password and invalidate active sessions |
| `nodepanel reset-path` | Rotate the hidden login path |
| `nodepanel set-host <host>` | Update public IPv4 or custom domain |
| `nodepanel set-port <port>` | Switch panel HTTPS port |
| `nodepanel repair` | Rebuild `sing-box` config and restart service |
| `nodepanel nat` | Inspect or configure NAT VPS listen/public port mappings |
| `nodepanel update` | Download latest GitHub Release, verify `SHA256SUMS.txt`, and upgrade atomically |
| `nodepanel backup [file]` | Create a WAL-safe online SQLite backup snapshot |
| `nodepanel restore <file>` | Validate and restore database from a backup file |
| `nodepanel uninstall [--purge]` | Cleanly remove systemd units and binary (keeps data unless `--purge`) |

## License

Derived from [iwantruncom/renrenVPN](https://github.com/iwantruncom/renrenVPN) and distributed under **GPL-3.0**. See [LICENSE](LICENSE) and [NOTICE.md](NOTICE.md).

---

<div align="center">
<sub>If you find NodePanel useful, please consider giving it a Star ⭐</sub>
</div>
