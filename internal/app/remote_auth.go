package app

import (
	"errors"
	"fmt"
	"memo/internal/apierr"
	"memo/internal/config"
	"memo/internal/logx"
	"memo/internal/remoteauth"
	"time"
	"unicode/utf8"
)

// minPasswordLength is what a new password needs. Passwords from before this
// rule keep working: signing in does not look at the length.
const minPasswordLength = 10

// checkNewPassword is the one rule for every place a password is set.
func (a *App) checkNewPassword(password string) error {
	if password == "" {
		return apierr.Newf(apierr.PasswordRequired, "password is required")
	}
	if utf8.RuneCountInString(password) < minPasswordLength {
		return apierr.New(apierr.PasswordTooShort, errors.New(a.t(
			fmt.Sprintf("Şifre en az %d karakter olmalı.", minPasswordLength),
			fmt.Sprintf("The password needs at least %d characters.", minPasswordLength),
		)))
	}
	return nil
}

// RemoteDeviceInfo is the device list DTO exposed to clients — deliberately
// excludes TokenHash (the whole point of hashing at rest is that the secret
// never leaves the moment it was generated).
type RemoteDeviceInfo struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	// LastSeenAt is a pointer, not a plain time.Time — encoding/json's
	// omitempty has no effect on struct-typed fields (a well-known Go
	// gotcha: the "empty" check only applies to bools/numbers/strings/nil
	// pointers-slices-maps-interfaces, never to a zero-value struct), so a
	// never-verified device would otherwise always serialize
	// "0001-01-01T00:00:00Z" instead of being omitted.
	LastSeenAt *time.Time `json:"last_seen_at,omitempty"`
}

// AccountInfo is the account list DTO exposed to clients (Faz 5.1,
// yapacam.md) — deliberately excludes PasswordHash, same reasoning as
// RemoteDeviceInfo excluding TokenHash. Permissions is the account's raw
// stored checkbox state (Faz 5.1.1) — for an "admin" account this is
// whatever happens to be on disk (usually all-false, never consulted) and
// callers must not read it as "what an admin can do"; use
// EffectivePermissions for that.
type AccountInfo struct {
	ID          string                    `json:"id"`
	Username    string                    `json:"username"`
	Role        string                    `json:"role"`
	CreatedAt   time.Time                 `json:"created_at"`
	Permissions config.AccountPermissions `json:"permissions"`
}

// allPermissions is every AccountPermissions field set to true — what an
// "admin" account effectively has regardless of its own stored (and
// unused) Permissions value.
var allPermissions = config.AccountPermissions{
	Models: true, Memory: true, Agent: true, Calendar: true,
	WhatsApp: true, Telegram: true, Routines: true,
}

// EffectivePermissions resolves what role/perms actually grants: an
// "admin" role always gets everything (AccountPermissions is only ever a
// "user" concept — see the type's own doc comment), a "user" role gets
// exactly its stored checkboxes, and any other/unknown role (a
// credential-less caller, a plain device token, a legacy pre-Faz-5.1
// single-credential login — none of which carry a role at all) also gets
// everything, matching callerIsAdmin's existing fail-open philosophy: this
// permission system only ever restricts a *recognized* "user"-role
// session, never anything else.
func EffectivePermissions(role string, perms config.AccountPermissions) config.AccountPermissions {
	if role == "user" {
		return perms
	}
	return allPermissions
}

// validAccountRoles lists every value Account.Role may hold.
var validAccountRoles = map[string]bool{
	"admin": true,
	"user":  true,
}

// validAuthModes lists every value RemoteAccess.AuthMode may hold — kept in
// one place so SetRemoteAuthConfig's validation and any future switch over
// modes (see remoteAuthOK in internal/webserver) can't silently drift apart.
var validAuthModes = map[string]bool{
	"none":           true,
	"token":          true,
	"password":       true,
	"token_password": true,
}

// sessionSigningKey lazily loads (or, on first use, generates) the HMAC key
// that signs password-login session tokens. Lazy rather than eager at
// Startup because most installs never touch password auth at all (default
// AuthMode is "token") — no reason to read/create a key file on every boot
// for a feature that may never be used.
func (a *App) sessionSigningKey() ([]byte, error) {
	a.remoteAuthMu.Lock()
	defer a.remoteAuthMu.Unlock()
	if a.sessionKey != nil {
		return a.sessionKey, nil
	}
	key, err := remoteauth.LoadOrCreateSigningKey(config.DataPath("session.key"))
	if err != nil {
		return nil, err
	}
	a.sessionKey = key
	return key, nil
}

