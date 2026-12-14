package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mmx/internal/config"
)

// mmx nodes shows the inventory, groups, and each fleet stage's selection after the
// limit, and rejects a limit the same way run does.
func TestNodesShowsTheLimitedSelection(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	write := func(name, content string) {
		writeCLIProject(t, dir, name, content)
	}
	write("inventories/example.yml", "nodes:\n  web01: {address: web01.example.net, ssh_user: deploy}\n  web02: {address: web02.example.net}\n  db01: {address: db01.example.net}\ngroups:\n  web: {nodes: [web02, web01]}\n  canary: {nodes: [web01]}\n  db: {nodes: [db01]}\n")
	write("mmx_project_settings.yml", "project_name: test\ndefault_inventory: example\nfleet_stages:\n- {id: deploy_app, nodes: web, node_tasks: [{show: hi}]}\n- {id: backup_database, nodes: db, node_tasks: [{show: hi}]}\n")
	nodes := func(args ...string) (string, int, error) {
		t.Helper()
		stdout, err := os.CreateTemp(dir, "stdout")
		if err != nil {
			t.Fatal(err)
		}
		saved := os.Stdout
		os.Stdout = stdout
		code, err := run(context.Background(), append([]string{"nodes", "example"}, args...))
		os.Stdout = saved
		stdout.Close()
		b, _ := os.ReadFile(stdout.Name())
		return string(b), code, err
	}
	out, code, err := nodes("--limit", "canary")
	if code != 0 || err != nil {
		t.Fatal(code, err)
	}
	for _, want := range []string{"Playbook: example   Inventory: example (inventories/example.yml, 3 nodes)\nLimit: canary", "web01   web01.example.net   deploy   canary, web", "web02   web02.example.net   -", "canary   web01", "Fleet stages (limit applied)", "deploy_app        web   → web01", "backup_database   db    → none; left out by the limit"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in\n%s", want, out)
		}
	}
	if out, _, _ := nodes("--output", "summary"); !strings.Contains(out, "web      2 nodes") || !strings.Contains(out, "deploy_app        web   → 2 nodes") || strings.Contains(out, "web01.example.net") {
		t.Fatal(out)
	}
	write("mmx_project_settings.yml", "project_name: test\ndefault_inventory: example\nfleet_stages:\n- {id: backup_database, nodes: db, node_tasks: [{show: hi}]}\n- {id: deploy_app, nodes: web, requires: {all_nodes: [backup_database]}, node_tasks: [{show: hi}]}\n")
	if _, code, err := nodes("--limit", "canary"); code != 4 || err == nil || !strings.Contains(err.Error(), "excludes fleet stage backup_database, which fleet stage deploy_app requires") {
		t.Fatal(code, err)
	}
}

func TestShowNodesSeparatesSectionWidthsAndStylesTTY(t *testing.T) {
	t.Parallel()
	view := nodesView{
		Playbook:      "site",
		Inventory:     "example",
		InventoryFile: "inventories/example.yml",
		Limit:         []string{"web01"},
		Nodes: []nodeRow{
			{Name: "web01", Address: "192.0.2.10", User: "deploy", Groups: []string{"web"}},
		},
		Groups: map[string][]string{"web": {"web01"}},
		FleetStages: []fleetStageRow{
			{FleetStage: "configure_very_long_fleet_stage_name_that_should_not_widen_nodes", Selection: "web", Nodes: []string{"web01"}},
			{FleetStage: "backup_database", Selection: "db", LeftOut: []string{"db01"}},
		},
	}
	var out bytes.Buffer
	if _, err := showNodes(&out, view, "nodes", false, style{color: true}); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{
		"\n\x1b[1mNodes\x1b[0m\n  web01   192.0.2.10   deploy   web\n",
		"\n\x1b[1mGroups\x1b[0m\n  web   web01\n",
		"\n\x1b[1mFleet stages (limit applied)\x1b[0m\n",
		"\x1b[2m  backup_database                                                    db    → none; left out by the limit\x1b[0m\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in\n%q", want, got)
		}
	}
}

