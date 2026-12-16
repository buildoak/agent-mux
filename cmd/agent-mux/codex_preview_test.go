package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestCodexPreviewEffectiveAccess(t *testing.T) {
	isolateHome(t)
	installPreflightFakeCodex(t)
	t.Setenv("CODEX_FAKE_CATALOG", modernCodexCatalog)
	t.Setenv("CODEX_FAKE_VERSION", "0.178.0")
	cases := []struct {
		args    []string
		sandbox string
		full    bool
	}{
		{[]string{"--sandbox", "read-only"}, "read-only", false},
		{[]string{"--sandbox", "workspace-write"}, "workspace-write", false},
		{[]string{"--permission-mode", "read-only", "--sandbox", "workspace-write"}, "read-only", false},
		{[]string{"--no-full"}, "danger-full-access", false},
		{nil, "danger-full-access", true},
	}
	for _, tc := range cases {
		args := append([]string{"preview", "-E", "codex", "-m", "gpt-6.3-astra", "--codex-leaf", "-C", t.TempDir()}, tc.args...)
		args = append(args, "inspect this fixture")
		var out, errOut bytes.Buffer
		if exit := run(args, strings.NewReader(""), &out, &errOut); exit != 0 {
			t.Fatalf("preview %v: %s", args, errOut.String())
		}
		var preview struct {
			Spec struct {
				Sandbox    string
				FullAccess bool `json:"full_access"`
			} `json:"dispatch_spec"`
		}
		if err := json.Unmarshal(out.Bytes(), &preview); err != nil {
			t.Fatal(err)
		}
		if preview.Spec.Sandbox != tc.sandbox || preview.Spec.FullAccess != tc.full {
			t.Errorf("preview %v reported sandbox=%q full_access=%v, want %q/%v", tc.args, preview.Spec.Sandbox, preview.Spec.FullAccess, tc.sandbox, tc.full)
		}
	}
}

func TestCodexInheritedModeOnlyFillsUnsetSandbox(t *testing.T) {
	isolateHome(t)
	installPreflightFakeCodex(t)
	t.Setenv("CODEX_FAKE_CATALOG", modernCodexCatalog)
	t.Setenv("CODEX_FAKE_VERSION", "0.178.0")
	t.Setenv("AGENT_MUX_PERMISSION_MODE", "workspace-write")
	base := []string{"preview", "-E", "codex", "-m", "gpt-6.3-astra", "-C", t.TempDir()}
	for _, tc := range []struct {
		args  []string
		stdin string
		want  string
	}{
		{append(base, "--sandbox", "read-only", "work"), "", "read-only"},
		{[]string{"preview", "--stdin"}, `{"engine":"codex","model":"gpt-6.3-astra","prompt":"work","engine_opts":{"sandbox":"read-only"}}`, "read-only"},
		{append(base, "work"), "", "workspace-write"},
		{[]string{"preview", "--stdin"}, `{"engine":"codex","model":"gpt-6.3-astra","prompt":"work"}`, "workspace-write"},
	} {
		var out, errors bytes.Buffer
		if exit := run(tc.args, strings.NewReader(tc.stdin), &out, &errors); exit != 0 {
			t.Fatalf("preview failed: %d: %s %s", exit, out.String(), errors.String())
		}
		var preview struct {
			Spec struct {
				Sandbox string
				Full    bool `json:"full_access"`
			} `json:"dispatch_spec"`
		}
		if err := json.Unmarshal(out.Bytes(), &preview); err != nil {
			t.Fatal(err)
		}
		if preview.Spec.Sandbox != tc.want || preview.Spec.Full {
			t.Errorf("args=%v preview=%+v want %q and restricted access", tc.args, preview.Spec, tc.want)
		}
	}
}
