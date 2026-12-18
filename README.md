# PoskillRMM

Self-hosted **Remote Monitoring & Management** with a web UI and a customizable agent.
One Go server (HTTPS web UI + API + agent hub, SQLite) and one Go agent for Linux, Windows, macOS and FreeBSD.

```
  Browser ──HTTPS──►┌──────────────────────┐◄──outbound WSS / HTTPS──  Agent (root/SYSTEM) on host, VM, container
                    │   PoskillRMM server  │◄──outbound WSS / HTTPS──  Agent ──LAN──► BMC (Redfish / IPMI)
  CLI tunnel ─WSS──►│ UI · API · hub · DB  │
                    └──────────────────────┘
```

**Agents only ever connect outbound** (to port 443 on your server), so managed sites need **no port forwards**.
Only the RMM server itself needs to be reachable over HTTPS.

---

## Features

| Area | What you get |
|---|---|
| **Monitoring** | CPU (avg + peak, per-core), RAM, swap, every disk/mount, network & disk throughput, load, temperatures, uptime, processes, logged-in users. Live updates + history graphs (1h → 30d). |
| **Internet speed** | Download / upload / latency / jitter, on demand or on a schedule per group. Against Cloudflare (real internet speed) or your RMM server. History graph + alerts on slow links. |
| **Console access** | Root/SYSTEM web terminal (PTY on Unix, ConPTY on Windows); in-browser **VNC**; **TCP tunnels** for RDP, SSH/SFTP, SMB, web UIs (Proxmox, TrueNAS, iDRAC…) with native clients; **IPMI Serial-over-LAN**. |
| **Backstage** | Silent background tools that never disturb the logged-in user: processes (kill), services/daemons (start/stop/restart/enable/disable — systemd, OpenRC, Windows SCM, launchd), logs (journald, syslog files, Windows Event Log, macOS unified log), network connections, sessions, reboot/shutdown. |
| **Files** | Browse all drives, upload (drag & drop), download (folders as zip), edit text files, rename, delete, mkdir. |
| **Software** | Inventory + updates + install/remove via native managers: apt, dnf, yum, zypper, apk, pacman, snap, flatpak, **winget**, Chocolatey, **Windows Update**, Homebrew, macOS softwareupdate. "Update everything" in one click or on a schedule. |
| **Automation** | Script library (bash, sh, zsh, PowerShell, cmd, Python, Perl), run on devices / groups / everything, queue for offline devices, cron schedules (scripts, speed tests, patching, reboots, agent updates), alert-triggered remediation scripts, full output history. |
| **IPMI / BMC** | Power on/off/soft/cycle/reset, one-time boot device, sensors, SEL (view/clear), FRU, SOL console, raw commands. Redfish, IPMI v2.0 lanplus, v1.5 lan, or in-band (`/dev/ipmi0`). **Auto picks the fastest protocol that works.** BMCs are reached through any agent on the same LAN. |
| **VMs & containers** | Docker, Podman, libvirt/KVM, Proxmox VE (QEMU + LXC), LXC, Hyper-V: list + start/stop/restart/kill. Guests running their own agent are **auto-nested under their host** (MAC / SMBIOS UUID / container ID). |
| **Grouping** | Automatic type groups (IPMI/BMC, Host OS, VMs, Containers) + unlimited nested custom groups (sites, customers…). Tree view **BMC → Host OS → VM/container**. |
| **Users & permissions** | Local users, user groups, 44 granular permissions, roles (4 built-in, unlimited custom), assignments scoped to **all devices or specific device groups**, superadmins, TOTP 2FA (optionally enforced), personal API tokens, full audit log. |
| **SSO** | OpenID Connect: Microsoft Entra ID, Google, Okta, Authentik, Keycloak, Auth0, Zitadel… Auto-provisioning, IdP group → user group mapping, superadmin group, email-domain allow-list, PKCE. |
| **Alerts** | CPU, RAM, disk, swap, temperature, load, network, offline, speed-test thresholds with durations, severities, ack/resolve, webhooks (Slack, Discord, Teams, ntfy, generic JSON) and **email** (HTML + text; Gmail, Microsoft 365, SendGrid, SES… presets; global list, per-rule addresses / user groups, per-user subscriptions limited to devices they can see; resolved emails and anti-flap cooldown). |
| **Agent** | Single static binary, runs as root / SYSTEM service (systemd, OpenRC, launchd, Windows SCM), self-update, remote uninstall. **Feature set chosen per enrollment token and compiled per OS/arch on the server.** |
| **HTTPS** | Always HTTPS: Let's Encrypt, your own certificate, or auto-generated self-signed (agents pin its fingerprint). Optional mode behind a TLS reverse proxy. |

### "Multiple protocols, quickest by default"