// explain names the group and the --var option that supplied a value; it needs a
// value for every command-line variable, while validate and nodes do not.
func TestExplainShowsGroupAndCommandLineOrigins(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	write := func(name, content string) {
		writeCLIProject(t, dir, name, content)
	}
	write("inventories/example.yml", "nodes:\n  web01: {address: web01.example.net}\ngroups:\n  web: {nodes: [web01], vars: {port: 8080}}\n")
	write("mmx_project_settings.yml", "project_name: test\ndefault_inventory: example\ncommand_line_vars:\n  release: {type: string}\nfleet_stages:\n- {id: deploy, nodes: web, node_tasks: [{show: '{{ .vars.release }}:{{ .vars.port }}'}]}\n")
	command := func(args ...string) (string, int, error) {
		t.Helper()
		stdout, err := os.CreateTemp(dir, "stdout")
		if err != nil {
			t.Fatal(err)
		}
		saved := os.Stdout
		os.Stdout = stdout
		code, err := run(context.Background(), append([]string{args[0], "example"}, args[1:]...))
		os.Stdout = saved
		stdout.Close()
		b, _ := os.ReadFile(stdout.Name())
		return string(b), code, err
	}
	for _, name := range []string{"validate", "nodes"} {
		if _, code, err := command(name); code != 0 || err != nil {
			t.Fatal(name, code, err)
		}
	}
	if _, code, err := command("explain"); code != 4 || err == nil || !strings.Contains(err.Error(), "set release with --var NAME=VALUE") {
		t.Fatal(code, err)
	}
	out, code, err := command("explain", "--var", "release=1.4.3")
	if code != 0 || err != nil {
		t.Fatal(code, err)
	}
	for _, want := range []string{"Command-line variable release = 1.4.3\n  from --var release", "show = 1.4.3:8080", "value from inventories/example.yml:4:38 (groups.web.vars.port)", "value from --var release"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in\n%s", want, out)
		}
	}
	if _, code, err := command("explain", "--var", "version=1"); code != 4 || err == nil || !strings.Contains(err.Error(), "version is not declared in command_line_vars (declared: release)") {
		t.Fatal(code, err)
	}
}

// The JSON of validate and explain carries schema_version, as every JSON
// result of mmx does. Explain's is 2 since it lists save_on_controller_machine.
func TestValidateAndExplainJSONCarryTheSchemaVersion(t *testing.T) {
	initializedProject(t)
	for args, version := range map[string]int{"validate --json": 1, "validate example --json": 1, "explain example --json": 2} {
		out, code, err := captureCommand(t, strings.Fields(args)...)
		var view struct {
			SchemaVersion int `json:"schema_version"`
		}
		if code != 0 || err != nil || json.Unmarshal([]byte(out), &view) != nil || view.SchemaVersion != version {
			t.Fatal(args, code, err, out)
		}
	}
}

// explain lists what each fleet stage writes on the controller machine: for
// each save_on_controller_machine entry, its output or template, the file of
// each node, and the permissions mode. A path that reads a value known only
// during the run names no file.
func TestExplainListsTheFilesAFleetStageWritesOnTheControllerMachine(t *testing.T) {
	t.Setenv("MMX_RUNNER_DIR", t.TempDir())
	dir := t.TempDir()
	t.Chdir(dir)
	elsewhere := filepath.Join(dir, "elsewhere", "summary.txt")
	writeCLIProject(t, dir, "inventories/example.yml", "nodes:\n  web01: {address: web01.example.net}\n  db01: {address: db01.example.net}\n")
	writeCLIProject(t, dir, "files/summary.tmpl", "{{ range $node, $outputs := .outputs.collect }}{{ $node }}\n{{ end }}")
	writeCLIProject(t, dir, "mmx_project_settings.yml", `project_name: test
default_inventory: example
fleet_stages:
- id: collect
  nodes: all
  outputs: {report: hello}
  save_on_controller_machine:
  - {output: report, path: 'server_details/{{ .node.name }}.txt', permissions_mode: '0644'}
  - {template: files/summary.tmpl, path: '`+elsewhere+`', permissions_mode: '0600'}
- id: where
  nodes: web01
  outputs: {directory: reports}
- id: follow
  nodes: web01
  outputs: {report: hello}
  save_on_controller_machine:
  - {output: report, path: '{{ .outputs.where.web01.directory }}/{{ .node.name }}.txt', permissions_mode: '0644'}
`)
	out, code, err := captureCommand(t, "explain", "example", "--json")
	var view config.Inspection
	if code != 0 || err != nil || json.Unmarshal([]byte(out), &view) != nil || len(view.FleetStages) != 3 {
		t.Fatal(code, err, out)
	}
	collect, where, follow := view.FleetStages[0].SaveOnControllerMachine, view.FleetStages[1].SaveOnControllerMachine, view.FleetStages[2].SaveOnControllerMachine
	if len(collect) != 2 || len(where) != 0 || len(follow) != 1 {
		t.Fatal(out)
	}
	perNode := collect[0]
	files := map[string]string{}
	for _, file := range perNode.Files {
		files[file.Node] = file.File
	}
	if perNode.Output != "report" || perNode.PermissionsMode != "0644" || perNode.FilesResolvedDuringRun || len(files) != 2 ||
		!filepath.IsAbs(files["web01"]) || !strings.HasSuffix(files["web01"], "/server_details/web01.txt") || !strings.HasSuffix(files["db01"], "/server_details/db01.txt") {
		t.Fatalf("%+v", perNode)
	}
	summary := collect[1]
	if summary.Template != "files/summary.tmpl" || !strings.HasSuffix(summary.TemplateFile, "/files/summary.tmpl") || !filepath.IsAbs(summary.TemplateFile) ||
		summary.PermissionsMode != "0600" || len(summary.Files) != 1 || summary.Files[0] != (config.ExplainedSavedFile{File: elsewhere}) {
		t.Fatalf("%+v", summary)
	}
	if follow[0].Path != "{{ .outputs.where.web01.directory }}/{{ .node.name }}.txt" || !follow[0].FilesResolvedDuringRun || len(follow[0].Files) != 0 {
		t.Fatalf("%+v", follow[0])
	}
	human, code, err := captureCommand(t, "explain", "example")
	if code != 0 || err != nil {
		t.Fatal(code, err)
	}
	for _, want := range []string{
		"save_on_controller_machine[0]: writes on the controller machine from the output report, permissions_mode 0644",
		"web01: " + files["web01"],
		"save_on_controller_machine[1]: writes on the controller machine from the template files/summary.tmpl (" + summary.TemplateFile + "), permissions_mode 0600",
		"    " + elsewhere + "\n",
		`files resolved during the run, from the path "{{ .outputs.where.web01.directory }}/{{ .node.name }}.txt"`,
	} {
		if !strings.Contains(human, want) {
			t.Fatalf("missing %q in\n%s", want, human)
		}
	}
}