// authLimiter lazily creates the brute-force limiter backing password
// login. A process-lifetime singleton — its whole purpose is to remember
// failures across requests, so it must outlive any single call.
func (a *App) authLimiter() *remoteauth.Limiter {
	a.remoteAuthMu.Lock()
	defer a.remoteAuthMu.Unlock()
	if a.remoteAuthLimiter == nil {
		a.remoteAuthLimiter = remoteauth.NewLimiter()
	}
	return a.remoteAuthLimiter
}

// GetRemoteAuthMode returns the configured remote-access auth mode
// ("none"/"token"/"password"/"token_password" — validate() guarantees this
// is never empty).
func (a *App) GetRemoteAuthMode() string {
	return a.cfg.RemoteAccess.AuthMode
}

// SetRemoteAuthConfig updates the auth mode and, for password-backed modes,
// the username/password. An empty password leaves any existing
// PasswordHash untouched (so re-saving the mode/username from Settings
// without retyping the password doesn't wipe it) — but a password/token
// mode with no password ever set at all (no prior hash, empty input) is
// rejected outright, since that would silently produce a mode no one could
// ever log into.
func (a *App) SetRemoteAuthConfig(mode, username, password string) error {
	if !validAuthModes[mode] {
		return fmt.Errorf("invalid auth mode: %q", mode)
	}
	needsPassword := mode == "password" || mode == "token_password"
	if needsPassword {
		if username == "" {
			return apierr.Newf(apierr.UsernameRequired, "username is required for %q mode", mode)
		}
		a.cfgMu.RLock()
		havePassword := a.cfg.RemoteAccess.PasswordHash != ""
		a.cfgMu.RUnlock()
		if password == "" && !havePassword {
			return apierr.Newf(apierr.PasswordRequired, "password is required to enable %q mode", mode)
		}
	}
	var hash string
	if password != "" {
		if err := a.checkNewPassword(password); err != nil {
			return err
		}
		var err error
		hash, err = remoteauth.HashPassword(password)
		if err != nil {
			return fmt.Errorf("hash password: %w", err)
		}
	}
	if err := a.updateConfig(func(cfg *config.AppConfig) {
		if hash != "" {
			cfg.RemoteAccess.PasswordHash = hash
		}
		cfg.RemoteAccess.AuthMode = mode
		if username != "" {
			cfg.RemoteAccess.Username = username
		}
	}); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	return nil
}

// ListRemoteDevices returns every paired device's metadata (never the
// token itself — see RemoteDeviceInfo). Returns interface{}, not
// []RemoteDeviceInfo, so this satisfies webserver.FullBridge without that
// package needing to import internal/app (see GetRemoteAccessStatus's
// identical reasoning) — an interface method's return type has to match
// exactly, so the concrete slice type can't stand in for interface{}
// implicitly at the interface-satisfaction level even though it does at
// any individual call site.
func (a *App) ListRemoteDevices() interface{} {
	a.remoteDevicesMu.Lock()
	defer a.remoteDevicesMu.Unlock()
	devices := a.cfg.RemoteAccess.Devices
	out := make([]RemoteDeviceInfo, 0, len(devices))
	for _, d := range devices {
		info := RemoteDeviceInfo{ID: d.ID, Name: d.Name, CreatedAt: d.CreatedAt}
		if !d.LastSeenAt.IsZero() {
			lastSeen := d.LastSeenAt
			info.LastSeenAt = &lastSeen
		}
		out = append(out, info)
	}
	return out
}

// CreateRemoteDevice generates a new device token, persists only its hash,
// and returns the plaintext exactly once — this is the caller's one and
// only chance to see/copy it, matching how the original single shared
// token was handed to the client (see GetRemoteAccessStatus's doc comment
// in the pre-Faz-2 code).
func (a *App) CreateRemoteDevice(name string) (string, error) {
	if name == "" {
		name = "Device"
	}
	plain := remoteauth.GenerateDeviceToken()
	a.remoteDevicesMu.Lock()
	err := a.updateConfig(func(cfg *config.AppConfig) {
		cfg.RemoteAccess.Devices = append(cfg.RemoteAccess.Devices, config.RemoteDevice{
			ID:        remoteauth.GenerateDeviceID(),
			Name:      name,
			TokenHash: remoteauth.HashToken(plain),
			CreatedAt: time.Now(),
		})
	})
	a.remoteDevicesMu.Unlock()
	if err != nil {
		return "", fmt.Errorf("save config: %w", err)
	}
	a.emitEvent("remote_auth:device_created", name)
	return plain, nil
}