| Use | Default (fastest) | Alternatives / fallback |
|---|---|---|
| Agent control channel | Persistent **WebSocket** (WSS) | HTTPS long-polling — used automatically when a proxy/firewall blocks WebSockets, then retried |
| Terminal / files / tunnels / SOL streams | Dedicated **WebSocket** per session | HTTPS streaming (chunked up + down) |
| Remote desktop | In-browser **VNC** over the agent tunnel | RDP / SSH / SMB / any TCP via the tunnel client with native apps |
| IPMI | **Auto** — probes Redfish, lanplus and lan in parallel, uses the fastest that answers (cached 1 h) | Force Redfish, lanplus, lan or in-band per BMC |
| Speed test | Cloudflare (real internet) | RMM server (site ↔ server link) |
| Software | Native OS manager | All other installed managers (snap, flatpak, choco, winget, brew…) |
| Scripts | bash / PowerShell | sh, zsh, cmd, Python, Perl |

Transport can be pinned per group policy or per enrollment token.

---

## Quick start (Docker)

```bash
git clone https://github.com/nulljayden/poskillrmm.git && cd poskillrmm
```

Edit `docker-compose.yml`: set `RMM_PUBLIC_URL` to the HTTPS address your agents/browsers will use, and choose a TLS mode. Then:

```bash
docker compose up -d --build
```

```bash
docker compose logs poskillrmm | grep -A1 "Initial admin"
```

Open `RMM_PUBLIC_URL`, sign in as `admin`, then **Profile → set a password + 2FA**.

### TLS modes (`RMM_TLS_MODE`)

| Mode | Use when | Notes |
|---|---|---|
| `acme` | Server has a public DNS name and ports 80/443 open | Free Let's Encrypt cert, auto-renewed. Set `RMM_ACME_EMAIL`. |
| `files` | You have your own cert (internal CA, wildcard…) | `RMM_TLS_CERT`, `RMM_TLS_KEY` (PEM); reloaded automatically on change. |
| `selfsigned` *(default)* | Lab / internal | Generated on first start (10 years). Agents **pin the SHA-256 fingerprint**, so traffic is still authenticated. Browsers will warn. |
| `proxy` | Behind Traefik / Nginx Proxy Manager / Caddy / HAProxy | Server speaks plain HTTP on `:8080`; your proxy must terminate HTTPS **and pass WebSockets**. `RMM_PUBLIC_URL` must still be `https://`. |

### Environment variables

| Variable | Default | |
|---|---|---|
| `RMM_PUBLIC_URL` | `https://<hostname>` | **Set this.** URL agents and browsers use. Also used for SSO redirects. |
| `RMM_TLS_MODE` | `selfsigned` | see above |
| `RMM_LISTEN` | `:443` (`:8080` in proxy mode) | listen address |
| `RMM_HTTP_REDIRECT` | `:80` | HTTP→HTTPS redirect listener (empty to disable) |
| `RMM_LOCAL_URLS` | | LAN address(es), e.g. `https://192.168.1.10:30725`. Served with the self-signed cert (agents pin it) and given to agents as fail-over addresses, so access works by public name **and** local IP. |
| `RMM_TLS_SANS` | | extra names/IPs for the self-signed cert, comma separated |
| `RMM_ADMIN_USER` / `RMM_ADMIN_PASSWORD` | `admin` / random | first-run admin only |
| `RMM_DATA_DIR` | `/data` (Docker) | database, certs, encryption key, build cache |
| `RMM_TRUST_PROXY` | `false` | honour `X-Forwarded-For` (auto-on in proxy mode) |
| `RMM_TRUSTED_PROXIES` | private + loopback ranges | IPs/CIDRs of your reverse proxy or cloudflared; forwarded-IP headers from anyone else are ignored |

**Forgot the admin password?** The first one is in `/data/initial-admin-password.txt`. Or reset it (also clears 2FA):

```bash
docker exec poskillrmm /app/poskill-server reset-password admin
```

**Back up `/data`.** It holds `rmm.db` (SQLite, WAL) and `secret.key` (encrypts BMC passwords, SSO and SMTP secrets).

### TrueNAS SCALE

TrueNAS has no copy of the source, so `build: .` fails. Use **`deploy/truenas-compose.yml`** with
*Apps → Discover Apps → ⋮ → Install via YAML*: it builds straight from this GitHub repo (first start takes a few minutes).
Change the `/data` host path to a dataset on your pool and set your URL/email.
After the GitHub Actions workflow has published `ghcr.io/nulljayden/poskillrmm:latest` (make the package public in GitHub → Packages),
you can swap `build:` for that `image:` to skip the local build.

With `acme`, Let's Encrypt must reach the container on public ports **443 and 80** (forward WAN 443 → 30725 and 80 → 30724).
If you already run a reverse proxy (Nginx Proxy Manager, Traefik, Caddy, Cloudflare Tunnel), use `RMM_TLS_MODE: "proxy"`,
map e.g. `30725:8080`, and point the proxy at it with WebSockets enabled.