// explain shows what MMX derives for each node from a task's arguments,
// beside the arguments as written: a template rendered with the values the
// controller machine knows for the node, or why it is not, and ufw rules with
// one rule for each node of a from_inventory_group. The node's name is known,
// so an argument that reads it is resolved.
func TestExplainRendersTemplatesAndInventoryGroupRulesForEachNode(t *testing.T) {
	t.Setenv("MMX_RUNNER_DIR", t.TempDir())
	dir := t.TempDir()
	t.Chdir(dir)
	writeCLIProject(t, dir, "inventories/example.yml", "nodes:\n  web01: {address: web01.example.net, vars: {wireguard_address: 10.8.0.10}}\n  db01: {address: db01.example.net, vars: {wireguard_address: 10.8.0.20, checks: [a.conf, b.conf]}}\ngroups:\n  web: {nodes: [web01]}\n")
	writeCLIProject(t, dir, "files/peers.tmpl", "{{ range $name := .inventory.groups.web }}[Peer] # {{ $name }}\n{{ end }}host={{ .node.name }}\n")
	writeCLIProject(t, dir, "files/facts.tmpl", "os={{ .node.distribution.id }}\n")
	writeCLIProject(t, dir, "files/token.tmpl", "token={{ .secrets.api_token }}\n")
	writeCLIProject(t, dir, "files/checks/a.conf", "check=a host={{ .node.name }}\n")
	writeCLIProject(t, dir, "files/checks/b.conf", "check=b host={{ .node.name }}\n")
	writeCLIProject(t, dir, "mmx_project_settings.yml", `project_name: test
default_inventory: example
fleet_stages:
- id: database
  nodes: db01
  node_tasks:
  - id: firewall
    ufw:
      default_incoming: deny
      incoming_rules_not_listed: remove
      incoming_rules:
      - {action: allow, port: 22, protocol: tcp}
      - {action: allow, port: 5432, protocol: tcp, from_inventory_group: {group: web, address_var: wireguard_address}}
  - id: peers
    file: {path: '/etc/peers-{{ .node.name }}.conf', template: files/peers.tmpl, owner: root, group: root, permissions_mode: '0644'}
  - id: facts
    file: {path: /etc/facts.conf, template: files/facts.tmpl, owner: root, group: root, permissions_mode: '0644'}
  - id: token
    file: {path: /etc/token, template: files/token.tmpl, owner: root, group: root, permissions_mode: '0600'}
  - id: checks
    loop: "{{ .vars.checks }}"
    as: check
    file: {path: '/etc/checks/{{ .check }}', template: 'files/checks/{{ .check }}', owner: root, group: root, permissions_mode: '0644'}
`)
	out, code, err := captureCommand(t, "explain", "example", "--json")
	var view config.Inspection
	if code != 0 || err != nil || json.Unmarshal([]byte(out), &view) != nil {
		t.Fatal(code, err, out)
	}
	tasks := map[string]config.ExplainedTask{}
	for _, task := range view.FleetStages[0].NodeTasks {
		tasks[task.Path] = task
	}
	firewall := tasks["database/firewall"]
	if len(firewall.ExpandedInventoryGroupRules) != 1 || firewall.ExpandedInventoryGroupRules[0].Field != "ufw.incoming_rules" ||
		fmt.Sprint(firewall.ExpandedInventoryGroupRules[0].Rules) != "[map[action:allow port:22 protocol:tcp] map[action:allow from:10.8.0.10 port:5432 protocol:tcp]]" {
		t.Fatalf("%+v", firewall.ExpandedInventoryGroupRules)
	}
	for _, arg := range firewall.Arguments {
		if arg.Field == "ufw.incoming_rules" && !strings.Contains(fmt.Sprint(arg.Value), "from_inventory_group") {
			t.Fatalf("the argument keeps the rules as written: %+v", arg)
		}
	}
	peers := tasks["database/peers"]
	if len(peers.RenderedTemplates) != 1 || peers.RenderedTemplates[0].Field != "file.template" || peers.RenderedTemplates[0].Text == nil ||
		*peers.RenderedTemplates[0].Text != "[Peer] # web01\nhost=db01\n" {
		t.Fatalf("%+v", peers.RenderedTemplates)
	}
	for _, arg := range peers.Arguments {
		if arg.Field == "file.path" && (arg.Status != "resolved" || arg.Value != "/etc/peers-db01.conf") {
			t.Fatalf("%+v", arg)
		}
	}
	if facts := tasks["database/facts"].RenderedTemplates; len(facts) != 1 || facts[0].Text != nil ||
		facts[0].NotRenderedBecause != "the template reads .node.distribution.id, a fact that the node reports when MMX connects to it" {
		t.Fatalf("%+v", facts)
	}
	if token := tasks["database/token"].RenderedTemplates; len(token) != 1 || token[0].Text != nil || !strings.HasPrefix(token[0].NotRenderedBecause, "the template reads .secrets.api_token") {
		t.Fatalf("%+v", token)
	}
	if checkA := tasks["database/checks[0]"].RenderedTemplates; len(checkA) != 1 || checkA[0].Text == nil || *checkA[0].Text != "check=a host=db01\n" {
		t.Fatalf("%+v", checkA)
	}
	if checkB := tasks["database/checks[1]"].RenderedTemplates; len(checkB) != 1 || checkB[0].Text == nil || *checkB[0].Text != "check=b host=db01\n" {
		t.Fatalf("%+v", checkB)
	}
	human, code, err := captureCommand(t, "explain", "example")
	if code != 0 || err != nil {
		t.Fatal(code, err)
	}
	for _, want := range []string{
		"    file.template, rendered for db01:\n      [Peer] # web01\n      host=db01\n",
		"    ufw.incoming_rules for db01, with one rule for each node of each from_inventory_group:\n      {\"action\":\"allow\",\"port\":\"22\",\"protocol\":\"tcp\"}\n      {\"action\":\"allow\",\"port\":\"5432\",\"protocol\":\"tcp\",\"from\":\"10.8.0.10\"}\n",
		"    file.template, not rendered by mmx explain: the template reads .node.distribution.id, a fact that the node reports when MMX connects to it\n",
	} {
		if !strings.Contains(human, want) {
			t.Fatalf("missing %q in\n%s", want, human)
		}
	}
}