// RevokeRemoteDevice removes a paired device's access permanently.
func (a *App) RevokeRemoteDevice(id string) error {
	a.remoteDevicesMu.Lock()
	devices := a.cfg.RemoteAccess.Devices
	idx := -1
	for i, d := range devices {
		if d.ID == id {
			idx = i
			break
		}
	}
	if idx == -1 {
		a.remoteDevicesMu.Unlock()
		return fmt.Errorf("device not found: %s", id)
	}
	name := devices[idx].Name
	err := a.updateConfig(func(cfg *config.AppConfig) {
		cfg.RemoteAccess.Devices = append(devices[:idx], devices[idx+1:]...)
	})
	a.remoteDevicesMu.Unlock()

	if err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	a.emitEvent("remote_auth:device_revoked", name)
	return nil
}

// deviceLastSeenSaveThreshold throttles how often a VerifyRemoteDeviceToken
// hit persists its LastSeenAt update — this runs on every authenticated
// remote request, and a config.Save() (full YAML re-marshal + atomic file
// write) on every single one of those would be needless disk wear for a
// display-only "last seen" timestamp. The in-memory value is still updated
// on every call; only the persisted copy is throttled.
const deviceLastSeenSaveThreshold = time.Minute

// VerifyRemoteDeviceToken reports whether token matches any paired
// device's hash, and if so records that device as just-seen.
func (a *App) VerifyRemoteDeviceToken(token string) bool {
	a.remoteDevicesMu.Lock()
	devices := a.cfg.RemoteAccess.Devices
	matched := -1
	for i := range devices {
		if remoteauth.VerifyTokenHash(devices[i].TokenHash, token) {
			matched = i
			break
		}
	}
	if matched == -1 {
		a.remoteDevicesMu.Unlock()
		return false
	}
	now := time.Now()
	stale := now.Sub(devices[matched].LastSeenAt) > deviceLastSeenSaveThreshold
	// cfgMu as well: a save running right now marshals this same entry.
	a.cfgMu.Lock()
	devices[matched].LastSeenAt = now
	a.cfgMu.Unlock()
	a.remoteDevicesMu.Unlock()

	if stale {
		// Best-effort, off the request path: a lost "last seen" update is
		// not worth failing (or even delaying) the request over. Re-taking
		// remoteDevicesMu here (rather than holding it across the save)
		// keeps this serialized against other device-list mutators
		// (Create/Revoke/another VerifyRemoteDeviceToken call) without
		// blocking the request that triggered it on disk I/O.
		go func() {
			a.remoteDevicesMu.Lock()
			err := a.saveConfig()
			a.remoteDevicesMu.Unlock()
			if err != nil {
				logx.Printf("remote_auth: failed to persist device last-seen: %v", err)
			}
		}()
	}
	return true
}

// remoteLoginError distinguishes a brute-force lockout (callers should
// surface Retry-After) from a plain bad-credentials rejection, without
// exposing which specific check failed.
type remoteLoginError struct {
	lockedFor time.Duration
}

func (e *remoteLoginError) Error() string {
	if e.lockedFor > 0 {
		return "too many failed attempts"
	}
	return "invalid credentials"
}

// LockedFor returns how long the caller must wait before retrying, or 0 if
// this failure was a plain bad-credentials rejection rather than a
// lockout.
func (e *remoteLoginError) LockedFor() time.Duration { return e.lockedFor }

// findAccount returns a pointer into a.cfg.RemoteAccess.Accounts matching
// username, or nil. Callers must hold remoteAccountsMu.
func (a *App) findAccount(username string) *config.Account {
	for i := range a.cfg.RemoteAccess.Accounts {
		if a.cfg.RemoteAccess.Accounts[i].Username == username {
			return &a.cfg.RemoteAccess.Accounts[i]
		}
	}
	return nil
}

