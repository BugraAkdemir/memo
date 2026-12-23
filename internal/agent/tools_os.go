package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync"
	"time"

	"memo/internal/osbridge"
)

// The system tools of Hale. Memo only asks: the system service decides what runs
// at once, what the person has to approve on the approval screen, and what is
// refused. That is why these tools do not ask in the chat as well.

// OSToolNames are the system tools, in the order they are registered.
var OSToolNames = []string{
	"sys_systemd_manage", "sys_package_env", "sys_btrfs_snapshot",
	"sys_kde_control", "sys_network_security", "sys_gpu_model_orchestrator",
}

const osApprovalHint = " On pending_approval ask the person to press Ctrl+Alt+Shift+Esc, then call again with the same arguments to wait for the decision."

var osToolSpecs = map[string]struct{ description, parameters string }{
	"sys_systemd_manage": {
		"Background services of this computer. status and logs only read. start, stop, restart, enable and disable change the system and need the person's approval." + osApprovalHint,
		`{"type":"object","properties":{"action":{"type":"string","enum":["status","logs","start","stop","restart","enable","disable"]},"unit":{"type":"string","description":"a service, socket, timer or path, for example NetworkManager.service"},"lines":{"type":"integer","description":"logs: how many of the latest lines"}},"required":["action","unit"]}`,
	},
	"sys_package_env": {
		"Installs and removes apps: flatpak_install and flatpak_remove, with app_id. Looks after the version of the system: bootc_status shows it, bootc_check looks for a newer one, bootc_upgrade fetches it for the next restart, bootc_rollback goes back to the previous one. distrobox_create (name, template) and distrobox_exec (name, command) are for developer tools. Nothing can be installed with dnf or rpm here." + osApprovalHint,
		`{"type":"object","properties":{"action":{"type":"string","enum":["flatpak_install","flatpak_remove","distrobox_create","distrobox_exec","bootc_status","bootc_check","bootc_upgrade","bootc_rollback"]},"app_id":{"type":"string","description":"id on Flathub, for example org.mozilla.firefox"},"name":{"type":"string"},"template":{"type":"string","enum":["go","rust","python-ai","node","flutter"]},"command":{"type":"string"}},"required":["action"]}`,
	},
	"sys_btrfs_snapshot": {
		"Restore points of the person's home folder, that is their files and the settings of their apps: create one, list them, see what changed since one (diff: base_id) or between two (and target_id), go back to one with the next restart (rollback: snapshot_id). The system itself goes back with bootc_rollback of sys_package_env." + osApprovalHint,
		`{"type":"object","properties":{"action":{"type":"string","enum":["create","list","diff","rollback"]},"label":{"type":"string","description":"create: a short name"},"snapshot_id":{"type":"string"},"base_id":{"type":"string"},"target_id":{"type":"string"}},"required":["action"]}`,
	},
	"sys_kde_control": {
		"Desktop settings, applied at once: display_set (output, mode, scale, hdr, vrr), audio_route (node_id), power_profile (profile), theme_apply (scheme), kwin_tile (layout: the window in front, or all of them with columns and grid).",
		`{"type":"object","properties":{"action":{"type":"string","enum":["display_set","audio_route","power_profile","theme_apply","kwin_tile"]},"output":{"type":"string","description":"a display, for example DP-1"},"mode":{"type":"string","description":"for example 2560x1440@144"},"hdr":{"type":"string","enum":["true","false"]},"vrr":{"type":"string","enum":["never","always","automatic"]},"scale":{"type":"string","description":"0.5 to 4"},"node_id":{"type":"string","description":"a sound device or a part of its name; leave it out to see the list"},"profile":{"type":"string","enum":["power-saver","balanced","performance"]},"scheme":{"type":"string","description":"night, day, auto or the name of a colour scheme"},"layout":{"type":"string","enum":["left","right","top","bottom","top-left","top-right","bottom-left","bottom-right","maximize","center","columns","grid"]}},"required":["action"]}`,
	},
	"sys_network_security": {
		"audit lists what is reachable from the network and only reads. firewall_add_port opens a port and needs the person's approval. sandbox_run runs a command that cannot touch the person's files, except those in work_dir (command, work_dir, allow_net)." + osApprovalHint,
		`{"type":"object","properties":{"action":{"type":"string","enum":["audit","firewall_add_port","sandbox_run"]},"port":{"type":"string","description":"for example 8080/tcp or 6881-6889/udp"},"work_dir":{"type":"string"},"command":{"type":"string"},"allow_net":{"type":"string","enum":["true","false"]}},"required":["action"]}`,
	},
	"sys_gpu_model_orchestrator": {
		"Reads the graphics card, its memory and how much of it is in use. Changes nothing.",
		`{"type":"object","properties":{"action":{"type":"string","enum":["gpu_telemetry"]}},"required":["action"]}`,
	},
}

// osNext tells the model what an answer means for the person, at the moment it
// matters. A small model follows this more reliably than a rule read long ago.
var osNext = map[string]string{
	osbridge.StatusPendingApproval: "Nothing has been done yet: the person has not decided. Tell them in one sentence what you want to do and why, and ask them to press Ctrl+Alt+Shift+Esc to see and approve it. Then call this tool again with exactly the same arguments; the call waits for their answer.",
	osbridge.StatusDenied:          "Nothing was done: the person or the rules of this computer refused. Accept it. Do not ask again and do not look for another way to do the same thing; say what was not done.",
	osbridge.StatusRunning:         "Approved and still going on. Call this tool again with exactly the same arguments to wait for the result; until then do not say it is finished.",
	osbridge.StatusFailed:          "It did not work. Say what failed in plain words, and look at the cause before you try anything else.",
}

