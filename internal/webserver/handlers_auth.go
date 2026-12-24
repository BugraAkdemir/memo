// SPDX-License-Identifier: AGPL-3.0-or-later

package webserver

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"memo/internal/config"
	"memo/internal/remoteauth"
)

// isRemoteLoginPath reports whether path is the password-login endpoint
// (including the /api/v1/ alias) — exempt from remoteAuthMiddleware's
// credential check for the same reason isSwarmWorkerAddPath is: you need to
// call this endpoint precisely because you don't have a credential yet.
func isRemoteLoginPath(path string) bool {
	return path == "/api/auth/login" || path == "/api/v1/auth/login"
}

// requestIP returns r's connecting IP with any ephemeral port stripped —
// used only to key the brute-force limiter, matching rateLimitMiddleware's
// own IP-extraction logic.
func requestIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// isLoopbackIP reports whether the request's source IP is the loopback
// interface (127.0.0.0/8 or ::1). Requests from localhost are trusted by
// the same token the backend uses for its local-only bind: loopback traffic
// can only originate from software running on this machine, so remote auth
// gates — which exist purely to protect against *remote* callers — don't
// apply. This keeps the installed desktop app (always talking to
// 127.0.0.1) working without a credential even after remote access has been
// enabled with a strict auth mode, while a request from the LAN IP (the
// "192.168.1.xxx'den şifre istesin" case) still goes through the gate.
func isLoopbackIP(ip string) bool {
	if ip == "" {
		return false
	}
	parsed := net.ParseIP(ip)
	return parsed != nil && parsed.IsLoopback()
}

// forwardedHeaders are the standard markers a reverse proxy or tunnel client
// adds to a request it relays to a local origin. cloudflared in particular
// always injects Cf-Connecting-Ip/X-Forwarded-For on every request it
// proxies through a Cloudflare Tunnel — including one configured with
// `service: http://localhost:<port>`, which is a completely ordinary,
// commonly-suggested way to expose a self-hosted app.
// Memo's own tunnel adds remoteauth.TunnelHeader on top, and Tailscale's
// "serve"/"funnel" commands add the Tailscale-* ones.
var forwardedHeaders = []string{
	"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-Ip",
	"Cf-Connecting-Ip", "Forwarded",
	"Tailscale-User-Login", "Tailscale-Funnel-Request",
	remoteauth.TunnelHeader,
}

// isForwardedRequest reports whether r carries any standard proxy-forwarding
// header. Used only as a "don't extend loopback trust here" signal (see
// isLoopbackIP's comment above) — never to read an actual client identity
// out of these headers. That distinction matters: this codebase already had
// one incident from trusting X-Forwarded-For's *value* for the rate limiter
// (an attacker-controlled header, since a request can reach this server
// directly with no proxy in front at all) — this is the opposite,
// conservative use. A locally-run reverse proxy/tunnel (cloudflared, ngrok,
// nginx, ssh -L) that forwards to 127.0.0.1 makes the resulting connection's
// RemoteAddr *genuinely* loopback at the TCP level, so it cannot be told
// apart from the real local desktop client (also 127.0.0.1) by IP alone —
// but the desktop app is a bare HTTP client that never sets any of these
// headers, while every reverse proxy/tunnel does by convention, so their
// mere presence reliably means "this loopback connection was relayed from
// somewhere else" without the header's contents needing to be trusted for
// anything. A remote attacker cannot forge this signal without first being
// the loopback-sourced relay itself, at which point they'd already have to
// run software on the machine.
func isForwardedRequest(r *http.Request) bool {
	for _, h := range forwardedHeaders {
		// Present is enough: an empty value was still sent by a relay.
		if len(r.Header.Values(h)) > 0 {
			return true
		}
	}
	return false
}