### Without Docker

```bash
make server agents
```

Then use `deploy/poskill-server.service`. Keep Go installed and `RMM_AGENT_SRC` pointing at the checkout if you want per-token custom agent builds; otherwise the prebuilt agents in `dist/agents` are served.

---

## Deploying agents

1. **Deploy Agents → New enrollment token.** Pick:
   - the **feature set** (presets: full, monitor-only, helpdesk, hypervisor) — unselected features are **compiled out** of the binary;
   - groups new devices join, transport, expiry and max devices.
2. Click **Install…** and run the one-liner:

   Linux / macOS / FreeBSD / TrueNAS / Proxmox / inside containers & LXC (as root):

   ```bash
   curl -fsSL https://rmm.example.com/install/<token>/install.sh | sudo sh
   ```

   Windows (elevated PowerShell):

   ```powershell
   [Net.ServicePointManager]::SecurityProtocol='Tls12'; irm https://rmm.example.com/install/<token>/install.ps1 | iex
   ```

   (The UI shows the right variant for self-signed certificates.) Or download a binary with the server URL and token baked in and run `poskill-agent install`. Silent install for GPO/Intune:

   ```powershell
   poskill-agent-windows-amd64.exe install --server https://rmm.example.com --token <token>
   ```

The agent installs to `/usr/local/bin/poskill-agent` (systemd/OpenRC/launchd) or `C:\Program Files\PoskillRMM\` (service *PoskillRMM Agent*, LocalSystem, auto-restart).
Config: `/etc/poskillrmm/agent.json` or `C:\ProgramData\PoskillRMM\agent.json` (root/SYSTEM only).

Agent CLI:

```bash
poskill-agent status
```

```bash
poskill-agent features
```

```bash
poskill-agent uninstall
```

**Three layers decide whether a feature works on a device** (all must allow it):
1. compiled into the binary (enrollment token),
2. allowed by policy (default policy, minus anything any of the device's groups disables) — changeable live,
3. not hard-disabled locally (`--disable terminal,files` at install; the server cannot override this — useful for sensitive boxes).

### IPMI / BMCs

- **Devices → + Add BMC**: address, credentials, protocol (Auto recommended) and a **proxy agent** on the BMC's network with the IPMI feature.
- Redfish works with no extra software. lanplus/lan/SOL need `ipmitool` on the proxy agent (the installer adds it when the IPMI feature is selected).
- Link the BMC to its host OS to get the BMC → Host → VMs tree. A host with `/dev/ipmi0` can also be managed in-band.
- BMC passwords are AES-GCM encrypted at rest and never sent to browsers.

### Remote desktop & native tunnels

- **In-browser VNC** (device → Remote access): needs a VNC server on the target.
- **RDP / SSH / SMB / web UIs with native apps**: create a personal API token (Profile), then on your PC run the agent binary as a tunnel client:

  ```bash
  poskill-agent tunnel --server https://rmm.example.com --api-token prmm_xxx --device <device-id> --target 127.0.0.1:3389 --listen 127.0.0.1:13389
  ```

  and connect `mstsc` to `127.0.0.1:13389`. The target can be any host:port the agent can reach (jump-box style). The UI generates the exact command.

---

### Windows code signing (Smart App Control / SmartScreen)

Windows 11 **Smart App Control** blocks unsigned programs it has no reputation for, and every PoskillRMM build is
unique (it embeds your server and token), so unsigned agents get blocked — at install and on every update.
Agents now test-launch an update before swapping it in, so a blocked update leaves the current agent running.

To fix it for good, have the server sign Windows agents with an Authenticode certificate that chains to a trusted CA:

| Option | Cost | Setup |
|---|---|---|
| **Azure Trusted Signing** (recommended for individuals / small orgs where available) | ~US$10 / month | Sign with `jsign` via `RMM_SIGN_COMMAND` |
| OV / EV code-signing certificate (Sectigo, DigiCert, SSL.com…) | ~US$200–600 / year | Export to `.pfx` (or cloud HSM) |

- `.pfx`: mount it into the container and set `RMM_SIGN_PFX=/data/codesign.pfx`, `RMM_SIGN_PASSWORD=...` (optional `RMM_SIGN_TIMESTAMP`). Signed with the bundled `osslsigncode`.
- Anything else (Azure Trusted Signing, HSM): `RMM_SIGN_COMMAND='jsign --storetype TRUSTEDSIGNING --keystore <region>.codesigning.azure.net --storepass "$AZ_TOKEN" --alias <account>/<profile> {file}'`.

Self-signed certificates do **not** satisfy Smart App Control. The alternative is turning Smart App Control off on the machine
(Windows Security → App & browser control); on many Windows builds it cannot be turned back on without a reset.

### Web pages (services on devices, containers and VMs)

Save web UIs that run on a device — Portainer, Proxmox, Home Assistant, a container's admin page — under the device's
**Web pages** tab (host is as seen from the device, usually `127.0.0.1`). Two ways to open them, both through the agent's
outbound connection (nothing exposed on the device's network):

- **On your computer at `127.0.0.1`** — download the connector (Web pages page), create an API token, and run it
  (Windows: double-click and paste the token once; macOS/Linux: `poskill-agent connect --server … --api-token … --save`).
  Every web page you can access is then available at `http(s)://127.0.0.1:<port>` from anywhere. The local port defaults
  to the service's own port, so apps that redirect to their own address keep working. Plain TCP — logins, WebSockets and HTTPS all work.
