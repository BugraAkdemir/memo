package app

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"memo/internal/apierr"
	"memo/internal/config"
	"memo/internal/remoteauth"
)

const testSigningKey = "test-signing-key-32-bytes-long!!"

func TestSetRemoteAuthConfig_RejectsInvalidMode(t *testing.T) {
	a := &App{cfg: &config.AppConfig{}}
	if err := a.SetRemoteAuthConfig("bogus", "admin", "hunter2-long-enough"); err == nil {
		t.Fatal("expected an error for an unknown auth mode")
	}
}

func TestSetRemoteAuthConfig_PasswordModeRequiresUsername(t *testing.T) {
	a := &App{cfg: &config.AppConfig{}}
	if err := a.SetRemoteAuthConfig("password", "", "hunter2-long-enough"); err == nil {
		t.Fatal("expected an error when username is empty in password mode")
	}
}

func TestSetRemoteAuthConfig_PasswordModeRequiresPasswordWhenNoneStored(t *testing.T) {
	a := &App{cfg: &config.AppConfig{}}
	if err := a.SetRemoteAuthConfig("password", "admin", ""); err == nil {
		t.Fatal("expected an error when no password is set and none was ever stored")
	}
}

func TestSetRemoteAuthConfig_TokenModeNeedsNoCredentials(t *testing.T) {
	// "token" and "none" never touch Username/PasswordHash, so this must
	// succeed with both empty — and since it's a value that never reaches
	// config.Save's error path from validation, it exercises the actual
	// persisted method rather than being skipped for Save-avoidance.
	dir := t.TempDir()
	if _, err := config.Load(filepath.Join(dir, "config.yaml")); err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	a := &App{cfg: config.Get(), events: &eventRing{}}
	if err := a.SetRemoteAuthConfig("token", "", ""); err != nil {
		t.Fatalf("SetRemoteAuthConfig: %v", err)
	}
	if a.cfg.RemoteAccess.AuthMode != "token" {
		t.Errorf("AuthMode = %q, want %q", a.cfg.RemoteAccess.AuthMode, "token")
	}
}