// explain labels a node task whose module is not core with the module's kind,
// and its JSON names the module_kind of every node task that calls a module.
func TestExplainShowsTheModuleKind(t *testing.T) {
	t.Setenv("MMX_RUNNER_DIR", t.TempDir())
	dir := t.TempDir()
	t.Chdir(dir)
	description := "summary: Says hello.\nexamples: [{description: x, config: 'greeting: {}'}]\n"
	writeCLIProject(t, dir, "inventories/example.yml", "nodes:\n  web01: {address: web01.example.net}\n")
	writeCLIProject(t, dir, "external_modules/greeting/module.star", "def run_node_task(inputs):\n    return None\n")
	writeCLIProject(t, dir, "external_modules/greeting/module_description.yml", description)
	writeCLIProject(t, dir, "external_modules/compiled/module_description.yml", strings.ReplaceAll(description, "greeting", "compiled"))
	for _, architecture := range []string{"amd64", "arm64"} {
		executable := "external_modules/compiled/module_executable_linux_" + architecture
		writeCLIProject(t, dir, executable, "#!/bin/sh\n")
		if err := os.Chmod(filepath.Join(dir, executable), 0755); err != nil {
			t.Fatal(err)
		}
	}
	writeCLIProject(t, dir, "mmx_project_settings.yml", "project_name: test\ndefault_inventory: example\nfleet_stages:\n- {id: deploy, nodes: all, node_tasks: [{id: hello, greeting: {}}, {id: built, compiled: {}}, {id: motd, file: {path: /etc/motd, content: hi, owner: root, group: root, permissions_mode: '0644'}}]}\n")
	human, code, err := captureCommand(t, "explain", "example")
	if code != 0 || err != nil {
		t.Fatal(code, err)
	}
	for _, want := range []string{"web01 / deploy/hello: greeting (project's own, Starlark) (ready)", "web01 / deploy/built: compiled (project's own, executable) (ready)", "web01 / deploy/motd: file (ready)"} {
		if !strings.Contains(human, want) {
			t.Fatalf("missing %q in\n%s", want, human)
		}
	}
	out, code, err := captureCommand(t, "explain", "example", "--json")
	var view config.Inspection
	if code != 0 || err != nil || json.Unmarshal([]byte(out), &view) != nil {
		t.Fatal(code, err, out)
	}
	kinds := map[string]string{}
	for _, task := range view.FleetStages[0].NodeTasks {
		kinds[task.Action] = task.ModuleKind
	}
	if kinds["greeting"] != "project_starlark" || kinds["compiled"] != "project_executable" || kinds["file"] != "core" {
		t.Fatalf("module kinds %v in\n%s", kinds, out)
	}
}