// LoginRemotePassword validates username/password and, on success, issues
// a signed session token carrying the matched account's role. remoteAddr
// should be the raw connecting IP (used only to key the brute-force
// limiter — never persisted). remember requests the longer "remember me"
// lifetime (RememberSessionTTL) instead of the default short one — the
// login screen's checkbox maps straight onto this parameter.
//
// Once Accounts (Faz 5.1, yapacam.md) has at least one entry, it is the
// sole source of truth: the legacy single Username/PasswordHash pair is
// ignored for login purposes even if still set (see config.
// migrateLegacyRemoteAccount's doc comment — an existing single-credential
// install is migrated into Accounts' first, "admin" entry, so this switch
// is invisible to a user who never touches the new multi-account
// features). Only when Accounts is still empty does this fall back to the
// legacy pair, with an implicit "admin" role.
func (a *App) LoginRemotePassword(remoteAddr, username, password string, remember bool) (token, role string, err error) {
	mode := a.cfg.RemoteAccess.AuthMode
	if mode != "password" && mode != "token_password" {
		return "", "", fmt.Errorf("password login is not enabled (auth mode is %q)", mode)
	}

	limiter := a.authLimiter()
	key := remoteAddr + "|" + username

	a.remoteAccountsMu.Lock()
	if allowed, retryAfter := limiter.Allowed(key); !allowed {
		a.remoteAccountsMu.Unlock()
		return "", "", &remoteLoginError{lockedFor: retryAfter}
	}

	valid := false
	if len(a.cfg.RemoteAccess.Accounts) > 0 {
		if acc := a.findAccount(username); acc != nil {
			ok, verr := remoteauth.VerifyPassword(acc.PasswordHash, password)
			valid = ok && verr == nil
			role = acc.Role
		}
	} else {
		valid = username != "" && username == a.cfg.RemoteAccess.Username
		if valid {
			ok, verr := remoteauth.VerifyPassword(a.cfg.RemoteAccess.PasswordHash, password)
			valid = ok && verr == nil
		}
		role = "admin"
	}
	a.remoteAccountsMu.Unlock()

	if !valid {
		lockout := limiter.RecordFailure(key)
		a.emitEvent("remote_auth:login_failed", username)
		return "", "", &remoteLoginError{lockedFor: lockout}
	}
	limiter.RecordSuccess(key)

	signingKey, err := a.sessionSigningKey()
	if err != nil {
		return "", "", fmt.Errorf("session signing key: %w", err)
	}
	ttl := remoteauth.SessionTTL
	if remember {
		ttl = remoteauth.RememberSessionTTL
	}
	token, err = remoteauth.IssueSessionTokenWithTTL(signingKey, username, role, ttl)
	if err != nil {
		return "", "", fmt.Errorf("issue session token: %w", err)
	}
	a.emitEvent("remote_auth:login_success", username)
	return token, role, nil
}

// ValidateRemoteSession reports whether token is a currently-valid session
// token issued for a still-existing identity — either an Accounts entry
// (Faz 5.1) or, when Accounts is empty, the legacy single username (see
// LoginRemotePassword's doc comment for which one is authoritative).
// Checking against the *current* list (not just signature+expiry) means
// renaming/deleting an account, or renaming the legacy username,
// immediately invalidates every session issued under the old name. A
// *password* change alone does not rotate the signing key or otherwise
// invalidate outstanding sessions — known limitation, not a design goal:
// a compromised session token still self-expires within SessionTTL (12h)
// regardless, same as noted on remoteauth.SessionTTL.
func (a *App) ValidateRemoteSession(token string) bool {
	_, _, ok := a.sessionSubjectRole(token)
	return ok
}

// SessionRole returns the role a currently-valid session token's subject
// currently holds (re-checked against the live account list, not just
// trusted from the JWT claim — see ValidateRemoteSession), and whether the
// token validated at all. Used by admin-only endpoints (internal/webserver)
// to distinguish a "user"-role session from an "admin" one; a device token
// or an unrecognized/expired credential returns ok=false, which callers
// treat as "no role information available" rather than "forbidden" — see
// the gating logic's own doc comment for why.
func (a *App) SessionRole(token string) (string, bool) {
	_, role, ok := a.sessionSubjectRole(token)
	return role, ok
}

// SessionPermissions returns the effective AccountPermissions (Faz 5.1.1)
// for token's currently-valid session, re-checked against the live
// account list exactly like SessionRole, and whether the token validated
// at all. Used by internal/webserver's requirePermission/
// requirePermissionStrict; ok=false (no session/unrecognized credential)
// is treated by callers as "no permission information available" — same
// fail-open shape as SessionRole/callerIsAdmin, not "forbidden".
func (a *App) SessionPermissions(token string) (config.AccountPermissions, bool) {
	subject, role, ok := a.sessionSubjectRole(token)
	if !ok {
		return config.AccountPermissions{}, false
	}
	if role != "user" {
		return allPermissions, true
	}
	a.remoteAccountsMu.Lock()
	defer a.remoteAccountsMu.Unlock()
	if acc := a.findAccount(subject); acc != nil {
		return acc.Permissions, true
	}
	// Account was deleted between sessionSubjectRole's own lookup above and
	// this one (a real, if narrow, race) — treat exactly like an
	// unrecognized credential rather than panicking on a nil deref.
	return config.AccountPermissions{}, false
}

// sessionSubjectRole is the shared implementation behind
// ValidateRemoteSession/SessionRole/SessionSubject.
func (a *App) sessionSubjectRole(token string) (subject, role string, ok bool) {
	signingKey, err := a.sessionSigningKey()
	if err != nil {
		return "", "", false
	}
	subject, _, err = remoteauth.ValidateSessionToken(signingKey, token)
	if err != nil || subject == "" {
		return "", "", false
	}

	a.remoteAccountsMu.Lock()
	defer a.remoteAccountsMu.Unlock()
	if len(a.cfg.RemoteAccess.Accounts) > 0 {
		if acc := a.findAccount(subject); acc != nil {
			return subject, acc.Role, true
		}
		return "", "", false
	}
	if subject == a.cfg.RemoteAccess.Username {
		return subject, "admin", true
	}
	return "", "", false
}

