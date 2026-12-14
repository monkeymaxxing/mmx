package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mmx/internal/config"
	"mmx/internal/modules"
)

func TestModuleUsageShowsKindsFilesAndCalls(t *testing.T) {
	t.Setenv("MMX_RUNNER_DIR", t.TempDir())
	dir := t.TempDir()
	t.Chdir(dir)
	description := func(name string) string {
		return "summary: x\nexamples: [{description: x, config: '" + name + ": {}'}]\n"
	}
	for path, text := range map[string]string{
		"mmx_project_settings.yml":                              "project_name: test\ndefault_inventory: example\n",
		"inventories/example.yml":                               "nodes:\n  web01: {address: 192.0.2.10}\n",
		"playbooks/deploy.yml":                                  "fleet_stages:\n  - id: web\n    nodes: all\n    node_tasks:\n      - file: {permissions_mode: '0644', path: /tmp/a, content: a}\n      - greeting: {}\n      - role: backup\n",
		"roles/backup/main.yml":                                 "node_tasks:\n  - legacy_backup: {}\n  - file: {permissions_mode: '0644', path: /tmp/b, content: b}\n",
		"external_modules/greeting/module.star":                 "def run_node_task(inputs):\n    return None\n",
		"external_modules/greeting/module_description.yml":      description("greeting"),
		"external_modules/legacy_backup/module_executable":      "#!/usr/bin/env python3\n",
		"external_modules/legacy_backup/module_description.yml": description("legacy_backup"),
		"external_modules/unused/module.star":                   "def run_node_task(inputs):\n    return None\n",
		"external_modules/unused/module_description.yml":        description("unused"),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0755); err != nil {
			t.Fatal(err)
		}
	}
	human, err := captureStdout(t, "module-usage", "deploy")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Core modules (built into MMX)\n  file ",
		"playbooks/deploy.yml:5, roles/backup/main.yml:3",
		"The project's own modules\n  greeting ",
		"external_modules/greeting/   Starlark",
		"external_modules/legacy_backup/   executable (Python)",
		"MMX cannot check the executable module's dryrun",
		"no node task calls: unused",
	} {
		if !strings.Contains(human, want) {
			t.Fatalf("missing %q in\n%s", want, human)
		}
	}
	out, err := captureStdout(t, "module-usage", "--module", "legacy_backup", "--json")
	var usage struct {
		Modules []struct {
			Name, Kind         string
			DryrunCheckedByMMX bool `json:"dryrun_checked_by_mmx"`
			Calls              []struct{ File string }
		}
	}
	if err != nil || json.Unmarshal([]byte(out), &usage) != nil || len(usage.Modules) != 1 || usage.Modules[0].Kind != "project_executable" ||
		usage.Modules[0].DryrunCheckedByMMX || usage.Modules[0].Calls[0].File != "roles/backup/main.yml" {
		t.Fatal(out, err)
	}
}

func TestWriteModuleUsageWrapsLongCallListsAndDeduplicatesCaveat(t *testing.T) {
	t.Parallel()
	usage := config.ModuleUsage{
		Modules: []config.UsedModule{
			{
				Name: "file",
				Kind: modules.KindCore,
				Calls: []config.Location{
					{File: "playbooks/deploy.yml", Line: 5},
					{File: "roles/backup/main.yml", Line: 12},
					{File: "roles/database/main.yml", Line: 24},
					{File: "roles/web_server/main.yml", Line: 38},
					{File: "roles/worker_pool/main.yml", Line: 49},
				},
			},
			{
				Name:        "exec_one",
				Kind:        modules.KindProjectExecutable,
				Directory:   "external_modules/exec_one/",
				Interpreter: "Python",
				Calls:       []config.Location{{File: "playbooks/a.yml", Line: 1}},
			},
			{
				Name:        "exec_two",
				Kind:        modules.KindProjectExecutable,
				Directory:   "external_modules/exec_two/",
				Interpreter: "Bash",
				Calls:       []config.Location{{File: "playbooks/b.yml", Line: 2}},
			},
		},
	}
	var plain strings.Builder
	if err := writeModuleUsage(&plain, usage, style{}); err != nil {
		t.Fatal(err)
	}
	text := plain.String()
	// Long call-site list wraps onto indented continuation lines.
	if !strings.Contains(text, "  file   playbooks/deploy.yml:5, roles/backup/main.yml:12,\n         roles/database/main.yml:24, roles/web_server/main.yml:38,\n         roles/worker_pool/main.yml:49\n") {
		t.Fatalf("unexpected wrapped call list:\n%s", text)
	}
	// Two unchecked executable modules share a single footnote instead of repeating 3-line caveats.
	if count := strings.Count(text, "MMX cannot check the executable module's dryrun"); count != 1 {
		t.Fatalf("expected 1 footnote, got %d in\n%s", count, text)
	}
	if !strings.Contains(text, "executable (Python) *") || !strings.Contains(text, "executable (Bash) *") {
		t.Fatalf("missing footnote markers in\n%s", text)
	}

	var colored strings.Builder
	if err := writeModuleUsage(&colored, usage, style{color: true}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(colored.String(), "\x1b[1mCore modules (built into MMX)\x1b[0m\n") || !strings.Contains(colored.String(), "\x1b[1mThe project's own modules\x1b[0m\n") {
		t.Fatalf("missing bold TTY headings in\n%q", colored.String())
	}
}

// captureStdout runs one mmx command and returns what it printed.
func captureStdout(t *testing.T, args ...string) (string, error) {
	t.Helper()
	stdout, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stdout
	os.Stdout = stdout
	code, err := run(context.Background(), args)
	os.Stdout = saved
	stdout.Close()
	b, _ := os.ReadFile(stdout.Name())
	if err == nil && code != 0 {
		err = fmt.Errorf("exit code %d", code)
	}
	return string(b), err
}