func TestHumanExplainShowsAllOriginsAndDeferredReferences(t *testing.T) {
	t.Parallel()
	source := config.Location{File: "role.yml", Line: 10, Column: 3, Field: "file.content"}
	view := config.Inspection{Project: "example", FleetStages: []config.ExplainedFleetStage{{Path: "configure", Nodes: []string{"app"}, NodeTasks: []config.ExplainedTask{
		{Path: "config", Node: "app", Action: "file", Status: "ready", Source: source, Arguments: []config.Argument{
			{Field: "file.content", Value: "resolved", Source: source, Origins: []config.Location{{File: "project.yml", Line: 4, Column: 7, Field: "vars.port"}, {File: "inventories/example.yml", Line: 6, Column: 7, Field: "vars.greeting"}}},
			{Field: "file.token", Status: "secret", Secrets: []string{"api_token"}, Source: source},
			{Field: "show", Status: "runtime", Reference: "{{ .node_tasks.check.stdout }}", Source: source},
			{Field: "ufw.rules", Value: map[string]any{"port": 443, "action": "allow"}, Source: source},
			{Field: "file.multiline", Value: "line1\nline2", Source: source},
		}},
		{Path: "reload", Node: "app", Action: "systemd_service", Status: "ready", Source: source},
	}}}}
	var out bytes.Buffer
	if err := explain(&out, view); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{
		"role.yml:10:3",
		"project.yml:4:7",
		"inventories/example.yml:6:7",
		"file.content = resolved\n",
		"file.token = secret: api_token\n",
		"show = runtime (not evaluated)\n",
		"reference {{ .node_tasks.check.stdout }}\n",
		`ufw.rules = {"action":"allow","port":443}` + "\n",
		`file.multiline = "line1\nline2"` + "\n",
		"\n\n  app / reload: systemd_service (ready)\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in\n%s", want, got)
		}
	}
	// Plain scalars and sentinels must not be JSON-quoted.
	for _, forbidden := range []string{`"secret: api_token"`, `"runtime (not evaluated)"`, `file.content = "resolved"`} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("unexpected quoted scalar %q in\n%s", forbidden, got)
		}
	}

	// TTY mode styles stage/task names bold, nodes cyan, and provenance dim.
	var styled bytes.Buffer
	if err := explain(&styled, view, style{color: true}); err != nil {
		t.Fatal(err)
	}
	colored := styled.String()
	for _, want := range []string{
		"\x1b[1mProject example\x1b[0m\n",
		"\n\x1b[1mconfigure\x1b[0m → \x1b[36mapp\x1b[0m\n",
		"  \x1b[36mapp\x1b[0m / \x1b[1mconfig\x1b[0m: file \x1b[2m(ready)\x1b[0m\n",
		"    \x1b[2mat role.yml:10:3 (file.content)\x1b[0m\n",
		"      \x1b[2mfrom role.yml:10:3 (file.content)\x1b[0m\n",
		"    file.token = \x1b[33msecret: api_token\x1b[0m\n",
		"    show = \x1b[2mruntime (not evaluated)\x1b[0m\n",
	} {
		if !strings.Contains(colored, want) {
			t.Fatalf("missing TTY sequence %q in\n%q", want, colored)
		}
	}
}

func TestHumanExplainShowsTheFailureAllowance(t *testing.T) {
	t.Parallel()
	ten := 10
	view := config.Inspection{Project: "example", FleetStages: []config.ExplainedFleetStage{
		{Path: "patch", Nodes: make([]string, 500), FailedNodesAllowed: "2%", AllowedFailures: &ten},
		{Path: "later", Runtime: true, FailedNodesAllowed: "5"},
	}}
	var out bytes.Buffer
	if err := explain(&out, view); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"failed_nodes_allowed: 2% = 10 of 500 nodes", "failed_nodes_allowed: 5\n"} {
		if !strings.Contains(out.String(), want) {
			t.Fatal(want, out.String())
		}
	}
}