// NeedsSetup reports whether the server has never had a password-based
// identity configured at all — no Accounts entries and no legacy
// Username/PasswordHash pair. While true, POST /api/setup/create-admin is
// reachable without any credential (see internal/webserver's
// isSetupBootstrapPath) and the minimal web UI shows a first-run "create
// your account" screen instead of a token/login prompt (Faz 5.1,
// yapacam.md). An install that already had password auth configured
// before Faz 5.1 shipped is treated as already set up — see config.
// migrateLegacyRemoteAccount — so upgrading never re-surfaces this screen
// for an existing user.
func (a *App) NeedsSetup() bool {
	a.remoteAccountsMu.Lock()
	defer a.remoteAccountsMu.Unlock()
	return len(a.cfg.RemoteAccess.Accounts) == 0 &&
		a.cfg.RemoteAccess.Username == "" &&
		!a.cfg.RemoteAccess.SetupBootstrapped
}

// SetupCode returns the code that whoever sets Memo up from another device has
// to type, or "" once there is an account. Without it the first visitor of the
// page owned the server. It is only kept in memory (a restart makes a new one)
// and shown where only the owner of the computer looks: the log or terminal of
// the backend and Settings > Remote Access.
func (a *App) SetupCode() string {
	if !a.NeedsSetup() {
		return ""
	}
	a.remoteAuthMu.Lock()
	defer a.remoteAuthMu.Unlock()
	if a.setupCode == "" {
		code, err := remoteauth.GenerateSetupCode()
		if err != nil {
			logx.Printf("remote_auth: no setup code: %v", err)
			return ""
		}
		a.setupCode = code
	}
	return a.setupCode
}

// CheckSetupCode checks the code a device sends along with a first-run setup
// request. Wrong tries are slowed down like wrong passwords.
func (a *App) CheckSetupCode(remoteAddr, code string) error {
	want := a.SetupCode()
	if want == "" && !a.NeedsSetup() {
		return apierr.Newf(apierr.SetupDone, "setup already completed")
	}
	if code == "" {
		return apierr.New(apierr.SetupCodeRequired, errors.New(a.t(
			"Kurulum kodu gerekli. Kod, Memo'nun çalıştığı bilgisayarda yazar: Ayarlar > Uzaktan Erişim, ya da sunucuda `memo remote status`.",
			"A setup code is needed. The computer that runs Memo shows it: Settings > Remote Access, or `memo remote status` on the server.",
		)))
	}
	limiter := a.authLimiter()
	key := "setup|" + remoteAddr
	if allowed, retryAfter := limiter.Allowed(key); !allowed {
		return &remoteLoginError{lockedFor: retryAfter}
	}
	if !remoteauth.VerifySetupCode(want, code) {
		if lockout := limiter.RecordFailure(key); lockout > 0 {
			return &remoteLoginError{lockedFor: lockout}
		}
		return apierr.New(apierr.SetupCodeWrong, errors.New(a.t(
			"Kurulum kodu yanlış.", "The setup code is wrong.",
		)))
	}
	limiter.RecordSuccess(key)
	return nil
}

