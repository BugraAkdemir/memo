package llama

import (
	"strings"
	"testing"
)

func TestParseWindowsAMD(t *testing.T) {
	cases := []struct {
		name, out, want string
		wantMB          int
		ok              bool
	}{
		{
			// AdapterRAM stops at 4 GB; the driver knows better.
			name: "one card", ok: true, want: "AMD Radeon RX 7800 XT", wantMB: 16384,
			out: `{"wmi":[{"name":"AMD Radeon RX 7800 XT","bytes":4293918720}],` +
				`"registry":[{"name":"AMD Radeon RX 7800 XT","bytes":17179869184}]}`,
		},
		{
			name: "graphics in the processor and a card", ok: true, want: "AMD Radeon RX 6600", wantMB: 8192,
			out: `{"wmi":[{"name":"AMD Radeon(TM) Graphics","bytes":536870912},{"name":"AMD Radeon RX 6600","bytes":4293918720}],` +
				`"registry":[{"name":"AMD Radeon(TM) Graphics","bytes":536870912},{"name":"AMD Radeon RX 6600","bytes":8589934592}]}`,
		},
		{
			name: "a name with a comma", ok: true, want: "Radeon Pro, Series W6800", wantMB: 1024,
			out: `{"registry":[],"wmi":[{"name":"Radeon Pro, Series W6800","bytes":1073741824}]}`,
		},
		{
			// The registry keeps cards that were taken out.
			name: "a removed card does not count", ok: false,
			out: `{"wmi":[{"name":"Intel(R) UHD Graphics 630","bytes":1073741824}],` +
				`"registry":[{"name":"AMD Radeon RX 580","bytes":8589934592}]}`,
		},
		{name: "no memory figure", ok: true, want: "AMD Radeon VII", wantMB: 0,
			out: "\r\n" + `{"wmi":[{"name":"AMD Radeon VII","bytes":0}],"registry":null}` + "\r\n"},
		{name: "one adapter written without a list", ok: true, want: "AMD Radeon RX 580", wantMB: 8192,
			out: `{"wmi":{"name":"AMD Radeon RX 580","bytes":4293918720},"registry":{"value":[{"name":"AMD Radeon RX 580","bytes":8589934592}],"Count":1}}`},
		{name: "no adapters", out: `{"wmi":[],"registry":[]}`},
		{name: "not JSON", out: "Get-CimInstance : Access denied"},
	}
	for _, tc := range cases {
		name, mb, ok := parseWindowsAMD([]byte(tc.out))
		if name != tc.want || mb != tc.wantMB || ok != tc.ok {
			t.Errorf("%s: parseWindowsAMD = %q, %d, %v; want %q, %d, %v", tc.name, name, mb, ok, tc.want, tc.wantMB, tc.ok)
		}
	}
}

// The query must run on the PowerShell every Windows ships (5.1).
func TestWindowsGPUQuery_FitsPowerShell5(t *testing.T) {
	for _, bad := range []string{"-NoHeader", "??", "?.", "-AsHashtable"} {
		if strings.Contains(windowsGPUQuery, bad) {
			t.Errorf("the query contains %q", bad)
		}
	}
	// "a" is 61 00 in UTF-16LE.
	if got := encodePowerShell("a"); got != "YQA=" {
		t.Errorf("encodePowerShell(a) = %q, want YQA=", got)
	}
}