func TestExplainIncludesNestedStructArgumentsAndRedactsSecrets(t *testing.T) {
	t.Setenv("MMX_RUNNER_DIR", t.TempDir())
	dir := t.TempDir()
	t.Chdir(dir)
	writeCLIProject(t, dir, "inventories/example.yml", "nodes:\n  web01: {address: web01.example.net, vars: {check_dir: /srv/app}}\n")
	writeCLIProject(t, dir, "files/app.conf", "hello\n")
	writeCLIProject(t, dir, "mmx_project_settings.yml", `project_name: test
default_inventory: example
fleet_stages:
- id: configure
  nodes: all
  node_tasks:
  - id: checked_file
    file:
      path: /etc/app.conf
      source: files/app.conf
      permissions_mode: '0600'
      check_new_file:
        shell:
          script: check "$CANDIDATE" "$TOKEN"
          run_from_directory: '{{ .vars.check_dir }}'
          env:
            CANDIDATE: '{{ .new_file.path }}'
            TOKEN: '{{ .secrets.check_token }}'
  - id: filtered_file
    edit_file:
      path: /etc/existing.conf
      content_filter:
        shell:
          script: sed 's/a/b/'
          env:
            FILTER_SECRET: '{{ .secrets.filter_token }}'
      check_new_file:
        shell:
          script: test -s "$NEW_FILE"
          env:
            NEW_FILE: '{{ .new_file.path }}'
  - id: guarded_shell
    shell:
      script: echo run
      run_only_if_this_command_succeeds:
        script: test -f /tmp/needed
        true_exit_codes: [0, 2]
      skip_if_this_command_succeeds: test -f /tmp/done
  - id: guarded_reboot
    reboot:
      run_only_if_this_command_succeeds: test -f /var/run/reboot-required
      skip_if_this_command_succeeds:
        script: test -f /var/run/no-reboot
        false_exit_codes: [1, 3]
`)
	out, code, err := captureCommand(t, "explain", "example", "--json")
	var view config.Inspection
	if code != 0 || err != nil || json.Unmarshal([]byte(out), &view) != nil {
		t.Fatal(code, err, out)
	}
	byTask := map[string]map[string]config.Argument{}
	for _, task := range view.FleetStages[0].NodeTasks {
		if task.Status != "ready" {
			t.Fatalf("expected ready task %s, got %s", task.Path, task.Status)
		}
		args := map[string]config.Argument{}
		for _, arg := range task.Arguments {
			args[arg.Field] = arg
		}
		byTask[task.Path] = args
	}

	// file.check_new_file exposes its script and resolved/redacted env, without leaking internal asset fields.
	fileArgs := byTask["configure/checked_file"]
	if got := fileArgs["file.check_new_file.shell.script"]; got.Status != "literal" || got.Value != `check "$CANDIDATE" "$TOKEN"` {
		t.Fatalf("file check script: %+v", got)
	}
	if got := fileArgs["file.check_new_file.shell.run_from_directory"]; got.Status != "resolved" || got.Value != "/srv/app" {
		t.Fatalf("file check dir: %+v", got)
	}
	if got := fileArgs["file.check_new_file.shell.env.TOKEN"]; got.Status != "secret" || got.Value != nil || fmt.Sprint(got.Secrets) != "[check_token]" {
		t.Fatalf("file check secret env: %+v", got)
	}
	if got := fileArgs["file.check_new_file.shell.env.CANDIDATE"]; got.Status != "runtime" {
		t.Fatalf("file check runtime env: %+v", got)
	}
	if _, leaked := fileArgs["file.asset"]; leaked {
		t.Fatalf("internal non-YAML asset field leaked into explain: %+v", fileArgs["file.asset"])
	}

	// edit_file.content_filter and check_new_file expose scripts while keeping secrets redacted.
	editArgs := byTask["configure/filtered_file"]
	if got := editArgs["edit_file.content_filter.shell.script"]; got.Status != "literal" || got.Value != `sed 's/a/b/'` {
		t.Fatalf("edit_file filter script: %+v", got)
	}
	if got := editArgs["edit_file.content_filter.shell.env.FILTER_SECRET"]; got.Status != "secret" || got.Value != nil || fmt.Sprint(got.Secrets) != "[filter_token]" {
		t.Fatalf("edit_file filter secret: %+v", got)
	}
	if got := editArgs["edit_file.check_new_file.shell.script"]; got.Status != "literal" || got.Value != `test -s "$NEW_FILE"` {
		t.Fatalf("edit_file check script: %+v", got)
	}

	// shell guards expose both command guard structs.
	shellArgs := byTask["configure/guarded_shell"]
	if got := shellArgs["shell.run_only_if_this_command_succeeds.script"]; got.Status != "literal" || got.Value != "test -f /tmp/needed" {
		t.Fatalf("shell only-if guard: %+v", got)
	}
	if got := shellArgs["shell.run_only_if_this_command_succeeds.true_exit_codes"]; got.Status != "literal" || fmt.Sprint(got.Value) != "[0 2]" {
		t.Fatalf("shell only-if codes: %+v", got)
	}
	if got := shellArgs["shell.skip_if_this_command_succeeds.script"]; got.Status != "literal" || got.Value != "test -f /tmp/done" {
		t.Fatalf("shell skip-if guard: %+v", got)
	}

	// reboot guards expose both command guard structs so callers inspecting explain JSON see them.
	rebootArgs := byTask["configure/guarded_reboot"]
	if got := rebootArgs["reboot.run_only_if_this_command_succeeds.script"]; got.Status != "literal" || got.Value != "test -f /var/run/reboot-required" {
		t.Fatalf("reboot only-if guard: %+v", got)
	}
	if got := rebootArgs["reboot.skip_if_this_command_succeeds.script"]; got.Status != "literal" || got.Value != "test -f /var/run/no-reboot" {
		t.Fatalf("reboot skip-if guard: %+v", got)
	}
	if got := rebootArgs["reboot.skip_if_this_command_succeeds.false_exit_codes"]; got.Status != "literal" || fmt.Sprint(got.Value) != "[1 3]" {
		t.Fatalf("reboot skip-if codes: %+v", got)
	}
}