// CreateAdminAccount creates the very first Accounts entry (always Role
// "admin") and immediately logs it in, returning a session token — the
// bootstrap flow the minimal web UI's first-run screen drives. Only
// reachable while NeedsSetup() is true; the second call (and every call
// after) fails, permanently, regardless of server restarts, matching
// yapacam.md's "ilk başarılı çağrıdan sonra kalıcı olarak kapanır"
// requirement — there is no code path that ever clears Accounts back to
// empty other than DeleteAccount, which itself refuses to remove the last
// admin (see its doc comment).
//
// Also upgrades AuthMode when needed: a fresh install defaults to "token"
// (no password login checked at all — see remoteAuthOK), which would make
// the freshly created account's password silently unusable. "none" and
// "token" both become "password"; "token_password" is left alone (already
// password-capable, and downgrading would break any already-paired device
// token).
func (a *App) CreateAdminAccount(username, password string) (string, error) {
	if !a.NeedsSetup() {
		return "", apierr.Newf(apierr.SetupDone, "setup already completed")
	}
	if username == "" {
		return "", apierr.Newf(apierr.UsernameRequired, "username is required")
	}
	if err := a.checkNewPassword(password); err != nil {
		return "", err
	}
	hash, err := remoteauth.HashPassword(password)
	if err != nil {
		return "", fmt.Errorf("hash password: %w", err)
	}

	a.remoteAccountsMu.Lock()
	// Re-check under lock: NeedsSetup() above raced no lock at all, so two
	// concurrent bootstrap requests could otherwise both pass it and both
	// append an account. SetupBootstrapped is included too, guarding against
	// a race with the token-only bootstrap path (BootstrapTokenAuth) below.
	if len(a.cfg.RemoteAccess.Accounts) > 0 || a.cfg.RemoteAccess.Username != "" ||
		a.cfg.RemoteAccess.SetupBootstrapped {
		a.remoteAccountsMu.Unlock()
		return "", apierr.Newf(apierr.SetupDone, "setup already completed")
	}
	err = a.updateConfig(func(cfg *config.AppConfig) {
		cfg.RemoteAccess.Accounts = append(cfg.RemoteAccess.Accounts, config.Account{
			ID:           remoteauth.GenerateDeviceID(),
			Username:     username,
			PasswordHash: hash,
			Role:         "admin",
			CreatedAt:    time.Now(),
		})
		if cfg.RemoteAccess.AuthMode == "none" || cfg.RemoteAccess.AuthMode == "token" || cfg.RemoteAccess.AuthMode == "" {
			cfg.RemoteAccess.AuthMode = "password"
		}
	})
	a.remoteAccountsMu.Unlock()
	if err != nil {
		return "", fmt.Errorf("save config: %w", err)
	}
	a.emitEvent("remote_auth:admin_bootstrapped", username)

	signingKey, err := a.sessionSigningKey()
	if err != nil {
		return "", fmt.Errorf("session signing key: %w", err)
	}
	token, err := remoteauth.IssueSessionToken(signingKey, username, "admin")
	if err != nil {
		return "", fmt.Errorf("issue session token: %w", err)
	}
	return token, nil
}

// BootstrapTokenAuth is the token-only counterpart to CreateAdminAccount:
// the first-run "just give me a device token, no account" setup choice has
// no account/username of its own to flip NeedsSetup() false, so without
// this it would depend on NeedsSetup() staying true forever (see
// SetupBootstrapped's doc comment on RemoteAccessConfig). Sets AuthMode to
// "token" and creates the very first device token as one atomic operation,
// self-gated on NeedsSetup() the same way CreateAdminAccount is — reachable
// with no credential (POST /api/setup/create-device, see
// isSetupBootstrapPath) only because it can never succeed a second time.
//
// Before this existed, the token-only setup screen's two calls
// (PUT /api/remote-access then POST /api/remote-access/devices) went
// through the normal, authenticated remoteAuthMiddleware — which a
// first-run client with no credential at all can only pass from a loopback
// source. Every non-loopback attempt (a phone/desktop client setting up a
// remote server over LAN, the exact case the other two setup methods are
// for) 401'd on the very first call, deterministically.
func (a *App) BootstrapTokenAuth(deviceName string) (string, error) {
	a.remoteAccountsMu.Lock()
	// Same re-check-under-lock reasoning as CreateAdminAccount: NeedsSetup()
	// above (if a caller checked it) races no lock, so two concurrent
	// bootstrap requests — of either kind — could otherwise both pass.
	if len(a.cfg.RemoteAccess.Accounts) > 0 || a.cfg.RemoteAccess.Username != "" ||
		a.cfg.RemoteAccess.SetupBootstrapped {
		a.remoteAccountsMu.Unlock()
		return "", apierr.Newf(apierr.SetupDone, "setup already completed")
	}
	err := a.updateConfig(func(cfg *config.AppConfig) {
		cfg.RemoteAccess.AuthMode = "token"
		cfg.RemoteAccess.SetupBootstrapped = true
	})
	a.remoteAccountsMu.Unlock()
	if err != nil {
		return "", fmt.Errorf("save config: %w", err)
	}
	a.emitEvent("remote_auth:token_bootstrapped", deviceName)
	// CreateRemoteDevice takes its own, separate lock (remoteDevicesMu) — no
	// deadlock risk, and this call happens after remoteAccountsMu is already
	// released above.
	return a.CreateRemoteDevice(deviceName)
}

// DeclineSetup marks the first-run remote-access setup prompt as dismissed
// ("local device only") so NeedsSetup() stays false across restarts and
// client state resets. Safe to call repeatedly.
func (a *App) DeclineSetup() error {
	a.remoteAccountsMu.Lock()
	defer a.remoteAccountsMu.Unlock()
	if a.cfg.RemoteAccess.SetupBootstrapped {
		return nil
	}
	return a.updateConfig(func(cfg *config.AppConfig) { cfg.RemoteAccess.SetupBootstrapped = true })
}

