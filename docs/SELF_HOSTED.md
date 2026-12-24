# Self-Hosting Memo

Memo can run as a real, always-on service on its own machine — a Raspberry
Pi, a home server, a VPS — instead of being tied to one computer's desktop
session. This page covers everything that's specific to that setup: how to
install just the headless server, how to secure it, and how to manage it
without ever opening a desktop window on the server itself.

Everyday use is unchanged: point your regular desktop or mobile Memo app at
the server's address and it works exactly like a local instance — full
feature parity, nothing server-specific to learn on the client side.

---

## 1. Installing just the server

Two ways to get the headless backend with no Flutter desktop app installed
on the machine:

### Native install

```bash
curl -fsSL https://data.memocpp.com/get-memo-server.sh | bash
```

Auto-detects Linux x86_64, Linux arm64 (Raspberry Pi and other ARM boards),
and macOS. Re-running the same command later updates an existing install in
place (binaries refreshed, config/data preserved) — safe to re-run anytime.
On a fresh Linux install it offers to set the backend up as a systemd
service right away (see [§3](#3-running-as-a-service-systemd)).

This is `get-memo.sh`'s headless sibling — same release archives, same
`~/.memo` layout, same PATH wrapper — it just skips copying the desktop
binary, its Flutter assets, and the application-menu entry, since a
server has no display to show them on.

### Beta vs. stable channel

Two separate script/archive pairs exist, matching the desktop installer's
own `get-memo.sh` / `get-memo-beta.sh` split:

| Script | Archives it pulls | Updated by CI on |
|---|---|---|
| `get-memo-server.sh` (stable) | `memo.tar.gz` / `memo_arm.zip` / `memo-mac.zip` | A `vX.Y.Z` tag push (a real, tagged release) |
| `get-memo-server-beta.sh` | `memo_beta.tar.gz` / `memo_arm_beta.zip` / `memo-mac_beta.zip` | **Every push to `main`** |

The Linux x86_64 **AppImage** follows the same two channels but is a direct download, not something these scripts install: `memo.AppImage` (stable, updated on a tag push) and `memo_beta.AppImage` (every push to `main`), both under `data.memocpp.com`. The ARM64 build has no AppImage yet.

Take the stable one: everything on this page is in it. The beta is for trying
a change before it is released; it is rebuilt on every push. Re-running either
script later updates an existing install in place the same way; switching
from stable to beta (or back) is just running the other script once.

### Docker / CasaOS

```bash
docker compose -f docker/docker-compose.yml up -d
```

A multi-arch (amd64 + arm64) image is published automatically to
`ghcr.io/bugraakdemir/memo-backend` on every push. See
[`docker/README.md`](../docker/README.md) for the full compose file, volume
layout, and CasaOS-specific notes.

---

## 2. Securing it: auth modes

A server bound only to `127.0.0.1` (the desktop app's own local backend)
never requires a credential from programs on that computer. A request passed
on by a tunnel or your own reverse proxy is not one of those: since 5.3.0 it
needs a credential even when Memo listens on `127.0.0.1` only (if your proxy
already asks for a login, choose `none` below). Web pages open in a browser on
that computer are not one of those either: Memo refuses requests that come from
another website.

> **Your own reverse proxy MUST pass the `Host` header on, and `X-Forwarded-For`
> too.** Only by these headers can Memo tell a visitor from a program on the
> server. nginx passes neither on by itself: with a bare
> `proxy_pass http://127.0.0.1:8090;` every visitor looks like the server itself
> and **nobody is asked for a login** (only sending from a browser ends in "403
> forbidden"). `Host` alone is not enough when Memo is opened by an IP address or
> the server's own name. For nginx:
>
> ```nginx
> proxy_set_header Host $host;
> proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
> ```
>
> Caddy and Traefik send both by themselves. To check, open the address on
> another device in a private window: Memo must ask for a login.

On a computer where not every program is trusted (apps in a sandbox reach
`127.0.0.1` too), start Memo with `MEMO_LOCAL_TOKEN_FILE=/path/only/you/can/read`.
Memo writes a new key there at every start, and every request from that computer
needs it as `Authorization: Bearer KEY`, pages included. Memo's own window and the
`memo` commands read the file when they run with the same variable. The gateway
(`/v1/`) and connected agents (`/mcp`) go on with the keys you made for them, and
the modes below stay what they are for other devices.

The moment it's reachable from the network (`--lan`, Docker's port mapping,
Tailscale, ngrok), one of four auth modes applies:

| Mode | What it checks | When to use it |
|---|---|---|
| `none` | Nothing — anyone who can reach the port gets in | Never on a real network. A visible warning is shown everywhere (Settings, `--lan` startup log, `memo remote status`) whenever this is active on an exposed listener. Memo's own Tailscale and ngrok tunnels refuse to start in this mode. |
| `token` (default) | A per-device token | The default and simplest option — pair each device once, revoke individually if one is lost. |
| `password` | Username + password (argon2id-hashed), a short-lived signed session token per login | When you'd rather type a password than copy a token to each device. |
| `token_password` | Either a valid device token **or** a valid session — either satisfies | Want both options available at once (e.g. tokens for your own devices, a password for occasional access from somewhere else). |

Password-mode logins are rate-limited independently of the general API
limiter: a couple of free attempts, then exponential backoff — a trivial
`admin`/`admin` script hits multi-minute waits within a dozen guesses.

Set the mode from Settings → Remote Access on desktop, or over SSH:

```bash
memo remote set-mode token_password --username you --password 'a real password'
memo remote list-devices
memo remote add-device "My Phone"      # prints its token once — copy it now
memo remote revoke-device <id>
```

These commands need no token on the server itself, whatever the mode is:
`memo remote add-device` is the way to a first token. Pass `--token` only when
the request goes through a container, a proxy or a tunnel (with Docker, run
them inside: `docker exec memo /app/memo remote add-device "My Phone"`).

On top of that, `password`/`token_password` modes support a real **multi-account
model**: an admin account plus any number of user accounts, each with its
own password and its own set of seven granular permissions (Models, Memory,
Agent, Calendar, WhatsApp, Telegram, Routines) an admin can grant or deny.
With none of them an account can only chat: it cannot read the calendar, the
memory, task lists, routines or messages, and Memo leaves them out of its
answers. The chats themselves are the same for every account.
This is still access control to one shared backend, not per-account
separate memory/data (see [§6](#6-known-limitations)) — but it's no longer
just "how one person authenticates to their own server." Manage accounts
from Settings → Accounts on desktop, or over SSH:

```bash
memo remote list-accounts
memo remote add-account "friend" --role user --perm models,agent,routines
memo remote delete-account <id>
```

`add-account` defaults `--role` to the most restrictive `user` role with no
permissions granted; pass `--perm` to turn specific ones on. Omit
`--password` to be prompted for it interactively (hidden input) instead of
putting it in shell history.

> **The first account:** open `http://<server>:8090` in a browser or enter
> the address in the phone app, and create your account there. Memo asks for a
> **setup code**, so that nobody else on your network can be first. The
> installer prints it, `memo remote status` shows it over SSH, and it is in the
> log of the service (`journalctl --user -u memo.service | grep "setup code"`)
> or of the container (`docker logs memo`). It changes with every restart and
> is gone once the account exists. On the computer Memo runs on no code is
> needed.

A new password needs at least 10 characters; passwords from before 5.3.0 keep
working.

---

## 3. Running as a service (systemd)

```bash
memo service install --lan     # installs, enables, and starts it now
memo service status
memo service uninstall
```

This installs a **systemd `--user`** service (`~/.config/systemd/user/
memo.service`) — no root/sudo needed, matching a single-user self-hosted
setup. It restarts automatically on failure.

Such a service normally ends with your last login session, so closing SSH would
stop Memo. `memo service install` therefore also turns on *lingering* for your
account: Memo keeps running after you log out and starts with the machine. If
that is not allowed on your system it prints the command to run once:

```bash
sudo loginctl enable-linger $(whoami)
```

---

## 4. Managing it entirely over SSH

Everything above is reachable without ever installing a desktop app on the
server:

```bash
memo config get llama.port           # read any config.yaml key
memo config set llama.ctx_size 16384 # write one, also while Memo is running
memo remote status                   # auth mode, addresses, warnings
memo service status                  # is it running?
memo doctor                          # is everything there, and what to do if not
```

`memo config set` hands the change to the running Memo (another port:
`--port`), so it is not lost. A model that is already loaded keeps its old
settings until it is started again; `memo service restart` applies everything.

`memo config` deliberately refuses anything under `remote_access.*` — that
section has its own commands above, because a few of its fields (the
password hash, the device list) need real validation a raw config edit
would bypass.

For the rare moment nothing else is reachable, a minimal built-in web page
(no separate install — it's baked into the backend binary) is served at
`http://<server-ip>:<port>/`: chat, basic model/provider settings, and a
Remote Access panel with the current auth status and a restart button. It's
intentionally not a full admin panel — device/auth-mode management stays on
the desktop app or the CLI, both of which already do real validation this
static page would otherwise have to duplicate.

---

## 5. Connecting a client to it

The same Flutter client runs on desktop, in a browser, and on Android/iOS —
there is no separate mobile app (the standalone `mobile/` project was retired
in 2026-09). Whichever one you use, it points at the server the same three ways:

| Mode | How it works | Best for |
|------|-------------|----------|
| **Local (LAN)** | Direct `ip:port` — `:8090` is filled in for you when you omit it | Home/office, same network |
| **Tailscale** | A fixed `*.ts.net` address from the backend's embedded tsnet tunnel, entered once. By default only your own Tailscale devices reach it, at `http://<name>.ts.net:8090`: enter it exactly as Memo shows it. With "Anyone who knows the address" (Funnel) it is `https://<name>.ts.net` on the public internet, and the sign-in is what protects it; an address switched on before 5.3 stays there until you stop Tailscale, choose "Only my own devices" and connect again | Anywhere, with no re-pairing — the backend self-heals a dropped tunnel |
| **ngrok** | The tunnel URL the backend's ngrok integration reports | Anywhere, without setting Tailscale up |

An `X-Memo-Token` header is sent with every request when an access token is
configured (Settings → Remote Access). On a phone the setup wizard asks for the
address and token up front, because a phone has no local backend to fall back
to — see [Memo on your phone](../obsidian-doc-en/Memo/Mobile%20App.md).

---

## 6. Known limitations

- **No built-in TLS yet.** Memo's own listener is plain HTTP. For traffic
  leaving your LAN, put it behind something that terminates TLS — your own
  reverse proxy (with the two headers from section 2, otherwise nobody is asked
  for a login), or Memo's built-in Tailscale/ngrok tunnels (both already
  encrypt the transport for you, no extra setup).
- **`memo service` is Linux-only** (systemd). No launchd unit for macOS yet.
- **Tailscale is switched in Settings only.** An ngrok tunnel can be opened
  from the terminal chat with `/remote`; everything is closed again with the
  one button in Settings › Remote access.
- **Accounts share one backend, not isolated data.** Multiple accounts on
  one server get their own login and their own permission toggles, but
  memory/chat history/models are still one shared store — this is
  permission-gating, not per-user data isolation. Real per-user isolation
  is a separate, not-yet-started roadmap item.
- **Agent permission is one switch per account.** Without the `agent`
  permission an account gets no agent tools, cannot see or start Self-Driving lists,
  cannot create, change or run routines (with `routines` it can read and delete
  them) and cannot answer approval questions, also inside somebody else's project
  chat; it can't yet scope down to individual tools (e.g. allow `write_file`
  but not `run_command`). Settings that count for everybody (system prompt,
  skills, Orchestra, web search) are changed by an admin only.
- **`agent` and `models` reach further than their names.** With `agent` an
  account can run commands on the computer Memo runs on, and a command reaches
  everything that is stored there, the calendar and the memory too. With
  `models` it chooses which service the chats of all accounts go to. Give these
  two only to people you trust with all of it.

---

*See also: [Features](FEATURES.md#remote-access--self-hosting) ·
[Docker/CasaOS](../docker/README.md) · [API Reference](API_REFERENCE.md)*