// viaMemoTunnel reports whether r came in through a tunnel that Memo itself
// keeps open (Tailscale or ngrok). Tailscale traffic carries our own label.
// ngrok is a separate program that only adds the usual proxy headers, so for
// it any forwarded request counts while a tunnel is up.
func (s *Server) viaMemoTunnel(r *http.Request) bool {
	if len(r.Header.Values(remoteauth.TunnelHeader)) > 0 {
		return true
	}
	if !isForwardedRequest(r) {
		return false
	}
	b, ok := s.fullBridge.(interface{ TunnelUp() bool })
	return ok && b.TunnelUp()
}

// authModeFor is the auth mode that applies to r. "none" is an informed
// choice for a home network or behind the person's own proxy; it is never
// honoured for a visitor who came through Memo's own tunnel, who must bring a
// device token instead.
func (s *Server) authModeFor(r *http.Request) string {
	mode := s.fullBridge.GetRemoteAuthMode()
	if mode == "none" && s.viaMemoTunnel(r) {
		return "token"
	}
	return mode
}

// handleRemoteLogin implements POST /api/auth/login for "password"/
// "token_password" auth modes — the one endpoint reachable without any
// credential at all (see isRemoteLoginPath). On success it returns a
// session token the client then presents as X-Memo-Token/Bearer on every
// subsequent request, validated by ValidateRemoteSession alongside (or
// instead of, depending on mode) a device token.
func (s *Server) handleRemoteLogin(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		// remember extends the session lifetime (remoteauth.
		// RememberSessionTTL) — the "beni hatırla" checkbox on the login
		// gate. Absent = false keeps old clients on the default short TTL.
		Remember bool `json:"remember"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	token, role, err := s.fullBridge.LoginRemotePassword(requestIP(r), req.Username, req.Password, req.Remember)
	if err != nil {
		if seconds, locked := asLockedError(err); locked {
			w.Header().Set("Retry-After", strconv.Itoa(int(seconds)+1))
			http.Error(w, "too many failed attempts", http.StatusTooManyRequests)
			return
		}
		http.Error(w, "invalid credentials", http.StatusUnauthorized)
		return
	}
	// permissions lets the client gate its own UI (hide tabs/nav entries)
	// immediately, without a second round-trip — resolved fresh right here
	// rather than trusted from anywhere else, same "live account list,
	// not the JWT claim" principle SessionRole already follows. Best-effort:
	// if resolution somehow fails right after a successful login, the
	// client just falls back to showing everything (fail open, matching
	// this whole permission system's philosophy) rather than the login
	// itself failing.
	perms, _ := s.fullBridge.SessionPermissions(token)
	writeJSON(w, map[string]interface{}{"session_token": token, "role": role, "permissions": perms})
}

// asLockedError extracts a lockout duration (in seconds) from err if it
// carries a positive one, without this package needing to import
// internal/app's unexported remoteLoginError type — errors.As matches
// structurally on the exact method signature below, which remoteLoginError
// happens to implement. remoteLoginError.LockedFor() also returns 0 for a
// plain bad-credentials rejection (same concrete type either way), so a
// positive duration — not just a successful type match — is what actually
// distinguishes a lockout from an ordinary failure here.
func asLockedError(err error) (seconds float64, ok bool) {
	var le interface{ LockedFor() time.Duration }
	if errors.As(err, &le) {
		if d := le.LockedFor(); d > 0 {
			return d.Seconds(), true
		}
	}
	return 0, false
}

// handleRemoteDevices implements GET (list) and POST (create) on
// /api/remote-access/devices. Behind remoteAuthMiddleware like everything
// else under /api/ — managing devices requires already being authenticated
// by some means (unlike the login endpoint above).
func (s *Server) handleRemoteDevices(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, s.fullBridge.ListRemoteDevices())
	case http.MethodPost:
		if !s.callerIsAdmin(r) {
			http.Error(w, "forbidden: admin only", http.StatusForbidden)
			return
		}
		var req struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		token, err := s.fullBridge.CreateRemoteDevice(req.Name)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// The plaintext token is returned here and only here — see
		// config.RemoteDevice's doc comment.
		writeJSON(w, map[string]string{"token": token})
	default:
		http.Error(w, "GET or POST", http.StatusMethodNotAllowed)
	}
}

// handleRemoteDeviceByID implements DELETE /api/remote-access/devices/{id}.
func (s *Server) handleRemoteDeviceByID(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodDelete {
		http.Error(w, "DELETE only", http.StatusMethodNotAllowed)
		return
	}
	if !s.callerIsAdmin(r) {
		http.Error(w, "forbidden: admin only", http.StatusForbidden)
		return
	}
	id := r.PathValue("id")
	if id == "" {
		http.Error(w, "missing device id", http.StatusBadRequest)
		return
	}
	if err := s.fullBridge.RevokeRemoteDevice(id); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// callerIsAdmin reports whether r's caller may proceed on an admin-only
// action (auth mode changes, device/account management, server config,
// restart — Faz 5.1, yapacam.md). Deliberately permissive by default: a
// request with no session-role information at all — no credential (local
// mode, or auth mode "none"), or a plain device token, or an unrecognized/
// expired credential — is treated as allowed, not denied. This preserves
// every existing user's pre-Faz-5.1 behavior (full access, no accounts,
// no roles) unchanged; only a *recognized* session token whose account is
// explicitly Role "user" is ever turned away. remoteAuthMiddleware has
// already rejected the request earlier in the chain if the configured
// auth mode required a credential this request didn't have — this check
// only ever runs on requests that already passed that gate.
func (s *Server) callerIsAdmin(r *http.Request) bool {
	if s.strangerHere(r) {
		return false
	}
	if s.fullBridge == nil {
		return true
	}
	cred := remoteCredential(r)
	if cred == "" {
		return true
	}
	role, ok := s.fullBridge.SessionRole(cred)
	if !ok {
		return true
	}
	return role == "admin"
}

// isLocalOwner reports whether r comes from the app or terminal on the
// computer Memo runs on, with nobody signed in to an account. Narrower than
// callerIsAdmin on purpose: a paired phone passes that one too, but a device
// token found on a lost phone must not be enough to take over the accounts.
func (s *Server) isLocalOwner(r *http.Request) bool {
	if !fromThisComputer(r) {
		return false
	}
	cred := remoteCredential(r)
	if cred == "" {
		return true
	}
	_, signedIn := s.fullBridge.SessionRole(cred)
	return !signedIn
}

// callerHasPermission reports whether r's caller may proceed on an action
// gated by one of AccountPermissions' checkboxes (Faz 5.1.1, yapacam.md).
// check picks which field matters for this call site. Same fail-open shape
// as callerIsAdmin, deliberately: no credential, an unrecognized/expired
// session, or a plain device token (SessionPermissions returns ok=false
// for all three) is allowed, not denied — this is what keeps every
// pre-Faz-5.1.1 install (no Accounts at all) and every admin session
// completely unaffected; only a recognized "user"-role session whose
// account has this specific box unchecked is ever turned away.
func (s *Server) callerHasPermission(r *http.Request, check func(config.AccountPermissions) bool) bool {
	if s.strangerHere(r) {
		return false
	}
	if s.fullBridge == nil {
		return true
	}
	cred := remoteCredential(r)
	if cred == "" {
		return true
	}
	perms, ok := s.fullBridge.SessionPermissions(cred)
	if !ok {
		return true
	}
	return check(perms)
}

// requirePermission wraps handler so a caller lacking the checked
// permission gets 403 instead of reaching it — but only for
// state-changing requests (anything but GET/HEAD). Read-only requests
// always pass through ungated: several of these endpoint groups (models/
// providers status, agent-enabled state, whatsapp/telegram status) are
// polled ambiently by screens the restricted account
// can still see even without the matching permission (e.g. the chat
// header's active-model badge) — blocking those reads would break
// ordinary chat for a restricted account, not just the specific
// tab/screen this permission is actually meant to gate. The real UI-level
// restriction (not being able to open that tab/screen at all) lives on
// the client; this is the server-side backstop against a client bypassing
// its own UI. A read that hands out private text needs
// requirePermissionStrict.
func (s *Server) requirePermission(handler http.HandlerFunc, check func(config.AccountPermissions) bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !s.callerHasPermission(r, check) {
			http.Error(w, "forbidden: missing permission", http.StatusForbidden)
			return
		}
		handler(w, r)
	}
}

// requirePermissionStrict is requirePermission without the GET/HEAD
// exemption — for memory, calendar, messages, task lists and routines, where
// the point of denying the permission is that the account can't see them at
// all, not merely that it can't edit them.
func (s *Server) requirePermissionStrict(handler http.HandlerFunc, check func(config.AccountPermissions) bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.callerHasPermission(r, check) {
			http.Error(w, "forbidden: missing permission", http.StatusForbidden)
			return
		}
		handler(w, r)
	}
}

// adminOnly wraps handler so only an admin caller reaches it, for every
// method. Same fail-open notion of "admin" as callerIsAdmin: the desktop
// app, account-less installs and device tokens are unaffected; a recognized
// "user"-role session is refused. For the endpoints that export, overwrite,
// wipe, uninstall or stop the whole backend — found live that any account,
// including one with every permission box unchecked, could call all of them.
func (s *Server) adminOnly(handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.callerIsAdmin(r) {
			http.Error(w, "forbidden: admin only", http.StatusForbidden)
			return
		}
		handler(w, r)
	}
}

// adminWrites is adminOnly for state-changing methods only: GET/HEAD pass
// through (their handlers redact secrets for non-admins where needed), so a
// screen a restricted account can still see keeps loading.
func (s *Server) adminWrites(handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !s.callerIsAdmin(r) {
			http.Error(w, "forbidden: admin only", http.StatusForbidden)
			return
		}
		handler(w, r)
	}
}

// secretJSONKeys are the response fields that carry credentials.
var secretJSONKeys = map[string]bool{
	"api_key":            true,
	"client_secret":      true,
	"passphrase":         true,
	"token":              true,
	"ngrok_token":        true,
	"tailscale_auth_url": true,
	"setup_code":         true,
}

// maskSecret keeps a secret's presence (and last four characters, for
// recognition) without revealing it.
func maskSecret(v string) string {
	if v == "" {
		return ""
	}
	r := []rune(v)
	if len(r) <= 8 {
		return "••••"
	}
	return "••••" + string(r[len(r)-4:])
}

// redactSecrets returns v with every secretJSONKeys field masked, at any
// depth. It works on the JSON form, so one helper covers every response
// type (provider lists, TTS/STT/Live Mode engines, remote-access status,
// sync and dev-gateway settings) without each growing its own copy.
func redactSecrets(v any) any {
	raw, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var generic any
	if err := json.Unmarshal(raw, &generic); err != nil {
		return v
	}
	var walk func(x any)
	walk = func(x any) {
		switch t := x.(type) {
		case map[string]any:
			for k, val := range t {
				if s, ok := val.(string); ok && secretJSONKeys[k] {
					t[k] = maskSecret(s)
					continue
				}
				walk(val)
			}
		case []any:
			for _, e := range t {
				walk(e)
			}
		}
	}
	walk(generic)
	return generic
}

func hasModelsPerm(p config.AccountPermissions) bool   { return p.Models }
func hasMemoryPerm(p config.AccountPermissions) bool   { return p.Memory }
func hasAgentPerm(p config.AccountPermissions) bool    { return p.Agent }
func hasCalendarPerm(p config.AccountPermissions) bool { return p.Calendar }
func hasWhatsAppPerm(p config.AccountPermissions) bool { return p.WhatsApp }
func hasTelegramPerm(p config.AccountPermissions) bool { return p.Telegram }
func hasRoutinesPerm(p config.AccountPermissions) bool { return p.Routines }

// isSetupBootstrapPath reports whether path is one of the unauthenticated
// first-run setup endpoints (Faz 5.1, yapacam.md) — all three must be
// reachable with no credential (there is none yet), including their
// /api/v1/ aliases. GET /api/setup/status only ever reveals a boolean and
// the current auth mode (no secrets); POST /api/setup/create-admin and
// POST /api/setup/create-device each enforce their own one-time-only gate
// internally (App.NeedsSetup) rather than relying on remoteAuthMiddleware,
// since after the first successful call they must keep returning 403
// forever, not start requiring a credential that no client fetching this
// "is setup needed" screen would have.
func isSetupBootstrapPath(path string) bool {
	return path == "/api/setup/status" || path == "/api/v1/setup/status" ||
		path == "/api/setup/create-admin" || path == "/api/v1/setup/create-admin" ||
		path == "/api/setup/create-device" || path == "/api/v1/setup/create-device" ||
		path == "/api/setup/decline" || path == "/api/v1/setup/decline"
}

// handleSetupStatus implements GET /api/setup/status — unauthenticated
// (see isSetupBootstrapPath), polled by the minimal web UI on load to
// decide whether to show the first-run bootstrap screen, the
// username/password login form, or the legacy token-entry screen.
func (s *Server) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, map[string]interface{}{
		// The first account is never created through a tunnel (see
		// refuseSetupViaTunnel), so a visitor there gets the sign-in screen.
		"needs_setup": s.fullBridge.NeedsSetup() && !s.viaMemoTunnel(r),
		"auth_mode":   s.authModeFor(r),
		// loopback mirrors remoteAuthOK's trust model exactly — a client
		// relayed through a local reverse proxy/tunnel to 127.0.0.1 must
		// still see false here and go through the real login gate, not just
		// skip it because the connection happens to be loopback at the TCP
		// level.
		"loopback": fromThisComputer(r),
		// install_id lets a client detect that this backend is not the one
		// it stored its auth state against — a wipe+reinstall, or the same
		// browser pointed at a different Memo. Opaque random value, no
		// secret material (see internal/app/install_id.go). Empty when the
		// backend could not persist one; clients must tolerate that.
		"install_id": s.fullBridge.InstallID(),
		// Only this computer sets Memo up without the code (refuseSetupWithoutCode).
		"setup_code_required": !fromThisComputer(r),
	})
}

// fromThisComputer reports whether r was sent by software on the computer Memo
// runs on. "Loopback" alone does not say that: a tunnel or proxy connects from
// there too, and so does the browser for any page the person has open. On a computer
// that several people use, a program of somebody else counts as another device.
func fromThisComputer(r *http.Request) bool {
	return isLoopbackIP(requestIP(r)) && !isForwardedRequest(r) && namesThisComputer(r.Host) && !fromAnotherPerson(r)
}

// namesThisComputer reports whether a Host header can only mean the computer it
// arrived at: one of its IP addresses, localhost, or its own name. Any other name
// can be pointed at 127.0.0.1 after the person has opened a page there (DNS
// rebinding), a short one such as "login" by whoever runs the network. The browser
// then takes the page for Memo's own and would let it read every answer.
func namesThisComputer(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.Trim(host, "[]"), ".")
	if host == "" || strings.EqualFold(host, "localhost") { // a browser always sends a name
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return isOwnIP(ip)
	}
	own, err := os.Hostname()
	return err == nil && strings.EqualFold(host, own)
}

func isOwnIP(ip net.IP) bool {
	if ip.IsLoopback() {
		return true
	}
	addrs, _ := net.InterfaceAddrs()
	return slices.ContainsFunc(addrs, func(a net.Addr) bool {
		n, ok := a.(*net.IPNet)
		return ok && n.IP.Equal(ip)
	})
}

// fromForeignPage reports whether a web page that is not Memo's own sent r. The
// browser names the page in Origin whenever a request could change something;
// programs send none. Without this check any page could have started the agent or
// deleted chats: a plain form post needs no permission from Memo first. Relayed
// requests are left to the login, because a proxy may have renamed the host. A page
// of this computer counts as Memo's own, except where Memo has a key.
func (s *Server) fromForeignPage(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" || isForwardedRequest(r) || s.localKey == "" && isLoopbackOrigin(origin) {
		return false
	}
	u, err := url.Parse(origin)
	return err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host)
}

// refuseSetupWithoutCode answers a first-run setup request from another device
// that does not bring the setup code, and reports whether it did. Setup needs
// no credential, so without this whoever opened the page first, a guest on the
// Wi-Fi for example, became the owner of the server.
func (s *Server) refuseSetupWithoutCode(w http.ResponseWriter, r *http.Request, code string) bool {
	if fromThisComputer(r) {
		return false
	}
	err := s.fullBridge.CheckSetupCode(requestIP(r), code)
	if err == nil {
		return false
	}
	if seconds, locked := asLockedError(err); locked {
		w.Header().Set("Retry-After", strconv.Itoa(int(seconds)+1))
		http.Error(w, "too many failed attempts", http.StatusTooManyRequests)
		return true
	}
	writeAPIError(w, http.StatusForbidden, err)
	return true
}

// refuseSetupViaTunnel answers a first-run setup request that came through
// Memo's own tunnel and reports whether it did. Setup needs no credential, and
// a public tunnel address is found by scanners within minutes: whoever came
// first would own this Memo. Setup from this computer or the home network
// stays possible.
func (s *Server) refuseSetupViaTunnel(w http.ResponseWriter, r *http.Request) bool {
	if !s.viaMemoTunnel(r) {
		return false
	}
	writeAPIError(w, http.StatusForbidden, errors.New(s.t(
		"İlk hesabı Memo'nun çalıştığı bilgisayarda oluştur: Ayarlar > Hesaplar.",
		"Create the first account on the computer that runs Memo: Settings > Accounts.",
	)))
	return true
}

// handleSetupCreateAdmin implements POST /api/setup/create-admin —
// unauthenticated (see isSetupBootstrapPath), only actually succeeds while
// App.NeedsSetup() is true. Returns a session token so the web UI can log
// straight in without a second round-trip to /api/auth/login.
func (s *Server) handleSetupCreateAdmin(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if s.refuseSetupViaTunnel(w, r) {
		return
	}
	var req struct {
		Username  string `json:"username"`
		Password  string `json:"password"`
		SetupCode string `json:"setup_code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if s.refuseSetupWithoutCode(w, r, req.SetupCode) {
		return
	}
	token, err := s.fullBridge.CreateAdminAccount(req.Username, req.Password)
	if err != nil {
		status := http.StatusBadRequest
		if !s.fullBridge.NeedsSetup() {
			status = http.StatusForbidden
		}
		writeAPIError(w, status, err)
		return
	}
	writeJSON(w, map[string]string{"session_token": token, "role": "admin"})
}