// ListAccounts returns every account's metadata (never the password hash
// — see AccountInfo). Returns interface{} for the same FullBridge
// decoupling reason as ListRemoteDevices.
func (a *App) ListAccounts() interface{} {
	a.remoteAccountsMu.Lock()
	defer a.remoteAccountsMu.Unlock()
	accounts := a.cfg.RemoteAccess.Accounts
	out := make([]AccountInfo, 0, len(accounts))
	for _, acc := range accounts {
		out = append(out, AccountInfo{ID: acc.ID, Username: acc.Username, Role: acc.Role, CreatedAt: acc.CreatedAt, Permissions: acc.Permissions})
	}
	return out
}

// CreateAccount adds a new account. Callers (internal/webserver's
// admin-only handlers) are responsible for verifying the caller is
// actually an admin — this method itself performs no authorization check,
// matching CreateRemoteDevice's existing convention in this file. perms is
// ignored (stored as the zero value) for Role "admin" — see
// AccountPermissions' own doc comment for why it's a "user"-only concept.
func (a *App) CreateAccount(username, password, role string, perms config.AccountPermissions) error {
	if username == "" {
		return apierr.Newf(apierr.UsernameRequired, "username is required")
	}
	if err := a.checkNewPassword(password); err != nil {
		return err
	}
	if !validAccountRoles[role] {
		return fmt.Errorf("invalid role: %q", role)
	}
	hash, err := remoteauth.HashPassword(password)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	if role != "user" {
		perms = config.AccountPermissions{}
	}

	a.remoteAccountsMu.Lock()
	if a.findAccount(username) != nil {
		a.remoteAccountsMu.Unlock()
		return apierr.Newf(apierr.AccountExists, "an account named %q already exists", username)
	}
	err = a.updateConfig(func(cfg *config.AppConfig) {
		cfg.RemoteAccess.Accounts = append(cfg.RemoteAccess.Accounts, config.Account{
			ID:           remoteauth.GenerateDeviceID(),
			Username:     username,
			PasswordHash: hash,
			Role:         role,
			CreatedAt:    time.Now(),
			Permissions:  perms,
		})
		// Settings can create the very first account, when the setup on the
		// computer itself asked for none. Under "token" its password would never
		// be checked: let both sign in. "none" is a deliberate choice and stays.
		if len(cfg.RemoteAccess.Accounts) == 1 && (cfg.RemoteAccess.AuthMode == "token" || cfg.RemoteAccess.AuthMode == "") {
			cfg.RemoteAccess.AuthMode = "token_password"
		}
	})
	a.remoteAccountsMu.Unlock()
	if err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	a.emitEvent("remote_auth:account_created", username)
	return nil
}

// UpdateAccountPermissions replaces an existing "user"-role account's
// Permissions checkbox state (Faz 5.1.1) — e.g. an admin turning Memory
// access on for an account created before that box was checked. A no-op,
// not an error, for an "admin"-role account (its Permissions are never
// consulted — see AccountPermissions' doc comment) so a caller doesn't
// need to special-case role before calling this. Callers (internal/
// webserver's admin-only handlers) are responsible for verifying the
// caller is actually an admin, matching CreateAccount's own convention.
func (a *App) UpdateAccountPermissions(id string, perms config.AccountPermissions) error {
	a.remoteAccountsMu.Lock()
	var acc *config.Account
	for i := range a.cfg.RemoteAccess.Accounts {
		if a.cfg.RemoteAccess.Accounts[i].ID == id {
			acc = &a.cfg.RemoteAccess.Accounts[i]
			break
		}
	}
	if acc == nil {
		a.remoteAccountsMu.Unlock()
		return apierr.Newf(apierr.AccountNotFound, "account not found: %s", id)
	}
	name := acc.Username
	err := a.updateConfig(func(*config.AppConfig) {
		if acc.Role == "user" {
			acc.Permissions = perms
		}
	})
	a.remoteAccountsMu.Unlock()
	if err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	a.emitEvent("remote_auth:permissions_updated", name)
	return nil
}