func TestExplainWholeValueCommandAndYAMLOnlyWrittenArguments(t *testing.T) {
	t.Setenv("MMX_RUNNER_DIR", t.TempDir())
	dir := t.TempDir()
	t.Chdir(dir)
	writeCLIProject(t, dir, "inventories/example.yml", `nodes:
  web01:
    address: web01.example.net
    vars:
      check:
        shell:
          script: 'check "$CANDIDATE" "$TOKEN"'
          env:
            CANDIDATE: '{{ .new_file.path }}'
            TOKEN: '{{ .secrets.check_token }}'
`)
	writeCLIProject(t, dir, "files/conf.d/a.conf", "a=1\n")
	writeCLIProject(t, dir, "files/eth0.tmpl", "auto eth0\niface eth0 inet dhcp\n")
	digest := strings.Repeat("a", 64)
	writeCLIProject(t, dir, "mmx_project_settings.yml", `project_name: test
default_inventory: example
fleet_stages:
- id: configure
  nodes: all
  node_tasks:
  - id: whole_check
    file:
      path: /etc/app.conf
      content: hello
      permissions_mode: '0600'
      check_new_file: '{{ .vars.check }}'
  - id: synced_dir
    directory:
      path: /etc/app/conf.d
      source: files/conf.d
  - id: net_file
    ifupdown_interfaces_file:
      path: /etc/network/interfaces.d/eth0
      template: files/eth0.tmpl
  - id: fetched
    download:
      url: https://example.com/app.gz
      sha256: `+digest+`
      decompress: gzip
      path: /usr/local/bin/app
      permissions_mode: '0755'
`)
	out, code, err := captureCommand(t, "explain", "example", "--json")
	var view config.Inspection
	if code != 0 || err != nil || json.Unmarshal([]byte(out), &view) != nil {
		t.Fatal(code, err, out)
	}
	byTask := map[string]map[string]config.Argument{}
	for _, task := range view.FleetStages[0].NodeTasks {
		args := map[string]config.Argument{}
		for _, arg := range task.Arguments {
			args[arg.Field] = arg
		}
		byTask[task.Path] = args
	}

	// Whole-value check_new_file merges resolved command arguments with dotted paths.
	wholeArgs := byTask["configure/whole_check"]
	if got := wholeArgs["file.check_new_file.shell.script"]; got.Status != "literal" || got.Value != `check "$CANDIDATE" "$TOKEN"` {
		t.Fatalf("whole-value check script: %+v", got)
	}
	if got := wholeArgs["file.check_new_file.shell.env.CANDIDATE"]; got.Status != "runtime" {
		t.Fatalf("whole-value check runtime env: %+v", got)
	}
	if got := wholeArgs["file.check_new_file.shell.env.TOKEN"]; got.Status != "secret" || got.Value != nil || fmt.Sprint(got.Secrets) != "[check_token]" {
		t.Fatalf("whole-value check secret env: %+v", got)
	}

	// Internal yaml:"-" fields (entries, template_text) must not leak into explain.
	if _, leaked := byTask["configure/synced_dir"]["directory.entries"]; leaked {
		t.Fatalf("internal directory.entries leaked into explain: %+v", byTask["configure/synced_dir"]["directory.entries"])
	}
	if _, leaked := byTask["configure/net_file"]["ifupdown_interfaces_file.template_text"]; leaked {
		t.Fatalf("internal template_text leaked into explain: %+v", byTask["configure/net_file"]["ifupdown_interfaces_file.template_text"])
	}

	// Authored download fields stored on File remain visible in explain.
	dlArgs := byTask["configure/fetched"]
	if got := dlArgs["download.url"]; got.Value != "https://example.com/app.gz" {
		t.Fatalf("download.url: %+v", got)
	}
	if got := dlArgs["download.sha256"]; got.Value != digest {
		t.Fatalf("download.sha256: %+v", got)
	}
	if got := dlArgs["download.decompress"]; got.Value != "gzip" {
		t.Fatalf("download.decompress: %+v", got)
	}
}