// handleSetupCreateDevice implements POST /api/setup/create-device — the
// token-only counterpart to handleSetupCreateAdmin above, same reasoning:
// unauthenticated (see isSetupBootstrapPath), only actually succeeds while
// App.NeedsSetup() is true (App.BootstrapTokenAuth's own self-gating).
// Returns the plaintext device token exactly once, the same as the
// authenticated POST /api/remote-access/devices normally would.
func (s *Server) handleSetupCreateDevice(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if s.refuseSetupViaTunnel(w, r) {
		return
	}
	var req struct {
		Name      string `json:"name"`
		SetupCode string `json:"setup_code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if s.refuseSetupWithoutCode(w, r, req.SetupCode) {
		return
	}
	token, err := s.fullBridge.BootstrapTokenAuth(req.Name)
	if err != nil {
		status := http.StatusBadRequest
		if !s.fullBridge.NeedsSetup() {
			status = http.StatusForbidden
		}
		writeAPIError(w, status, err)
		return
	}
	writeJSON(w, map[string]string{"token": token})
}

// handleSetupDecline implements POST /api/setup/decline — loopback-only so a
// local user choosing "this device only" persists SetupBootstrapped=true on
// the backend without allowing remote unauthenticated callers to dismiss setup.
func (s *Server) handleSetupDecline(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if !fromThisComputer(r) {
		http.Error(w, "loopback only", http.StatusForbidden)
		return
	}
	if err := s.fullBridge.DeclineSetup(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// handleAccounts implements GET (list) and POST (create) on /api/accounts.
// Behind remoteAuthMiddleware like everything else under /api/ — managing
// accounts requires already being authenticated by some means. POST is
// additionally admin-only (see callerIsAdmin); GET is left open to any
// authenticated caller, matching handleRemoteDevices' listing behavior.
func (s *Server) handleAccounts(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, s.fullBridge.ListAccounts())
	case http.MethodPost:
		if !s.callerIsAdmin(r) {
			http.Error(w, "forbidden: admin only", http.StatusForbidden)
			return
		}
		var req struct {
			Username    string                    `json:"username"`
			Password    string                    `json:"password"`
			Role        string                    `json:"role"`
			Permissions config.AccountPermissions `json:"permissions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := s.fullBridge.CreateAccount(req.Username, req.Password, req.Role, req.Permissions); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	default:
		http.Error(w, "GET or POST", http.StatusMethodNotAllowed)
	}
}

