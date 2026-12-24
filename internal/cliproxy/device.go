// SPDX-License-Identifier: AGPL-3.0-or-later

package cliproxy

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"memo/internal/procjob"
)

// A sign-in with a second device: no browser is needed here, only a page and a code
// to type on it. Of the services Memo offers only Codex has that.
var deviceFlag = map[string]string{ProviderCodex: "-codex-device-login"}

// DeviceLoginLife is how long such a code is good for.
const DeviceLoginLife = 15 * time.Minute

// DevicePage is what the person does on the other device.
type DevicePage struct{ URL, Code string }

var (
	deviceURLRe  = regexp.MustCompile(`(?i)device url:\s*(https://\S+)`)
	deviceCodeRe = regexp.MustCompile(`(?i)device code:\s*([A-Z0-9][A-Z0-9-]{3,31})\s*$`)
)

// DeviceLogin signs in to provider and returns the account. show is called once with
// the page. When ctx ends the program is stopped.
func (m *Manager) DeviceLogin(ctx context.Context, provider string, show func(DevicePage)) (Account, error) {
	flag, ok := deviceFlag[provider]
	if !ok {
		return Account{}, ErrUnknownProvider
	}
	bin, _, err := m.Binary()
	if err != nil {
		return Account{}, err
	}
	if err := os.MkdirAll(m.authDir(), 0o700); err != nil {
		return Account{}, err
	}
	m.mu.Lock()
	err = m.ensureIdentityLocked()
	if err == nil {
		err = os.WriteFile(m.configPath(), []byte(m.renderConfigLocked()), 0o600)
	}
	m.mu.Unlock()
	if err != nil {
		return Account{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, DeviceLoginLife+time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-config", m.configPath(), flag)
	cmd.Dir = m.dir
	// Its own home: whatever it keeps besides the credential goes with the folder.
	cmd.Env = append(m.loginEnv(), "HOME="+m.dir)
	cmd.SysProcAttr = sysProcAttr()
	cmd.Cancel = func() error { killTree(cmd); return nil }
	cmd.WaitDelay = 3 * time.Second
	out, err := cmd.StdoutPipe()
	if err != nil {
		return Account{}, err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return Account{}, fmt.Errorf("cliproxy: start %s login: %w", provider, err)
	}
	procjob.Bind(cmd.Process, "cli-proxy-api login")

	var page DevicePage
	last := ""
	for lines := bufio.NewScanner(out); lines.Scan(); {
		line := strings.TrimSpace(lines.Text())
		if line != "" {
			last = redactLine(line)
		}
		if page.URL != "" && page.Code != "" {
			continue
		}
		if f := deviceURLRe.FindStringSubmatch(line); f != nil {
			page.URL = f[1]
		}
		if f := deviceCodeRe.FindStringSubmatch(line); f != nil {
			page.Code = f[1]
		}
		if page.URL != "" && page.Code != "" {
			show(page)
		}
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return Account{}, ctx.Err()
	}
	for _, ac := range m.Accounts() {
		if ac.Provider == provider {
			return ac, nil
		}
	}
	if err == nil {
		err = errors.New("it ended without an account")
	}
	return Account{}, fmt.Errorf("cliproxy: %s login: %w: %s", provider, err, last)
}

// Credential is the file that a sign-in left.
func (a Account) Credential() (name string, content []byte, err error) {
	content, err = os.ReadFile(a.file)
	return filepath.Base(a.file), content, err
}

// AddCredential puts the file of a sign-in that happened elsewhere in its place.
func (m *Manager) AddCredential(name string, content []byte) error {
	if name != filepath.Base(name) || !strings.HasSuffix(name, ".json") || strings.HasPrefix(name, ".") {
		return fmt.Errorf("cliproxy: %q is not the name of a credential", name)
	}
	if err := os.MkdirAll(m.authDir(), 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(m.authDir(), name), content, 0o600)
}