// DeleteAccount removes an account permanently. Refuses to remove the
// last remaining "admin"-role account — without this guard, an admin
// could lock every account (including themselves) out of every
// admin-only endpoint with no recovery path short of hand-editing
// config.yaml, since NeedsSetup()/the bootstrap endpoint only ever
// re-opens when Accounts *and* the legacy Username are both empty, not
// merely when no admin remains.
func (a *App) DeleteAccount(id string) error {
	a.remoteAccountsMu.Lock()
	accounts := a.cfg.RemoteAccess.Accounts
	idx := -1
	for i, acc := range accounts {
		if acc.ID == id {
			idx = i
			break
		}
	}
	if idx == -1 {
		a.remoteAccountsMu.Unlock()
		return apierr.Newf(apierr.AccountNotFound, "account not found: %s", id)
	}
	if accounts[idx].Role == "admin" {
		adminCount := 0
		for _, acc := range accounts {
			if acc.Role == "admin" {
				adminCount++
			}
		}
		if adminCount <= 1 {
			a.remoteAccountsMu.Unlock()
			return apierr.Newf(apierr.LastAdmin, "cannot remove the last admin account")
		}
	}
	name := accounts[idx].Username
	err := a.updateConfig(func(cfg *config.AppConfig) {
		cfg.RemoteAccess.Accounts = append(accounts[:idx], accounts[idx+1:]...)
	})
	a.remoteAccountsMu.Unlock()
	if err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	a.emitEvent("remote_auth:account_deleted", name)
	return nil
}

// SessionSubject returns the username a currently-valid session token was
// issued for, re-checked against the live account list (same resolution
// as sessionSubjectRole — a deleted/renamed account invalidates its
// outstanding sessions immediately). ok=false for device tokens, expired
// or garbage credentials.
func (a *App) SessionSubject(token string) (string, bool) {
	subject, _, ok := a.sessionSubjectRole(token)
	return subject, ok
}

// ChangeAccountPassword updates an account's password hash. Self-service
// (the account the session was issued for — matched by id or the
// account's username) requires the current password; changing someone
// else's account requires an admin session. The password change does NOT
// invalidate outstanding sessions (JWT TTL 12h applies, matching
// ValidateRemoteSession's documented limitation).
func (a *App) ChangeAccountPassword(sessionToken, id, currentPassword, newPassword string) error {
	if newPassword == "" {
		return apierr.Newf(apierr.PasswordRequired, "new password is required")
	}
	subject, subjectRole, ok := a.sessionSubjectRole(sessionToken)
	if !ok {
		return apierr.Newf(apierr.SessionRequired, "valid session token is required")
	}

	a.remoteAccountsMu.Lock()
	defer a.remoteAccountsMu.Unlock()
	if len(a.cfg.RemoteAccess.Accounts) == 0 {
		return fmt.Errorf("password change requires accounts")
	}
	var acc *config.Account
	for i := range a.cfg.RemoteAccess.Accounts {
		if a.cfg.RemoteAccess.Accounts[i].ID == id {
			acc = &a.cfg.RemoteAccess.Accounts[i]
			break
		}
	}
	if acc == nil {
		return apierr.Newf(apierr.AccountNotFound, "account not found: %s", id)
	}
	// Self-service (the caller changing their OWN account's password —
	// matched by username, since id is the target account's ID and subject
	// is the caller's username, different value spaces that are never
	// legitimately equal) always requires the current password, admin or
	// not: an admin session is a stolen/shared-machine risk like any other,
	// and a sensitive self-action shouldn't skip re-authentication just
	// because the role happens to be elevated. Only changing SOMEONE ELSE's
	// account is the admin-only, no-current-password-needed path.
	if acc.Username == subject {
		ok, err := remoteauth.VerifyPassword(acc.PasswordHash, currentPassword)
		if err != nil || !ok {
			return apierr.Newf(apierr.PasswordWrong, "current password is incorrect")
		}
	} else if subjectRole != "admin" {
		return apierr.Newf(apierr.NotAdmin, "only admins can change another account's password")
	}
	return a.storeAccountPassword(acc, newPassword)
}

// SetAccountPassword gives an account a new password without a session, for
// the person at the computer Memo runs on: a family member who forgot the
// password needs no other way back in. The handler decides who that is
// (handleAccountByID); this method checks nothing, like CreateAccount.
func (a *App) SetAccountPassword(id, newPassword string) error {
	if newPassword == "" {
		return apierr.Newf(apierr.PasswordRequired, "new password is required")
	}
	a.remoteAccountsMu.Lock()
	defer a.remoteAccountsMu.Unlock()
	for i := range a.cfg.RemoteAccess.Accounts {
		if acc := &a.cfg.RemoteAccess.Accounts[i]; acc.ID == id {
			return a.storeAccountPassword(acc, newPassword)
		}
	}
	return apierr.Newf(apierr.AccountNotFound, "account not found: %s", id)
}

// storeAccountPassword checks, hashes and saves; callers hold remoteAccountsMu.
func (a *App) storeAccountPassword(acc *config.Account, newPassword string) error {
	if err := a.checkNewPassword(newPassword); err != nil {
		return err
	}
	hash, err := remoteauth.HashPassword(newPassword)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	if err := a.updateConfig(func(*config.AppConfig) { acc.PasswordHash = hash }); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	a.emitEvent("remote_auth:password_changed", acc.Username)
	return nil
}
