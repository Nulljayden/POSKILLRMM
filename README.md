# Portico – self-hosted home page / dashboard

A homelab start page in the spirit of Homarr, Dashy, Homepage and Home Assistant dashboards:

- **Drag-and-drop grid**: move and resize every widget, set the columns, row height and spacing per dashboard.
- **API stats**: poll any JSON API (TrueNAS, Proxmox, AdGuard, *arr, Jellyfin…) and show values, with history sparklines. A **Test** button lists every value the API returns so you can click one to add it, with no coding needed.
- **SSO app launcher**: a ⠿ menu in the top bar, Google-style, plus a widget. Each user sees the apps they're allowed to open, pulled from **Authentik**, a manual list, or any JSON feed.
- **Themes**: 8 presets plus custom colors, wallpaper, glass blur and opacity. You can set them site-wide, per user and per dashboard. Each widget can have its own colors too.
- **Multiple users and shared dashboards**: share with a user, a group, everyone, or publicly (no login).
- **Permissions**: global roles (admin / user / viewer) plus per-dashboard view / edit / manage.
- **Plugins**: every widget and every app source is a small drop-in folder or file. You can add your own without rebuilding.
- **Login options**: local accounts, OpenID Connect ("Sign in with Authentik/Authelia/Keycloak"), or a trusted forward-auth header.
- **Single container**: SQLite database in `/data`, no external database needed.

---

## Quick start (Docker)

```bash
git clone <this repo> portico && cd portico
docker compose up -d --build
```

Open `http://<host>:3000`. The first visit asks you to create the admin account.
A starter "Home" dashboard is created for you.

**Back up `./data`.** It holds the database (`portico.db`) and your plugins.

### Without Docker

Requires Node.js 22.13 or newer.

```bash
npm ci --omit=dev
npm start            # DATA_DIR=./data PORT=3000 by default
```

---

## Using it

| Want to… | Do this |
|---|---|
| Move or resize widgets | **✏️ Edit** (top right) → drag a widget to move it, drag the blue corner to resize. Other widgets get pushed down automatically. |
| Add a widget | Edit → **＋ Add widget** → pick a type → configure. |
| Change look | **Profile → Your theme** (just you), **Dashboard settings → Look & feel** (everyone viewing that dashboard), **Admin → Site** (default for everyone). Each widget also has its own colors under **Appearance**. |
| Share a dashboard | Edit → **👥 Share** → add users/groups/everyone/public with *view*, *edit* or *manage*. |
| Fill the ⠿ app launcher | **Admin → App sources** → add Authentik (or a manual list). |
| Back up or copy a dashboard | Edit → **📤 Export** / avatar menu → **📥 Import**. Exports never include passwords or tokens. |