const osNextUnknown = "This answer is not known. Do not claim that it worked."

// RegisterOSTools registers the system tools, served by the socket at socketPath
// ("" = KORTEKS_SYSD_SOCKET or the default).
func (r *ToolRegistry) RegisterOSTools(socketPath string) {
	client := osbridge.NewClient(socketPath)
	reasons := &osReasons{}
	for _, name := range OSToolNames {
		spec := osToolSpecs[name]
		r.Register(ToolDef{
			Name:        name,
			Description: spec.description,
			Parameters:  json.RawMessage(spec.parameters),
			DangerLevel: Safe,
			DangerFn:    osDanger,
			ExecuteFn: func(ctx context.Context, rawArgs json.RawMessage, _ string, _ func(string) error) (string, error) {
				return runOSTool(ctx, client, reasons, name, rawArgs)
			},
		})
	}
}

// osDanger: the service decides about its own actions, but two of them carry a
// free command that can reach the person's files or the network, like
// run_command. Those ask in the chat as run_command does.
func osDanger(rawArgs json.RawMessage) DangerLevel {
	args, err := osArgs(rawArgs)
	if err != nil {
		return Safe // refused before anything runs
	}
	switch args["action"] {
	case "distrobox_exec", "sandbox_run":
		return Dangerous
	}
	return Safe
}

func runOSTool(ctx context.Context, client *osbridge.Client, reasons *osReasons, name string, rawArgs json.RawMessage) (string, error) {
	args, err := osArgs(rawArgs)
	if err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	req := osbridge.ActionRequest{Tool: name, Action: args["action"], TargetSubvol: args["target_subvol"]}
	if req.Action == "" {
		return "", fmt.Errorf("%s: \"action\" is required", name)
	}
	delete(args, "action")
	delete(args, "target_subvol")
	req.Args = args
	key := reasons.keep(&req, AskedFor(ctx))

	res, err := client.Execute(ctx, req)
	if errors.Is(err, osbridge.ErrUnreachable) && ctx.Err() == nil {
		return "", fmt.Errorf("%w, so nothing was done. Tell the person; do not try the same with a terminal command", err)
	}
	if err != nil {
		return "", err
	}
	next, known := osNext[res.Status]
	switch {
	case res.Status == osbridge.StatusOK:
	case !known:
		next = osNextUnknown
	}
	if res.Status != osbridge.StatusPendingApproval && res.Status != osbridge.StatusRunning {
		reasons.forget(key)
	}
	out, err := json.Marshal(struct {
		*osbridge.ActionResult
		Next string `json:"next,omitempty"`
	}{res, next})
	return string(out), err
}

// osArgs reads the arguments as plain text values. Models send numbers and
// booleans where the service expects text ("lines": 50); nested values have no
// meaning here.
func osArgs(raw json.RawMessage) (map[string]string, error) {
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("the arguments must be a JSON object: %w", err)
	}
	args := make(map[string]string, len(parsed))
	for k, v := range parsed {
		switch v := v.(type) {
		case nil:
		case string:
			if v != "" {
				args[k] = v
			}
		case bool:
			args[k] = strconv.FormatBool(v)
		case float64:
			args[k] = strconv.FormatFloat(v, 'f', -1, 64)
		default:
			return nil, fmt.Errorf("%q must be a single value", k)
		}
	}
	return args, nil
}

// osReasons remembers the reason sent with a request that is still open. The
// service recognises a repeated request by its content, and the person may have
// written something else in the meantime.
type osReasons struct {
	mu   sync.Mutex
	open map[string]osReason
}

type osReason struct {
	text string
	at   time.Time
}

const osReasonLife = 15 * time.Minute

func (o *osReasons) keep(req *osbridge.ActionRequest, reason string) string {
	raw, _ := json.Marshal(req) // no reason yet; map keys are sorted
	key := string(raw)
	now := time.Now()
	o.mu.Lock()
	defer o.mu.Unlock()
	for k, r := range o.open {
		if now.Sub(r.at) > osReasonLife {
			delete(o.open, k)
		}
	}
	if known, ok := o.open[key]; ok {
		req.Reason = known.text
		return key
	}
	if o.open == nil {
		o.open = map[string]osReason{}
	}
	o.open[key] = osReason{reason, now}
	req.Reason = reason
	return key
}

func (o *osReasons) forget(key string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.open, key)
}

type askedForKey struct{}

// maxAskedFor bounds the quote: the approval screen has room for a sentence or two.
const maxAskedFor = 280

// WithAskedFor carries what the person typed to the tools of this turn.
func WithAskedFor(ctx context.Context, text string) context.Context {
	if r := []rune(text); len(r) > maxAskedFor {
		text = string(r[:maxAskedFor-1]) + "…"
	}
	return context.WithValue(ctx, askedForKey{}, text)
}

// AskedFor returns what WithAskedFor stored, "" if nothing.
func AskedFor(ctx context.Context) string {
	s, _ := ctx.Value(askedForKey{}).(string)
	return s
}

// OSMode reports whether Memo runs as the assistant of the operating system.
func OSMode() bool {
	if os.Getenv("KORTEKS_OS_MODE") == "1" {
		return true
	}
	_, err := os.Stat(osbridge.DefaultSocketPath)
	return err == nil
}