// handleAccountByID implements DELETE /api/accounts/{id} (admin-only) and
// POST /api/accounts/{id}/password (password change — role logic lives in
// ChangeAccountPassword, see its doc comment; the owner at the computer itself
// has no session and sets it directly, see isLocalOwner).
func (s *Server) handleAccountByID(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	id := r.PathValue("id")
	if id == "" {
		http.Error(w, "missing account id", http.StatusBadRequest)
		return
	}
	switch r.Method {
	case http.MethodDelete:
		if !s.callerIsAdmin(r) {
			http.Error(w, "forbidden: admin only", http.StatusForbidden)
			return
		}
		if err := s.fullBridge.DeleteAccount(id); err != nil {
			writeAPIError(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	case http.MethodPost:
		var req struct {
			CurrentPassword string `json:"current_password"`
			NewPassword     string `json:"new_password"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if s.isLocalOwner(r) {
			if err := s.fullBridge.SetAccountPassword(id, req.NewPassword); err != nil {
				writeAPIError(w, changePasswordStatus(err), err)
				return
			}
			writeJSON(w, map[string]bool{"ok": true})
			return
		}
		if err := s.fullBridge.ChangeAccountPassword(remoteCredential(r), id, req.CurrentPassword, req.NewPassword); err != nil {
			writeAPIError(w, changePasswordStatus(err), err)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	default:
		http.Error(w, "DELETE or POST", http.StatusMethodNotAllowed)
	}
}

// handleAccountPermissions implements PUT /api/accounts/{id}/permissions
// (admin-only) — editing an existing account's checkbox state (Faz 5.1.1)
// after creation, e.g. turning Memory access on for an account that didn't
// have it checked initially.
func (s *Server) handleAccountPermissions(w http.ResponseWriter, r *http.Request) {
	if s.fullBridge == nil {
		http.Error(w, "not available", http.StatusNotImplemented)
		return
	}
	if r.Method != http.MethodPut {
		http.Error(w, "PUT only", http.StatusMethodNotAllowed)
		return
	}
	if !s.callerIsAdmin(r) {
		http.Error(w, "forbidden: admin only", http.StatusForbidden)
		return
	}
	id := r.PathValue("id")
	if id == "" {
		http.Error(w, "missing account id", http.StatusBadRequest)
		return
	}
	var perms config.AccountPermissions
	if err := json.NewDecoder(r.Body).Decode(&perms); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if err := s.fullBridge.UpdateAccountPermissions(id, perms); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// changePasswordStatus maps ChangeAccountPassword's error strings to HTTP
// status codes — the errors already carry the distinction in their message,
// matching the codebase's string-based status mapping convention (see
// handleRemoteDeviceByID).
func changePasswordStatus(err error) int {
	msg := err.Error()
	switch {
	case msg == "valid session token is required":
		return http.StatusUnauthorized
	case strings.HasPrefix(msg, "account not found"):
		return http.StatusNotFound
	case msg == "only admins can change another account's password":
		return http.StatusForbidden
	default:
		return http.StatusBadRequest
	}
}
