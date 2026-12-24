// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpinstall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"memo/internal/fileutil"
)

// Follower looks after the agents of a computer that Memo came with: it fetches those
// the person chose, from their makers, and connects every agent that turns up,
// however it got there. Each agent is connected once. Whoever disconnects it later
// meant that, and it stays so.
type Follower struct {
	In     *Installer
	Wanted string            // the list of agents to fetch, kept by the setup
	State  string            // what Follower did before
	Source map[string]string // an agent's name -> its maker's own installer
	Groups []string          // what a connected agent may use

	Client *http.Client
	Now    func() time.Time
	// Reachable, if set, makes Memo run. It is called before an agent is connected,
	// and only then: most rounds find nothing new and must cost nothing.
	Reachable func() (Clients, error)
	// Connected, if set, is told about each agent that Memo has just connected.
	// fetched: it was also just installed.
	Connected func(r Result, fetched bool)
}

type followState struct {
	Offered []string        `json:"offered"` // connected once, never again by itself
	Fetched []string        `json:"fetched,omitempty"`
	Failed  map[string]wait `json:"failed,omitempty"`
}

type wait struct {
	Times int       `json:"times"`
	Until time.Time `json:"until"`
}

const (
	firstRetry   = 2 * time.Minute
	longestRetry = 6 * time.Hour
	fetchLimit   = 15 * time.Minute
	maxInstaller = 1 << 20
)

// Round does what there is to do now. The errors of several agents are joined.
func (f *Follower) Round(ctx context.Context) error {
	var st followState
	if err := readJSON(f.State, &st); err != nil {
		return err
	}
	before, _ := json.Marshal(st)
	err := errors.Join(f.fetchWanted(ctx, &st), f.connectNew(ctx, &st))
	if after, _ := json.Marshal(st); string(after) != string(before) {
		err = errors.Join(err, writeJSON(f.State, st))
	}
	return err
}

func (f *Follower) fetchWanted(ctx context.Context, st *followState) error {
	var wanted []string
	if err := readJSON(f.Wanted, &wanted); err != nil || len(wanted) == 0 {
		return err
	}
	var errs error
	left := wanted[:0:0]
	for _, name := range wanted {
		a, ok := Find(name)
		source := f.Source[name]
		if !ok || a.command == "" || source == "" {
			errs = errors.Join(errs, fmt.Errorf("%q cannot be fetched", name))
			continue
		}
		if _, there := f.In.find(a.command); there {
			continue
		}
		if f.mustWait(st, "fetch "+name) {
			left = append(left, name)
			continue
		}
		err := f.fetch(ctx, source)
		if _, there := f.In.find(a.command); err == nil && !there {
			err = errors.New("its installer ended without installing it")
		}
		f.note(st, "fetch "+name, err)
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("fetching %s: %w", a.Label, err))
			left = append(left, name)
			continue
		}
		st.Fetched = append(st.Fetched, name)
	}
	if len(left) != len(wanted) {
		errs = errors.Join(errs, writeJSON(f.Wanted, left))
	}
	return errs
}

func (f *Follower) connectNew(ctx context.Context, st *followState) error {
	recs, err := f.In.Load()
	if err != nil {
		return err
	}
	var errs error
	for _, a := range agents {
		if slices.Contains(st.Offered, a.Name) {
			continue
		}
		if recordOf(recs, a.Name) >= 0 { // the person was faster
			st.Offered = append(st.Offered, a.Name)
			continue
		}
		if !f.In.found(a) || f.mustWait(st, "connect "+a.Name) {
			continue
		}
		if a.addArgs != nil {
			if _, ok := f.In.find(a.command); !ok {
				continue
			}
		}
		if f.In.Clients == nil && f.Reachable != nil {
			clients, err := f.Reachable()
			if err != nil {
				return errors.Join(errs, err)
			}
			f.In.Clients = clients
		}
		r, err := f.In.Install(ctx, a.Name, Options{Groups: f.Groups, Skill: true})
		f.note(st, "connect "+a.Name, err)
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("connecting %s: %w", a.Label, err))
			continue
		}
		st.Offered = append(st.Offered, a.Name)
		fetched := slices.Contains(st.Fetched, a.Name)
		st.Fetched = slices.DeleteFunc(st.Fetched, func(n string) bool { return n == a.Name })
		if f.Connected != nil {
			f.Connected(r, fetched)
		}
	}
	return errs
}

func (f *Follower) mustWait(st *followState, what string) bool {
	return f.Now().Before(st.Failed[what].Until)
}

// note keeps what failed for a later round, each time a longer one.
func (f *Follower) note(st *followState, what string, err error) {
	if err == nil {
		delete(st.Failed, what)
		return
	}
	if st.Failed == nil {
		st.Failed = map[string]wait{}
	}
	w := st.Failed[what]
	pause := min(firstRetry<<min(w.Times, 10), longestRetry)
	st.Failed[what] = wait{Times: w.Times + 1, Until: f.Now().Add(pause).UTC().Truncate(time.Second)}
}

// fetch runs a maker's own installer as the person, the way its documentation says.
func (f *Follower) fetch(ctx context.Context, source string) error {
	ctx, cancel := context.WithTimeout(ctx, fetchLimit)
	defer cancel()
	script, err := f.download(ctx, source)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "memo-agent-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "install.sh")
	if err := os.WriteFile(path, script, 0o600); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "bash", path)
	cmd.Dir = f.In.Home
	// Nobody is there to answer a question.
	cmd.Env = append(os.Environ(), "CODEX_NON_INTERACTIVE=1", "CI=1", "TMPDIR="+dir)
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("its installer: %w: %s", err, lastLine(string(out)))
	}
	return nil
}

func (f *Follower) download(ctx context.Context, source string) ([]byte, error) {
	if u, err := url.Parse(source); err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("%q is not an https address", source)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil, err
	}
	client := *f.Client
	client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if r.URL.Scheme != "https" || len(via) > 5 {
			return errors.New("it leads to an address that is not https")
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answers %s", source, resp.Status)
	}
	script, err := io.ReadAll(io.LimitReader(resp.Body, maxInstaller+1))
	switch {
	case err != nil:
		return nil, err // half a script must not run
	case len(script) > maxInstaller:
		return nil, fmt.Errorf("%s is too large for an installer", source)
	case !strings.HasPrefix(string(script), "#!"):
		return nil, fmt.Errorf("%s is not an installer", source) // the page of a hotel network
	}
	return script, nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	last := []rune(strings.TrimSpace(lines[len(lines)-1]))
	return string(last[:min(len(last), 300)])
}

func readJSON(path string, into any) error {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func writeJSON(path string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return fileutil.AtomicWrite(path, raw, 0o600)
}