Press **/** anywhere to jump to the search bar widget.

### Permissions model

**Global role** (Admin → Users):

| Role | Can do |
|---|---|
| `admin` | Everything: all dashboards, users, groups, app sources, site settings |
| `user` | Create their own dashboards; access whatever is shared with them |
| `viewer` | Read-only everywhere, even if a share says "edit" |

**Per-dashboard share level:**

| Level | Can do |
|---|---|
| `view` | See the dashboard |
| `edit` | + add, configure, move and remove widgets; rename; change theme |
| `manage` | + change who it's shared with (can't grant more than they have) |
| owner | + delete the dashboard |

Share targets: a **user**, a **group**, **everyone** (anyone signed in), or **public** (no login, view only).
To make a public dashboard the landing page for logged-out visitors, share it as Public. Then pick it in **Admin → Site → Public home page**.

**Secrets** (API tokens and passwords in widgets and app sources) are kept on the server only. Browsers, including those of people who can edit, see only a placeholder. Exports strip them. If someone changes a widget's URL to a different host, the saved secret is dropped and has to be typed in again. This stops an editor from redirecting your token to a server they control.

---

## API Stats widget, a worked example (TrueNAS)

1. In TrueNAS, open the user menu → **API Keys** → Add, and copy the key.
2. In Portico: Edit → Add widget → **API Stats** → preset **"TrueNAS SCALE – system info"**.
3. Fix the URL host, paste the key into **Token**, then click **🔌 Test connection**.
4. Every value in the response is listed. Click any line to add it as a displayed value, then pick a format (bytes, percent, duration…).

Path syntax for "JSON path":

| Path | Meaning |
|---|---|
| `data.cpu` | property |
| `loadavg[0]` | first item of an array |
| `items.length` | number of items |
| `disks.*.size` | that field from every item |
| `disks.*.size.$sum` | total of them (`$avg`, `$min`, `$max`, `$count`, `$first`, `$last` also work) |

Formats: auto, number, bytes, percent (0-100), ratio (0-1 → %), duration (seconds), up/down, date, text.
**Multiply by** scales values (for example, 1000 to turn seconds into ms). **Warn above** turns the number red.

Turn on **Ignore TLS certificate errors** for self-signed certs. It's on by default for homelab convenience.

---

## SSO

There are two separate features here. You can use either or both.

### 1. Logging in to Portico with SSO (OIDC)

Create an OAuth2/OpenID provider and application in your IdP:

- **Redirect URI**: `https://<your-portico>/auth/oidc/callback`
- **Scopes**: `openid profile email` (+ `groups` if you want group sync)

Then set the environment variables:

| Variable | Purpose |
|---|---|
| `OIDC_ISSUER` | Issuer URL. In Authentik it's `https://auth.example.com/application/o/<app-slug>` |
| `OIDC_CLIENT_ID` / `OIDC_CLIENT_SECRET` | From the provider |
| `OIDC_REDIRECT_URI` | Optional. Set it if Portico can't work out its public URL (behind a proxy) |
| `OIDC_LABEL` | Button text |
| `OIDC_AUTO_CREATE` | `false` = only existing Portico users may sign in (default `true`) |
| `OIDC_DEFAULT_ROLE` | Role for new SSO users (`user` by default, or `viewer`) |
| `OIDC_ADMIN_GROUP` | Members of this IdP group become Portico admins |
| `OIDC_SYNC_GROUPS` | `true` = mirror IdP groups into Portico groups on each login, so you can share dashboards with IdP groups |
| `OIDC_SCOPES` | Default `openid profile email groups` |
| `OIDC_INSECURE_TLS` | `true` if your IdP uses a self-signed cert |

SSO users are matched to existing Portico accounts by **username**. Only point Portico at an IdP you control.

**Forward-auth alternative:** if Authelia or Authentik's proxy outpost already protects Portico, set `AUTH_PROXY_HEADER=Remote-User`. Portico then trusts that header. **Also set `AUTH_PROXY_TRUSTED` to your proxy's IP.** Otherwise anyone who can reach port 3000 directly could fake the header.

### 2. Pulling SSO applications into the app launcher

**Admin → App sources → ＋ Authentik**:

- **URL**: `https://auth.example.com`
- **API token**: Authentik → Directory → Tokens and App passwords → create an *API Token* for an admin or service account
- **Filter apps per signed-in user** (on): Portico finds the Authentik user with the same username (or email) and shows only the apps their Authentik policies allow. Icons, descriptions and groups (shown as categories) come straight from Authentik.

You can also use **Manual list** sources, with *Visible to groups* to show different lists to different people. A **JSON feed** source works with any other system that can output a list of apps as JSON.

---

## Other environment variables

| Variable | Default | Purpose |
|---|---|---|
| `PORT` | `3000` | Listen port |
| `HOST` | `0.0.0.0` | Listen address |
| `DATA_DIR` | `./data` (`/data` in Docker) | Database and plugins |
| `TRUST_PROXY` | – | `true` behind a reverse proxy, so client IPs and https detection work |
| `COOKIE_SECURE` | – | `true` when served over HTTPS |

---

## Extending: write your own widget

A widget is a folder with two files, plus an optional stylesheet:

```
data/plugins/widgets/pihole-top/
  index.js     ← runs on the server: settings form + data fetching
  client.js    ← runs in the browser: draws the widget
  style.css    ← optional
```

**index.js**
```js
export default {
  type: 'pihole-top',                 // unique id
  name: 'Pi-hole top domains',
  icon: '🕳️',
  description: 'Shows the most-queried domains',
  defaultSize: { w: 4, h: 3 },        // grid cells
  refresh: 60,                        // seconds between fetches
  schema: [                           // becomes the settings form automatically
    { key: 'url', label: 'Pi-hole URL', type: 'url', required: true },
    { key: 'token', label: 'API token', type: 'secret' },   // never sent to browsers
    { key: 'count', label: 'How many', type: 'number', default: 5 },
  ],
  async fetch(config, { http, user }) {          // optional; return value → client
    const r = await http.request(`${config.url}/api/stats/top_domains?count=${config.count}`, {
      headers: { 'X-FTL-SID': config.token }, insecure: true,
    });
    if (!r.ok) throw new Error(`HTTP ${r.status}`);   // shown in the widget
    return r.json;
  },
};
```

**client.js**
```js
export function render(el, { config, data, h, fmt, icon, meter, sparkline }) {
  el.append(h('ul', {}, (data?.domains || []).map((d) => h('li', {}, `${d.domain} – ${fmt.number(d.count)}`))));
  // return a function here if you start timers; it's called before the next redraw
}
```

Restart Portico and it shows up in **Add widget**. Notes:

- Field types for `schema`: `text`, `url`, `number`, `textarea`, `checkbox`, `select` (`options: [['value','Label'], …]`), `color`, `secret`, `icon`, `kv` (header list), `list` (repeatable rows with their own `fields`), `section`. Show a field only when another field has a certain value with `showIf: { authType: ['bearer','basic'] }`. Add `help: '…'` for hint text.
- The `fetch` context gives you `http.request(url, {method, headers, body, insecure, timeout})`, `http.ping(url)`, `http.getPath(obj, 'a.b[0]')`, `http.authHeaders(config)`, `history.push(number)` / `history.get(n)` (stored sparkline data), `getApps(user)`, `user`, and `test` (true when the editor's Test button runs it).
- Set `testable: true` to get a Test button in the editor, and `perUser: true` if the data depends on who's viewing (results are cached per user).
- Presets: `presets: [{ name, help, config: {...} }]`.

The built-in widgets in `./widgets/` are good examples to copy from.

## Extending: write your own app source

Drop a single file into `data/plugins/appsources/`:

```js
export default {
  type: 'my-idp',
  name: 'My IdP',
  description: 'Apps from my identity provider',
  schema: [{ key: 'url', label: 'URL', type: 'url' }, { key: 'token', label: 'Token', type: 'secret' }],
  async list(config, { user, http }) {
    // return [{ name, url, icon, description, category }]
  },
};
```

---

## Project layout

```
server/        Express API, auth, OIDC, permissions, SQLite (node:sqlite)
widgets/       built-in widget plugins (index.js = server, client.js = browser)
appsources/    built-in app-launcher sources (authentik, manual, json-feed)
public/        the web UI (plain JavaScript modules, no build step)
```

Icons: type an emoji, an image URL, or a name from [dashboard-icons](https://github.com/walkxcode/dashboard-icons) such as `proxmox`, `plex` or `home-assistant`. Those load from the jsDelivr CDN.