func TestSetRemoteAuthConfig_SuccessPersistsHashNotPlaintext(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if _, err := config.Load(path); err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	a := &App{cfg: config.Get(), events: &eventRing{}}

	if err := a.SetRemoteAuthConfig("password", "admin", "hunter2-long-enough"); err != nil {
		t.Fatalf("SetRemoteAuthConfig: %v", err)
	}
	if a.cfg.RemoteAccess.Username != "admin" {
		t.Errorf("Username = %q, want %q", a.cfg.RemoteAccess.Username, "admin")
	}
	if a.cfg.RemoteAccess.PasswordHash == "" || a.cfg.RemoteAccess.PasswordHash == "hunter2-long-enough" {
		t.Errorf("expected PasswordHash to be a hash, not empty or plaintext, got %q", a.cfg.RemoteAccess.PasswordHash)
	}
	ok, err := remoteauth.VerifyPassword(a.cfg.RemoteAccess.PasswordHash, "hunter2-long-enough")
	if err != nil || !ok {
		t.Errorf("expected stored hash to verify against the original password, ok=%v err=%v", ok, err)
	}

	// Reload from disk to confirm it was actually persisted, not just
	// mutated in memory.
	reloaded, err := config.Load(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if reloaded.RemoteAccess.Username != "admin" {
		t.Errorf("persisted Username = %q, want %q", reloaded.RemoteAccess.Username, "admin")
	}
}

func TestSetRemoteAuthConfig_EmptyPasswordKeepsExistingHash(t *testing.T) {
	dir := t.TempDir()
	if _, err := config.Load(filepath.Join(dir, "config.yaml")); err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	a := &App{cfg: config.Get(), events: &eventRing{}}
	if err := a.SetRemoteAuthConfig("password", "admin", "hunter2-long-enough"); err != nil {
		t.Fatalf("initial SetRemoteAuthConfig: %v", err)
	}
	firstHash := a.cfg.RemoteAccess.PasswordHash

	// Re-saving with the same mode/username and an empty password (e.g. the
	// Settings form re-submitted without retyping the password) must not
	// wipe the existing hash.
	if err := a.SetRemoteAuthConfig("password", "admin", ""); err != nil {
		t.Fatalf("second SetRemoteAuthConfig: %v", err)
	}
	if a.cfg.RemoteAccess.PasswordHash != firstHash {
		t.Error("expected an empty password on a later call to leave the existing hash untouched")
	}
}

func TestCreateAndListAndRevokeRemoteDevice(t *testing.T) {
	dir := t.TempDir()
	if _, err := config.Load(filepath.Join(dir, "config.yaml")); err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	a := &App{cfg: config.Get(), events: &eventRing{}}

	plain, err := a.CreateRemoteDevice("Laptop")
	if err != nil {
		t.Fatalf("CreateRemoteDevice: %v", err)
	}
	if plain == "" {
		t.Fatal("expected a non-empty plaintext token")
	}

	devices := a.ListRemoteDevices().([]RemoteDeviceInfo)
	if len(devices) != 1 {
		t.Fatalf("expected 1 device, got %d", len(devices))
	}
	if devices[0].Name != "Laptop" {
		t.Errorf("device name = %q, want %q", devices[0].Name, "Laptop")
	}

	// Pre-seed LastSeenAt so the verify call below doesn't also trip
	// VerifyRemoteDeviceToken's staleness threshold and fire its async
	// config.Save — that path is covered on its own, without a real
	// config.Load, by TestVerifyRemoteDeviceToken_UpdatesLastSeenInMemory;
	// mixing the two here would race an out-of-band goroutine against this
	// test's own t.TempDir() cleanup.
	a.cfg.RemoteAccess.Devices[0].LastSeenAt = time.Now()

	if !a.VerifyRemoteDeviceToken(plain) {
		t.Error("expected the freshly created device token to verify")
	}
	if a.VerifyRemoteDeviceToken("memo-not-a-real-token-at-all") {
		t.Error("expected a bogus token to fail verification")
	}

	if err := a.RevokeRemoteDevice(devices[0].ID); err != nil {
		t.Fatalf("RevokeRemoteDevice: %v", err)
	}
	if len(a.ListRemoteDevices().([]RemoteDeviceInfo)) != 0 {
		t.Error("expected device list to be empty after revocation")
	}
	if a.VerifyRemoteDeviceToken(plain) {
		t.Error("expected a revoked device's token to no longer verify")
	}
}

func TestRevokeRemoteDevice_UnknownIDFails(t *testing.T) {
	dir := t.TempDir()
	if _, err := config.Load(filepath.Join(dir, "config.yaml")); err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	a := &App{cfg: config.Get(), events: &eventRing{}}
	if err := a.RevokeRemoteDevice("does-not-exist"); err == nil {
		t.Fatal("expected an error revoking a device ID that doesn't exist")
	}
}

func TestVerifyRemoteDeviceToken_UpdatesLastSeenInMemory(t *testing.T) {
	// Deliberately does NOT go through config.Load/Save (see the package's
	// other tests for why: config.Save is a process-wide global). A brand
	// new device's zero-value LastSeenAt would trip VerifyRemoteDeviceToken's
	// staleness threshold and fire an async config.Save — avoided here by
	// asserting only the synchronous in-memory mutation, which is what this
	// test actually targets.
	plain := remoteauth.GenerateDeviceToken()
	a := &App{cfg: &config.AppConfig{
		RemoteAccess: config.RemoteAccessConfig{
			Devices: []config.RemoteDevice{{
				ID:         "dev1",
				Name:       "Phone",
				TokenHash:  remoteauth.HashToken(plain),
				LastSeenAt: time.Now(), // not stale — no background Save triggered
			}},
		},
	}}
	if !a.VerifyRemoteDeviceToken(plain) {
		t.Fatal("expected token to verify")
	}
	if time.Since(a.cfg.RemoteAccess.Devices[0].LastSeenAt) > time.Second {
		t.Error("expected LastSeenAt to be updated to approximately now")
	}
}

func TestLoginRemotePassword_WrongModeRejected(t *testing.T) {
	a := &App{cfg: &config.AppConfig{RemoteAccess: config.RemoteAccessConfig{AuthMode: "token"}}}
	if _, _, err := a.LoginRemotePassword("1.2.3.4", "admin", "hunter2-long-enough", false); err == nil {
		t.Fatal("expected login to be rejected when auth mode doesn't support passwords")
	}
}

func newPasswordApp(t *testing.T, username, password string) *App {
	t.Helper()
	hash, err := remoteauth.HashPassword(password)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	return &App{
		cfg: &config.AppConfig{RemoteAccess: config.RemoteAccessConfig{
			AuthMode:     "password",
			Username:     username,
			PasswordHash: hash,
		}},
		sessionKey: []byte(testSigningKey),
		events:     &eventRing{},
	}
}

func TestLoginRemotePassword_CorrectCredentialsIssueValidSession(t *testing.T) {
	a := newPasswordApp(t, "admin", "hunter2-long-enough")
	token, role, err := a.LoginRemotePassword("1.2.3.4", "admin", "hunter2-long-enough", false)
	if err != nil {
		t.Fatalf("LoginRemotePassword: %v", err)
	}
	if token == "" {
		t.Fatal("expected a non-empty session token")
	}
	if role != "admin" {
		t.Errorf("role = %q, want %q (legacy single-credential path)", role, "admin")
	}
	if !a.ValidateRemoteSession(token) {
		t.Error("expected the issued session token to validate")
	}
}

func TestLoginRemotePassword_WrongPasswordFails(t *testing.T) {
	a := newPasswordApp(t, "admin", "hunter2-long-enough")
	if _, _, err := a.LoginRemotePassword("1.2.3.4", "admin", "wrongpassword", false); err == nil {
		t.Fatal("expected wrong password to fail")
	}
}

// TestLoginRemotePassword_RememberIssuesLongLivedToken is the "beni hatırla"
// contract: with remember=true the issued token must carry the 30-day
// lifetime (RememberSessionTTL), not the default 12h one — otherwise the
// checkbox is a no-op and the client is re-prompted daily.
func TestLoginRemotePassword_RememberIssuesLongLivedToken(t *testing.T) {
	a := newPasswordApp(t, "admin", "hunter2-long-enough")
	token, _, err := a.LoginRemotePassword("1.2.3.4", "admin", "hunter2-long-enough", true)
	if err != nil {
		t.Fatalf("LoginRemotePassword(remember): %v", err)
	}
	claims := &jwt.RegisteredClaims{}
	if _, err := jwt.ParseWithClaims(token, claims, func(t *jwt.Token) (interface{}, error) {
		return a.sessionKey, nil
	}); err != nil {
		t.Fatalf("parse token: %v", err)
	}
	lifetime := claims.ExpiresAt.Sub(claims.IssuedAt.Time)
	if lifetime < remoteauth.RememberSessionTTL-time.Minute {
		t.Errorf("lifetime = %v, want ~%v (remembered session)", lifetime, remoteauth.RememberSessionTTL)
	}
	if lifetime <= remoteauth.SessionTTL {
		t.Errorf("lifetime = %v, must exceed the default %v", lifetime, remoteauth.SessionTTL)
	}
}

func TestLoginRemotePassword_WrongUsernameFails(t *testing.T) {
	a := newPasswordApp(t, "admin", "hunter2-long-enough")
	if _, _, err := a.LoginRemotePassword("1.2.3.4", "notadmin", "hunter2-long-enough", false); err == nil {
		t.Fatal("expected wrong username to fail")
	}
}

func TestLoginRemotePassword_LocksOutAfterRepeatedFailures(t *testing.T) {
	a := newPasswordApp(t, "admin", "hunter2-long-enough")
	var lastErr error
	for i := 0; i < 10; i++ {
		_, _, lastErr = a.LoginRemotePassword("1.2.3.4", "admin", "wrongpassword", false)
	}
	le, ok := lastErr.(*remoteLoginError)
	if !ok || le.LockedFor() <= 0 {
		t.Fatalf("expected a lockout error after repeated failures, got %v", lastErr)
	}
	// Even the correct password must be rejected while locked out.
	if _, _, err := a.LoginRemotePassword("1.2.3.4", "admin", "hunter2-long-enough", false); err == nil {
		t.Error("expected correct credentials to still be rejected during lockout")
	}
}

func TestValidateRemoteSession_RejectsGarbage(t *testing.T) {
	a := &App{
		cfg:        &config.AppConfig{RemoteAccess: config.RemoteAccessConfig{Username: "admin"}},
		sessionKey: []byte(testSigningKey),
	}
	if a.ValidateRemoteSession("not-a-real-token") {
		t.Error("expected a garbage token to fail validation")
	}
}

func TestValidateRemoteSession_RejectsTokenForRenamedUser(t *testing.T) {
	a := newPasswordApp(t, "admin", "hunter2-long-enough")
	token, _, err := a.LoginRemotePassword("1.2.3.4", "admin", "hunter2-long-enough", false)
	if err != nil {
		t.Fatalf("LoginRemotePassword: %v", err)
	}
	a.cfg.RemoteAccess.Username = "someoneelse"
	if a.ValidateRemoteSession(token) {
		t.Error("expected a session issued for the old username to fail after a rename")
	}
}

// ── Faz 5.1 (yapacam.md): multi-account / role model ───────────────────

func newAccountsApp(t *testing.T) *App {
	t.Helper()
	dir := t.TempDir()
	if _, err := config.Load(filepath.Join(dir, "config.yaml")); err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	return &App{cfg: config.Get(), events: &eventRing{}, sessionKey: []byte(testSigningKey)}
}

func TestNeedsSetup_TrueOnFreshInstall(t *testing.T) {
	a := newAccountsApp(t)
	if !a.NeedsSetup() {
		t.Error("expected a fresh install with no accounts and no legacy password to need setup")
	}
}

func TestNeedsSetup_FalseWhenLegacyPasswordAlreadyConfigured(t *testing.T) {
	a := newPasswordApp(t, "admin", "hunter2-long-enough")
	if a.NeedsSetup() {
		t.Error("expected a pre-Faz-5.1 install with password auth already configured to not need setup")
	}
}

func TestCreateAdminAccount_Succeeds(t *testing.T) {
	a := newAccountsApp(t)
	token, err := a.CreateAdminAccount("alice", "hunter2-long-enough")
	if err != nil {
		t.Fatalf("CreateAdminAccount: %v", err)
	}
	if token == "" {
		t.Fatal("expected a non-empty session token")
	}
	if a.NeedsSetup() {
		t.Error("expected NeedsSetup to be false immediately after bootstrap")
	}
	if a.cfg.RemoteAccess.AuthMode != "password" {
		t.Errorf("AuthMode = %q, want %q (should upgrade from default token mode)", a.cfg.RemoteAccess.AuthMode, "password")
	}
	role, ok := a.SessionRole(token)
	if !ok || role != "admin" {
		t.Errorf("SessionRole = (%q, %v), want (\"admin\", true)", role, ok)
	}
}

func TestCreateAdminAccount_FailsWhenAlreadySetUp(t *testing.T) {
	a := newAccountsApp(t)
	if _, err := a.CreateAdminAccount("alice", "hunter2-long-enough"); err != nil {
		t.Fatalf("first CreateAdminAccount: %v", err)
	}
	if _, err := a.CreateAdminAccount("mallory", "hunter3-long-enough"); err == nil {
		t.Fatal("expected a second bootstrap call to be rejected")
	}
}

// The desktop app settles "only this computer" at the first start. Whoever adds an
// account in Settings later must be able to sign in with it.
func TestCreateAccount_FirstAccountAfterDeclineCanSignIn(t *testing.T) {
	a := newAccountsApp(t)
	if err := a.DeclineSetup(); err != nil {
		t.Fatal(err)
	}
	if a.NeedsSetup() {
		t.Fatal("a declined setup is still open to the first visitor")
	}
	if err := a.CreateAccount("alice", "a long password", "admin", config.AccountPermissions{}); err != nil {
		t.Fatal(err)
	}
	if got := a.cfg.RemoteAccess.AuthMode; got != "token_password" {
		t.Errorf("AuthMode = %q, the password of the only account would never be asked for", got)
	}
}

func TestCreateAdminAccount_PreservesTokenPasswordMode(t *testing.T) {
	a := newAccountsApp(t)
	a.cfg.RemoteAccess.AuthMode = "token_password"
	if _, err := a.CreateAdminAccount("alice", "hunter2-long-enough"); err != nil {
		t.Fatalf("CreateAdminAccount: %v", err)
	}
	if a.cfg.RemoteAccess.AuthMode != "token_password" {
		t.Errorf("AuthMode = %q, want unchanged %q", a.cfg.RemoteAccess.AuthMode, "token_password")
	}
}

func TestBootstrapTokenAuth_Succeeds(t *testing.T) {
	a := newAccountsApp(t)
	token, err := a.BootstrapTokenAuth("Auth setup")
	if err != nil {
		t.Fatalf("BootstrapTokenAuth: %v", err)
	}
	if token == "" {
		t.Fatal("expected a non-empty device token")
	}
	if a.cfg.RemoteAccess.AuthMode != "token" {
		t.Errorf("AuthMode = %q, want %q", a.cfg.RemoteAccess.AuthMode, "token")
	}
	if !a.VerifyRemoteDeviceToken(token) {
		t.Error("expected the returned token to verify as a valid device token")
	}
}

// TestBootstrapTokenAuth_FlipsNeedsSetup guards the actual bug reported
// live: the token-only setup path never created an Accounts entry, so
// NeedsSetup() stayed true forever after it — which meant every later
// probeAuth() 401 (a rotated/revoked device token, a momentary network
// blip misread as unauthorized) permanently cleared the frontend's local
// "setup already declined" flag and threw a working install back into the
// full first-run wizard. Without SetupBootstrapped, this assertion fails
// (NeedsSetup stays true).
func TestBootstrapTokenAuth_FlipsNeedsSetup(t *testing.T) {
	a := newAccountsApp(t)
	if !a.NeedsSetup() {
		t.Fatal("expected a fresh install to need setup before bootstrapping")
	}
	if _, err := a.BootstrapTokenAuth("Auth setup"); err != nil {
		t.Fatalf("BootstrapTokenAuth: %v", err)
	}
	if a.NeedsSetup() {
		t.Error("expected NeedsSetup to be false immediately after token bootstrap")
	}
}

func TestBootstrapTokenAuth_FailsWhenAlreadySetUp(t *testing.T) {
	a := newAccountsApp(t)
	if _, err := a.BootstrapTokenAuth("Auth setup"); err != nil {
		t.Fatalf("first BootstrapTokenAuth: %v", err)
	}
	if _, err := a.BootstrapTokenAuth("Another device"); err == nil {
		t.Fatal("expected a second bootstrap call to be rejected")
	}
}

// TestBootstrapTokenAuth_FailsAfterAdminAccountCreated and its mirror below
// guard the cross-path race the re-check-under-lock comments call out:
// whichever first-run bootstrap method wins must permanently close the
// other one too, not just its own.
func TestBootstrapTokenAuth_FailsAfterAdminAccountCreated(t *testing.T) {
	a := newAccountsApp(t)
	if _, err := a.CreateAdminAccount("alice", "hunter2-long-enough"); err != nil {
		t.Fatalf("CreateAdminAccount: %v", err)
	}
	if _, err := a.BootstrapTokenAuth("Auth setup"); err == nil {
		t.Fatal("expected token bootstrap to be rejected once an admin account already exists")
	}
}

func TestCreateAdminAccount_FailsAfterTokenBootstrap(t *testing.T) {
	a := newAccountsApp(t)
	if _, err := a.BootstrapTokenAuth("Auth setup"); err != nil {
		t.Fatalf("BootstrapTokenAuth: %v", err)
	}
	if _, err := a.CreateAdminAccount("alice", "hunter2-long-enough"); err == nil {
		t.Fatal("expected admin account creation to be rejected once token bootstrap already ran")
	}
}

func TestLoginRemotePassword_UsesAccountsAndReturnsRole(t *testing.T) {
	a := newAccountsApp(t)
	if _, err := a.CreateAdminAccount("alice", "adminpass-long-enough"); err != nil {
		t.Fatalf("CreateAdminAccount: %v", err)
	}
	if err := a.CreateAccount("bob", "userpass-long-enough", "user", config.AccountPermissions{}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}

	_, role, err := a.LoginRemotePassword("1.2.3.4", "alice", "adminpass-long-enough", false)
	if err != nil || role != "admin" {
		t.Errorf("alice login: role=%q err=%v, want role=admin err=nil", role, err)
	}
	_, role, err = a.LoginRemotePassword("1.2.3.4", "bob", "userpass-long-enough", false)
	if err != nil || role != "user" {
		t.Errorf("bob login: role=%q err=%v, want role=user err=nil", role, err)
	}
	if _, _, err := a.LoginRemotePassword("1.2.3.4", "bob", "wrongpass", false); err == nil {
		t.Error("expected wrong password to fail even though the username exists")
	}
}

func TestSessionRole_UnrecognizedTokenReturnsFalse(t *testing.T) {
	a := newAccountsApp(t)
	if _, ok := a.SessionRole("not-a-real-token"); ok {
		t.Error("expected an unrecognized token to return ok=false")
	}
}

func TestSessionRole_DeletedAccountInvalidatesSession(t *testing.T) {
	a := newAccountsApp(t)
	if _, err := a.CreateAdminAccount("alice", "adminpass-long-enough"); err != nil {
		t.Fatalf("CreateAdminAccount: %v", err)
	}
	if err := a.CreateAccount("bob", "userpass-long-enough", "user", config.AccountPermissions{}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	token, role, err := a.LoginRemotePassword("1.2.3.4", "bob", "userpass-long-enough", false)
	if err != nil || role != "user" {
		t.Fatalf("bob login: role=%q err=%v", role, err)
	}
	if _, ok := a.SessionRole(token); !ok {
		t.Fatal("expected bob's session to validate before deletion")
	}

	accounts := a.ListAccounts().([]AccountInfo)
	var bobID string
	for _, acc := range accounts {
		if acc.Username == "bob" {
			bobID = acc.ID
		}
	}
	if err := a.DeleteAccount(bobID); err != nil {
		t.Fatalf("DeleteAccount: %v", err)
	}
	if _, ok := a.SessionRole(token); ok {
		t.Error("expected bob's session to stop validating after his account was deleted")
	}
}

func TestCreateAccount_DuplicateUsernameRejected(t *testing.T) {
	a := newAccountsApp(t)
	if err := a.CreateAccount("bob", "pass1-long-enough", "user", config.AccountPermissions{}); err != nil {
		t.Fatalf("first CreateAccount: %v", err)
	}
	if err := a.CreateAccount("bob", "pass2-long-enough", "admin", config.AccountPermissions{}); err == nil {
		t.Error("expected a duplicate username to be rejected")
	}
}

func TestCreateAccount_InvalidRoleRejected(t *testing.T) {
	a := newAccountsApp(t)
	if err := a.CreateAccount("bob", "pass1-long-enough", "superuser", config.AccountPermissions{}); err == nil {
		t.Error("expected an unrecognized role to be rejected")
	}
}

func TestDeleteAccount_CannotRemoveLastAdmin(t *testing.T) {
	a := newAccountsApp(t)
	token, err := a.CreateAdminAccount("alice", "adminpass-long-enough")
	if err != nil {
		t.Fatalf("CreateAdminAccount: %v", err)
	}
	_, ok := a.SessionRole(token)
	if !ok {
		t.Fatal("expected the bootstrap session to validate")
	}
	accounts := a.ListAccounts().([]AccountInfo)
	if len(accounts) != 1 {
		t.Fatalf("expected 1 account, got %d", len(accounts))
	}
	if err := a.DeleteAccount(accounts[0].ID); err == nil {
		t.Error("expected deleting the last admin account to be rejected")
	}
}

func TestDeleteAccount_AllowsRemovingNonLastAdmin(t *testing.T) {
	a := newAccountsApp(t)
	if _, err := a.CreateAdminAccount("alice", "adminpass-long-enough"); err != nil {
		t.Fatalf("CreateAdminAccount: %v", err)
	}
	if err := a.CreateAccount("carol", "carolpass-long-enough", "admin", config.AccountPermissions{}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	accounts := a.ListAccounts().([]AccountInfo)
	var aliceID string
	for _, acc := range accounts {
		if acc.Username == "alice" {
			aliceID = acc.ID
		}
	}
	if aliceID == "" {
		t.Fatal("expected to find alice's account")
	}
	if err := a.DeleteAccount(aliceID); err != nil {
		t.Errorf("expected deleting one of two admins to succeed, got %v", err)
	}
}

func TestDeleteAccount_RemovingUserAccountNeverBlocked(t *testing.T) {
	a := newAccountsApp(t)
	if _, err := a.CreateAdminAccount("alice", "adminpass-long-enough"); err != nil {
		t.Fatalf("CreateAdminAccount: %v", err)
	}
	if err := a.CreateAccount("bob", "userpass-long-enough", "user", config.AccountPermissions{}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	accounts := a.ListAccounts().([]AccountInfo)
	var bobID string
	for _, acc := range accounts {
		if acc.Username == "bob" {
			bobID = acc.ID
		}
	}
	if err := a.DeleteAccount(bobID); err != nil {
		t.Errorf("expected deleting a non-admin account to succeed, got %v", err)
	}
}

func hashTestPassword(t *testing.T, pw string) string {
	t.Helper()
	h, err := remoteauth.HashPassword(pw)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	return h
}

func sessionTokenFor(t *testing.T, a *App, username, role string) string {
	t.Helper()
	tok, err := remoteauth.IssueSessionToken([]byte(testSigningKey), username, role)
	if err != nil {
		t.Fatalf("IssueSessionToken: %v", err)
	}
	return tok
}

func accountsApp(t *testing.T) *App {
	t.Helper()
	dir := t.TempDir()
	if _, err := config.Load(filepath.Join(dir, "config.yaml")); err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	a := &App{cfg: config.Get(), events: &eventRing{}, sessionKey: []byte(testSigningKey)}
	a.cfg.RemoteAccess.Accounts = []config.Account{
		{ID: "a-admin", Username: "admin", PasswordHash: hashTestPassword(t, "adminpw"), Role: "admin", CreatedAt: time.Now()},
		{ID: "a-user", Username: "kaya", PasswordHash: hashTestPassword(t, "userpw"), Role: "user", CreatedAt: time.Now()},
	}
	return a
}

func TestSessionSubject_ValidSessionReturnsUsername(t *testing.T) {
	a := accountsApp(t)
	tok := sessionTokenFor(t, a, "admin", "admin")
	got, ok := a.SessionSubject(tok)
	if !ok || got != "admin" {
		t.Errorf("SessionSubject = (%q, %v), want (\"admin\", true)", got, ok)
	}
}

func TestSessionSubject_GarbageTokenFails(t *testing.T) {
	a := accountsApp(t)
	if got, ok := a.SessionSubject("garbage"); ok || got != "" {
		t.Errorf("SessionSubject(garbage) = (%q, %v), want (\"\", false)", got, ok)
	}
}

func TestChangeAccountPassword_SelfServiceNeedsCurrentPassword(t *testing.T) {
	a := accountsApp(t)
	tok := sessionTokenFor(t, a, "kaya", "user")
	err := a.ChangeAccountPassword(tok, "a-user", "wrongpw", "newpw-long-enough")
	if err == nil || err.Error() != "current password is incorrect" {
		t.Fatalf("wrong current password: err = %v, want 'current password is incorrect'", err)
	}
	if err := a.ChangeAccountPassword(tok, "a-user", "userpw", "newpw-long-enough"); err != nil {
		t.Fatalf("self-service change: %v", err)
	}
	ok, verr := remoteauth.VerifyPassword(a.cfg.RemoteAccess.Accounts[1].PasswordHash, "newpw-long-enough")
	if verr != nil || !ok {
		t.Errorf("expected new password to verify, ok=%v err=%v", ok, verr)
	}
}

func TestChangeAccountPassword_AdminChangesOtherWithoutCurrentPassword(t *testing.T) {
	a := accountsApp(t)
	tok := sessionTokenFor(t, a, "admin", "admin")
	if err := a.ChangeAccountPassword(tok, "a-user", "", "freshpw-long-enough"); err != nil {
		t.Fatalf("admin change: %v", err)
	}
	ok, verr := remoteauth.VerifyPassword(a.cfg.RemoteAccess.Accounts[1].PasswordHash, "freshpw-long-enough")
	if verr != nil || !ok {
		t.Errorf("expected freshpw to verify, ok=%v err=%v", ok, verr)
	}
}

func TestChangeAccountPassword_UserCannotChangeOthers(t *testing.T) {
	a := accountsApp(t)
	tok := sessionTokenFor(t, a, "kaya", "user")
	err := a.ChangeAccountPassword(tok, "a-admin", "", "hacked")
	if err == nil || err.Error() != "only admins can change another account's password" {
		t.Fatalf("err = %v, want 'only admins can change another account's password'", err)
	}
}

func TestChangeAccountPassword_UnknownAccountFails(t *testing.T) {
	a := accountsApp(t)
	tok := sessionTokenFor(t, a, "admin", "admin")
	if err := a.ChangeAccountPassword(tok, "nope", "", "x"); err == nil || err.Error() != "account not found: nope" {
		t.Fatalf("err = %v, want 'account not found: nope'", err)
	}
}

func TestChangeAccountPassword_RequiresValidSessionAndNewPassword(t *testing.T) {
	a := accountsApp(t)
	if err := a.ChangeAccountPassword("garbage", "a-admin", "", "x"); err == nil || err.Error() != "valid session token is required" {
		t.Fatalf("garbage session: err = %v, want 'valid session token is required'", err)
	}
	tok := sessionTokenFor(t, a, "admin", "admin")
	if err := a.ChangeAccountPassword(tok, "a-admin", "", ""); err == nil || err.Error() != "new password is required" {
		t.Fatalf("empty new password: err = %v, want 'new password is required'", err)
	}
	// "a-admin" is admin's own account (self-service), so this still needs
	// the real current password — see TestChangeAccountPassword_
	// AdminChangingOwnPasswordNeedsCurrentPassword for the dedicated
	// regression test on that requirement.
	if err := a.ChangeAccountPassword(tok, "a-admin", "adminpw", "xl-long-enough"); err != nil {
		t.Fatalf("plain change: %v", err)
	}
}

// TestChangeAccountPassword_AdminChangingOwnPasswordNeedsCurrentPassword is
// the regression test for the P1 finding: `id == subject` compared an
// account ID against a username — two value spaces that are never
// legitimately equal — so it was permanently dead code, and the
// surrounding `&& subjectRole != "admin"` meant an admin changing their
// OWN password fell through neither branch, skipping current-password
// verification entirely. Only a non-admin self-service change was ever
// actually checked. An attacker holding a stolen/shared admin session
// token could silently take over the account with no re-authentication.
func TestChangeAccountPassword_AdminChangingOwnPasswordNeedsCurrentPassword(t *testing.T) {
	a := accountsApp(t)
	tok := sessionTokenFor(t, a, "admin", "admin")

	err := a.ChangeAccountPassword(tok, "a-admin", "wrongpw", "hijacked")
	if err == nil || err.Error() != "current password is incorrect" {
		t.Fatalf("admin self-change with wrong current password: err = %v, want 'current password is incorrect'", err)
	}
	err = a.ChangeAccountPassword(tok, "a-admin", "", "hijacked")
	if err == nil || err.Error() != "current password is incorrect" {
		t.Fatalf("admin self-change with NO current password: err = %v, want 'current password is incorrect' (this must not silently succeed)", err)
	}

	if err := a.ChangeAccountPassword(tok, "a-admin", "adminpw", "newadminpw"); err != nil {
		t.Fatalf("admin self-change with correct current password: %v", err)
	}
	ok, verr := remoteauth.VerifyPassword(a.cfg.RemoteAccess.Accounts[0].PasswordHash, "newadminpw")
	if verr != nil || !ok {
		t.Errorf("expected newadminpw to verify, ok=%v err=%v", ok, verr)
	}
}

func TestChangeAccountPassword_LegacyOnlyFails(t *testing.T) {
	a := accountsApp(t)
	a.cfg.RemoteAccess.Accounts = nil
	a.cfg.RemoteAccess.Username = "admin"
	a.cfg.RemoteAccess.PasswordHash = hashTestPassword(t, "pw")
	tok := sessionTokenFor(t, a, "admin", "admin")
	err := a.ChangeAccountPassword(tok, "a-admin", "", "x")
	if err == nil || err.Error() != "password change requires accounts" {
		t.Fatalf("err = %v, want 'password change requires accounts'", err)
	}
}

// ─── Faz 5.1.1 (yapacam.md): granular per-account permissions ───

// TestEffectivePermissions_AdminAlwaysGetsEverything locks in
// AccountPermissions' own doc comment: it's a "user"-only concept, an
// admin account's own (possibly all-false) stored value is never what
// callers should check.
func TestEffectivePermissions_AdminAlwaysGetsEverything(t *testing.T) {
	got := EffectivePermissions("admin", config.AccountPermissions{})
	if got != allPermissions {
		t.Errorf("EffectivePermissions(admin, {}) = %+v, want everything true", got)
	}
}

// TestEffectivePermissions_UnknownRoleFailsOpen matches callerIsAdmin's
// existing fail-open philosophy: a role that isn't exactly "user" (no
// session, a device token, a legacy pre-Faz-5.1 login) must never be
// treated as restricted.
func TestEffectivePermissions_UnknownRoleFailsOpen(t *testing.T) {
	got := EffectivePermissions("", config.AccountPermissions{})
	if got != allPermissions {
		t.Errorf("EffectivePermissions('', {}) = %+v, want everything true", got)
	}
}

// TestEffectivePermissions_UserGetsExactlyItsOwnCheckboxes is the actual
// restriction: a "user" role's own stored (possibly partial) permissions
// pass through unchanged, not widened.
func TestEffectivePermissions_UserGetsExactlyItsOwnCheckboxes(t *testing.T) {
	perms := config.AccountPermissions{Models: true, Memory: false}
	got := EffectivePermissions("user", perms)
	if got != perms {
		t.Errorf("EffectivePermissions(user, %+v) = %+v, want unchanged", perms, got)
	}
}

// TestSessionPermissions_AdminAccountGetsAllTrueRegardlessOfStoredValue
// covers the live-account-list path end to end: even if an admin
// account's Permissions field happens to hold some true/false mix on disk
// (never supposed to be edited, but nothing stops a hand-edited
// config.yaml), a session for it must still resolve to full access.
func TestSessionPermissions_AdminAccountGetsAllTrueRegardlessOfStoredValue(t *testing.T) {
	a := accountsApp(t)
	for i := range a.cfg.RemoteAccess.Accounts {
		if a.cfg.RemoteAccess.Accounts[i].Role == "admin" {
			a.cfg.RemoteAccess.Accounts[i].Permissions = config.AccountPermissions{Memory: false}
		}
	}
	tok := sessionTokenFor(t, a, "admin", "admin")

	got, ok := a.SessionPermissions(tok)
	if !ok {
		t.Fatal("SessionPermissions: ok = false, want true for a valid admin session")
	}
	if got != allPermissions {
		t.Errorf("SessionPermissions(admin) = %+v, want everything true", got)
	}
}

// TestSessionPermissions_UserAccountGetsItsOwnStoredCheckboxes is the
// counterpart for a "user" role — its actual, possibly restricted,
// checkbox state is what a caller must see.
func TestSessionPermissions_UserAccountGetsItsOwnStoredCheckboxes(t *testing.T) {
	a := accountsApp(t)
	want := config.AccountPermissions{Models: true, WhatsApp: true}
	for i := range a.cfg.RemoteAccess.Accounts {
		if a.cfg.RemoteAccess.Accounts[i].Role == "user" {
			a.cfg.RemoteAccess.Accounts[i].Permissions = want
		}
	}
	tok := sessionTokenFor(t, a, "kaya", "user")

	got, ok := a.SessionPermissions(tok)
	if !ok {
		t.Fatal("SessionPermissions: ok = false, want true for a valid user session")
	}
	if got != want {
		t.Errorf("SessionPermissions(user) = %+v, want %+v", got, want)
	}
}

// TestSessionPermissions_InvalidTokenReturnsNotOK mirrors SessionRole's own
// existing garbage-token behavior — ok=false, no permissions leaked.
func TestSessionPermissions_InvalidTokenReturnsNotOK(t *testing.T) {
	a := accountsApp(t)
	_, ok := a.SessionPermissions("not-a-real-token")
	if ok {
		t.Fatal("SessionPermissions: ok = true for a garbage token, want false")
	}
}

// TestUpdateAccountPermissions_ChangesUserAccountAndPersists is the write
// side: an admin editing an existing "user" account's checkboxes after
// creation (not just at creation time).
func TestUpdateAccountPermissions_ChangesUserAccountAndPersists(t *testing.T) {
	a := accountsApp(t)
	newPerms := config.AccountPermissions{Memory: true, Calendar: true}

	if err := a.UpdateAccountPermissions("a-user", newPerms); err != nil {
		t.Fatalf("UpdateAccountPermissions: %v", err)
	}

	acc := a.findAccount("kaya")
	if acc == nil {
		t.Fatal("account kaya not found after update")
	}
	if acc.Permissions != newPerms {
		t.Errorf("stored permissions = %+v, want %+v", acc.Permissions, newPerms)
	}
}

// TestUpdateAccountPermissions_NoOpForAdminAccount matches
// AccountPermissions' own doc comment: an admin's Permissions field is
// never supposed to be meaningfully edited, since it's never consulted.
func TestUpdateAccountPermissions_NoOpForAdminAccount(t *testing.T) {
	a := accountsApp(t)
	if err := a.UpdateAccountPermissions("a-admin", config.AccountPermissions{Memory: true}); err != nil {
		t.Fatalf("UpdateAccountPermissions: %v", err)
	}

	acc := a.findAccount("admin")
	if acc == nil {
		t.Fatal("account admin not found after update")
	}
	if acc.Permissions != (config.AccountPermissions{}) {
		t.Errorf("admin account's permissions changed to %+v, want left untouched (zero value)", acc.Permissions)
	}
}

// TestUpdateAccountPermissions_UnknownIDFails guards against silently
// no-oping a typo'd/stale account id.
func TestUpdateAccountPermissions_UnknownIDFails(t *testing.T) {
	a := accountsApp(t)
	if err := a.UpdateAccountPermissions("does-not-exist", config.AccountPermissions{}); err == nil {
		t.Fatal("expected an error for an unknown account id")
	}
}

// TestCreateAccount_AdminRoleIgnoresPermissionsInput guards the
// role != "user" => perms discarded branch — an admin account created
// with some checkboxes accidentally set in the request body must still
// end up with a zero-value Permissions on disk (harmless either way since
// EffectivePermissions ignores it for admin, but keeps config.yaml honest
// about what's actually consulted).
func TestCreateAccount_AdminRoleIgnoresPermissionsInput(t *testing.T) {
	a := newAccountsApp(t)
	if _, err := a.CreateAdminAccount("root", "rootpass-long-enough"); err != nil {
		t.Fatalf("CreateAdminAccount: %v", err)
	}
	if err := a.CreateAccount("carol", "carolpass-long-enough", "admin", config.AccountPermissions{Memory: true, Agent: true}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}

	acc := a.findAccount("carol")
	if acc == nil {
		t.Fatal("account carol not found")
	}
	if acc.Permissions != (config.AccountPermissions{}) {
		t.Errorf("admin account's stored permissions = %+v, want zero value", acc.Permissions)
	}
}

// TestCreateAccount_UserRoleStoresPermissions is the positive counterpart:
// a "user"-role account's requested checkboxes are actually persisted.
func TestCreateAccount_UserRoleStoresPermissions(t *testing.T) {
	a := newAccountsApp(t)
	if _, err := a.CreateAdminAccount("root", "rootpass-long-enough"); err != nil {
		t.Fatalf("CreateAdminAccount: %v", err)
	}
	want := config.AccountPermissions{Models: true, Routines: true}
	if err := a.CreateAccount("dave", "davepass-long-enough", "user", want); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}

	acc := a.findAccount("dave")
	if acc == nil {
		t.Fatal("account dave not found")
	}
	if acc.Permissions != want {
		t.Errorf("stored permissions = %+v, want %+v", acc.Permissions, want)
	}
}

// TestSetAccountPassword_OwnerWithoutASession: the owner gives a family member
// a new password at the computer itself, where nobody is signed in.
func TestSetAccountPassword_OwnerWithoutASession(t *testing.T) {
	a := accountsApp(t)
	if err := a.SetAccountPassword("a-user", "freshpw-long-enough"); err != nil {
		t.Fatalf("SetAccountPassword: %v", err)
	}
	if ok, err := remoteauth.VerifyPassword(a.cfg.RemoteAccess.Accounts[1].PasswordHash, "freshpw-long-enough"); err != nil || !ok {
		t.Errorf("the new password does not work: ok=%v err=%v", ok, err)
	}
	if ok, _ := remoteauth.VerifyPassword(a.cfg.RemoteAccess.Accounts[0].PasswordHash, "adminpw"); !ok {
		t.Error("another account's password changed")
	}
	if err := a.SetAccountPassword("nope", "x"); apierr.Code(err) != apierr.AccountNotFound {
		t.Errorf("unknown account: %v", err)
	}
	if err := a.SetAccountPassword("a-user", ""); apierr.Code(err) != apierr.PasswordRequired {
		t.Errorf("empty password: %v", err)
	}
}

// TestPasswordRule_AppliesToEveryPlaceAndSparesOldPasswords: "1" used to be a
// fine password for a server the app offers to publish to the internet.
func TestPasswordRule_AppliesToEveryPlaceAndSparesOldPasswords(t *testing.T) {
	const short, nine, ten = "1", "ğüşiöçABC", "ğüşiöçABCD"
	fresh := newAccountsApp(t)
	for _, pw := range []string{short, nine} {
		if _, err := fresh.CreateAdminAccount("alice", pw); apierr.Code(err) != apierr.PasswordTooShort {
			t.Errorf("CreateAdminAccount(%q): %v", pw, err)
		}
		if err := fresh.SetRemoteAuthConfig("password", "alice", pw); apierr.Code(err) != apierr.PasswordTooShort {
			t.Errorf("SetRemoteAuthConfig(%q): %v", pw, err)
		}
	}
	if _, err := fresh.CreateAdminAccount("alice", ten); err != nil {
		t.Errorf("ten letters must be enough, whatever the alphabet: %v", err)
	}

	a := accountsApp(t) // its passwords are from before the rule
	if err := a.CreateAccount("bob", nine, "user", config.AccountPermissions{}); apierr.Code(err) != apierr.PasswordTooShort {
		t.Errorf("CreateAccount: %v", err)
	}
	if err := a.SetAccountPassword("a-user", nine); apierr.Code(err) != apierr.PasswordTooShort {
		t.Errorf("SetAccountPassword: %v", err)
	}
	tok := sessionTokenFor(t, a, "kaya", "user")
	if err := a.ChangeAccountPassword(tok, "a-user", "userpw", nine); apierr.Code(err) != apierr.PasswordTooShort {
		t.Errorf("ChangeAccountPassword: %v", err)
	}
	a.cfg.RemoteAccess.AuthMode = "password"
	if _, _, err := a.LoginRemotePassword("10.0.0.2", "kaya", "userpw", false); err != nil {
		t.Errorf("an old short password must keep working: %v", err)
	}
}

func TestSetupCode_NeededOnceAndGoneAfterwards(t *testing.T) {
	a := newAccountsApp(t)
	code := a.SetupCode()
	if code == "" || a.SetupCode() != code {
		t.Fatalf("the code must stay the same while Memo runs, got %q", code)
	}
	if err := a.CheckSetupCode("10.0.0.2", ""); apierr.Code(err) != apierr.SetupCodeRequired {
		t.Errorf("no code: %v", err)
	}
	if err := a.CheckSetupCode("10.0.0.2", "AAAA-AAAA"); apierr.Code(err) != apierr.SetupCodeWrong {
		t.Errorf("wrong code: %v", err)
	}
	if err := a.CheckSetupCode("10.0.0.2", code); err != nil {
		t.Errorf("the right code: %v", err)
	}

	// Guessing gets slower, like guessing a password.
	locked := false
	for i := 0; i < 20 && !locked; i++ {
		var le interface{ LockedFor() time.Duration }
		err := a.CheckSetupCode("10.0.0.3", "AAAA-AAAA")
		locked = errors.As(err, &le) && le.LockedFor() > 0
	}
	if !locked {
		t.Error("twenty wrong codes in a row were not slowed down")
	}

	if _, err := a.CreateAdminAccount("alice", "a-long-password"); err != nil {
		t.Fatal(err)
	}
	if got := a.SetupCode(); got != "" {
		t.Errorf("setup is done but the code is still shown: %q", got)
	}
	if err := a.CheckSetupCode("10.0.0.4", code); apierr.Code(err) != apierr.SetupDone {
		t.Errorf("an old code after setup: %v", err)
	}
}