- **In the browser (one click)** — PoskillRMM reverse-proxies the page through the agent on a **separate origin**, so a
  proxied app can never touch your RMM session. Configure it with:

  | Variable | Example | |
  |---|---|---|
  | `RMM_WEB_URLS` | `https://rmmweb.example.com,https://10.0.0.5:30726` | addresses of the proxy origin |
  | `RMM_WEB_LISTEN` | `:8444` | extra HTTPS port for LAN access (map it, e.g. `30726:8444`) |

  A hostname in `RMM_WEB_URLS` can also point at the main port (e.g. a second Cloudflare Tunnel public hostname
  → same service, No TLS Verify); the server routes by hostname. One proxied page is active per browser at a time —
  clicking **Open** on another switches it. For the cleanest isolation use a separate hostname rather than only a separate port.

Access needs the `tunnel.use` permission on the device; adding/editing needs `devices.edit`.

## Permissions

44 permissions in 12 areas (devices, monitoring, console, files, software, backstage, automation, alerts, IPMI, virtualization, agents, administration). Examples:
`terminal.use`, `files.write`, `software.manage`, `backstage.services.manage`, `scripts.run_adhoc`, `ipmi.power`, `ipmi.console`, `virt.manage`, `agent.manage`, `roles.manage`, `audit.view`.

- **Roles** bundle permissions (built-in: Administrator, Technician, Helpdesk, Read-only; duplicate and customise).
- **Assignments** give a role to a user or user group, for **all devices** or **specific device groups** (incl. sub-groups).
- Administrative permissions (users, roles, SSO, settings, scripts library, schedules, deployment) only apply with an "all devices" assignment.
- You cannot grant permissions you don't have yourself. Superadmins bypass checks.
- Every terminal/tunnel/file/script/power/admin action is in the **audit log**.

### SSO example — Microsoft Entra ID

1. Entra → App registrations → New → Web redirect URI: `https://rmm.example.com/api/auth/sso/<id>/callback` (shown after you save the provider).
2. Certificates & secrets → new client secret. Token configuration → add **groups claim**.
3. PoskillRMM → Administration → Single sign-on → Add provider → template *Microsoft Entra ID*: issuer `https://login.microsoftonline.com/<tenant-id>/v2.0`, client ID, secret.
4. User groups → set **SSO mapping** to the Entra group object IDs, assign roles to those user groups.

---

## Security notes

- HTTPS only (HSTS, strict CSP, no inline scripts, `SameSite` + CSRF tokens on all state-changing requests, same-origin check on WebSockets).
- Passwords bcrypt(12); login rate limiting; optional enforced TOTP 2FA; sessions revoked on password change/disable.
- Each device has its own random secret (stored hashed); enrollment tokens can expire / be revoked / be limited.
- Agent updates are downloaded only from the server and verified by SHA-256 before replacing the binary.
- The agent runs as root/SYSTEM **by design** — protect admin accounts with SSO/2FA and keep scopes tight.

## Development

```bash
make test
```

```bash
make server agent
```

Layout: `cmd/rmm-server`, `cmd/rmm-agent`, `internal/server` (API, hub, RBAC, SSO, builder, alerts, scheduler, embedded web UI in `internal/server/web`), `internal/agent` (one file per feature, excluded with build tags `no_<feature>`), `internal/proto` (wire protocol).

### Known limitations

- Remote desktop is VNC-in-browser or RDP/VNC via tunnel; there is no built-in screen capture of the console session (yet).
- SSO is OpenID Connect only (no SAML).
- Windows terminal needs Windows 10 1809 / Server 2019 or newer (ConPTY).
- Homebrew operations run as the Homebrew owner (brew refuses root).
- SQLite comfortably handles hundreds to low thousands of agents at a 15 s metrics interval; raise the interval for very large fleets.

Vendored browser libraries: xterm.js (MIT), noVNC (MPL-2.0, bundled unmodified), qrcode-generator (MIT) — licenses in `internal/server/web/vendor/`.