func TestExplainPackageAndRepositoryArguments(t *testing.T) {
	t.Setenv("MMX_RUNNER_DIR", t.TempDir())
	dir := t.TempDir()
	t.Chdir(dir)
	writeCLIProject(t, dir, "inventories/example.yml", "nodes:\n  web01:\n    address: web01.example.net\n")
	writeCLIProject(t, dir, "files/vendor.asc", "-----BEGIN PGP PUBLIC KEY BLOCK-----\ntest\n-----END PGP PUBLIC KEY BLOCK-----\n")
	writeCLIProject(t, dir, "mmx_project_settings.yml", `project_name: test
default_inventory: example
fleet_stages:
- id: packages
  nodes: all
  node_tasks:
  - id: purge_nginx
    apt_package:
      packages: [{name: nginx}]
      state: absent
      also_delete_its_config_files: true
  - id: remove_dnf
    dnf_package:
      packages: [{name: httpd}]
      state: absent
      also_remove_packages_only_it_needed: true
  - id: vendor_apt_repo
    apt_repository:
      name: vendor
      uris: ['https://packages.example.com/debian']
      suites: [trixie]
      components: [main]
      signing_key_source: files/vendor.asc
  - id: vendor_dnf_repo
    dnf_repository:
      name: vendor
      description: Vendor Packages
      baseurl: ['https://packages.example.com/rpm']
      signing_key_source: files/vendor.asc
`)
	out, code, err := captureCommand(t, "explain", "example", "--json")
	var view config.Inspection
	if code != 0 || err != nil || json.Unmarshal([]byte(out), &view) != nil {
		t.Fatal(code, err, out)
	}
	byTask := map[string]map[string]config.Argument{}
	for _, task := range view.FleetStages[0].NodeTasks {
		args := map[string]config.Argument{}
		for _, arg := range task.Arguments {
			args[arg.Field] = arg
		}
		byTask[task.Path] = args
	}

	aptArgs := byTask["packages/purge_nginx"]
	if got := aptArgs["apt_package.state"]; got.Value != "absent" {
		t.Fatalf("apt_package.state: %+v", got)
	}
	if got := aptArgs["apt_package.also_delete_its_config_files"]; got.Value != true {
		t.Fatalf("apt_package.also_delete_its_config_files: %+v", got)
	}
	if _, leaked := aptArgs["apt_package.manager"]; leaked {
		t.Fatalf("internal apt_package.manager leaked: %+v", aptArgs["apt_package.manager"])
	}

	dnfArgs := byTask["packages/remove_dnf"]
	if got := dnfArgs["dnf_package.state"]; got.Value != "absent" {
		t.Fatalf("dnf_package.state: %+v", got)
	}
	if got := dnfArgs["dnf_package.also_remove_packages_only_it_needed"]; got.Value != true {
		t.Fatalf("dnf_package.also_remove_packages_only_it_needed: %+v", got)
	}
	if _, leaked := dnfArgs["dnf_package.manager"]; leaked {
		t.Fatalf("internal dnf_package.manager leaked: %+v", dnfArgs["dnf_package.manager"])
	}

	aptRepoArgs := byTask["packages/vendor_apt_repo"]
	if got := aptRepoArgs["apt_repository.name"]; got.Value != "vendor" {
		t.Fatalf("apt_repository.name: %+v", got)
	}
	if got := aptRepoArgs["apt_repository.signing_key_source"]; got.Value != "files/vendor.asc" {
		t.Fatalf("apt_repository.signing_key_source: %+v", got)
	}
	for _, internal := range []string{"apt_repository.manager", "apt_repository.key", "apt_repository.variants"} {
		if _, leaked := aptRepoArgs[internal]; leaked {
			t.Fatalf("internal %s leaked: %+v", internal, aptRepoArgs[internal])
		}
	}

	dnfRepoArgs := byTask["packages/vendor_dnf_repo"]
	if got := dnfRepoArgs["dnf_repository.name"]; got.Value != "vendor" {
		t.Fatalf("dnf_repository.name: %+v", got)
	}
	if got := dnfRepoArgs["dnf_repository.description"]; got.Value != "Vendor Packages" {
		t.Fatalf("dnf_repository.description: %+v", got)
	}
	if _, leaked := dnfRepoArgs["dnf_repository.manager"]; leaked {
		t.Fatalf("internal dnf_repository.manager leaked: %+v", dnfRepoArgs["dnf_repository.manager"])
	}
}

func writeCLIProject(t *testing.T, root, name, content string) {
	t.Helper()
	if name == "mmx_project_settings.yml" {
		// These fixtures always start with project_name and default_inventory.
		lines := strings.SplitN(content, "\n", 3)
		writeCLIProject(t, root, "playbooks/example.yml", "\n\n"+lines[2])
		content = lines[0] + "\n" + lines[1] + "\n"
	}
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}
