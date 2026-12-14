package main

import (
	"bytes"
	"strings"
	"testing"

	"mmx/internal/controller"
	"mmx/internal/protocol"
)

func recapText(t *testing.T, r *controller.Run, mode string) string {
	t.Helper()
	var out bytes.Buffer
	writeRecap(&out, r, mode == "summary", false, style{})
	return out.String()
}

func done(task, status, change string) protocol.Result {
	return protocol.Result{Task: task, Status: status, Change: change}
}

func TestRecapCountsChangedUnchangedSkippedAndFailedWithoutDoubleCountingWrappers(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		dryrun  bool
		results []protocol.Result
		want    []string
	}{
		"a dryrun": {true, []protocol.Result{
			done("install_nginx", "succeeded", "would_change"), done("write_site_file", "succeeded", "would_change"), done("enable_nginx", "succeeded", "would_change"),
			done("check_config", "not_checked", "unknown"), done("check_home_page", "not_checked", "unknown"),
			done("a", "succeeded", "unchanged"), done("b", "succeeded", "unchanged"), done("c", "succeeded", "unchanged"), done("d", "succeeded", "unchanged"), done("e", "succeeded", "unchanged"),
		}, []string{
			"  web01   succeeded   3 would change   2 not checked yet   5 unchanged   0 failed\n",
			"Note: \"not checked yet\" tasks usually check what earlier node tasks install or create; mmx run checks them for real.",
		}},
		"a run": {false, []protocol.Result{
			done("install_nginx", "succeeded", "changed"), done("write_site_file", "succeeded", "changed"), done("a", "succeeded", "unchanged"),
		}, []string{
			"  web01   succeeded   2 changed   1 unchanged   0 failed\n",
		}},
		"one not checked in one loop item": {true, []protocol.Result{
			{Task: "write_sites", Status: "succeeded", Change: "unknown", Items: []protocol.Result{done("", "succeeded", "unchanged"), done("", "not_checked", "unknown")}},
		}, []string{
			"  web01   succeeded   1 not checked yet   0 failed\n",
		}},
		"nothing to change": {false, []protocol.Result{done("a", "succeeded", "unchanged")}, []string{
			"  web01   succeeded   1 unchanged   0 failed\n",
		}},
		"shell task without dryrun command and false when": {true, []protocol.Result{
			done("migrate", "skipped", "unknown"), done("only_on_staging", "skipped", "unchanged"),
		}, []string{
			"  web01   succeeded   1 may change   1 skipped   0 failed\n",
		}},
		"a failure": {false, []protocol.Result{done("install_nginx", "succeeded", "changed"), done("reload_nginx", "failed", "unchanged")}, []string{
			"  web01   failed   1 changed   1 failed\n",
		}},
		"only a failure": {false, []protocol.Result{done("reload_nginx", "blocked", "unchanged")}, []string{
			"  web01   failed   1 failed\n",
		}},
		"a node task block does not double count wrapper": {false, []protocol.Result{
			done("shop_site/changes/write_site_file", "succeeded", "changed"), done("shop_site/activate/reload_nginx", "succeeded", "changed"), done("shop_site", "succeeded", "changed"),
		}, []string{
			"  web01   succeeded   2 changed   0 failed\n",
		}},
		"a loop task does not double count parent wrapper": {false, []protocol.Result{
			done("use_programs[0]", "succeeded", "changed"), done("use_programs[1]", "succeeded", "changed"), done("use_programs[2]", "succeeded", "changed"), done("use_programs", "succeeded", "changed"),
		}, []string{
			"  web01   succeeded   3 changed   0 failed\n",
		}},
	} {
		t.Run(name, func(t *testing.T) {
			status := "succeeded"
			for _, result := range tc.results {
				if protocol.Failure(result.Status) {
					status = "failed"
				}
			}
			r := &controller.Run{ID: "x", Dryrun: tc.dryrun, Entries: []controller.Entry{{Node: "web01", FleetStage: "set_up_nginx", NodeJobAttempt: 1,
				Response: protocol.Response{Status: status, Results: tc.results}}}}
			got := recapText(t, r, "nodes")
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Fatalf("missing %q in:\n%s", want, got)
				}
			}
		})
	}
}

// A server's recap row adds up its fleet stages, and names a fleet stage that
// failed or did not finish outside its node tasks, such as a server MMX
// could not reach.
func TestRecapCountsEachServerAcrossFleetStages(t *testing.T) {
	t.Parallel()
	r := &controller.Run{ID: "x", Entries: []controller.Entry{
		{Node: "web01", FleetStage: "base", NodeJobAttempt: 1, Response: protocol.Response{Status: "succeeded", Results: []protocol.Result{done("install_nginx", "succeeded", "changed")}}},
		{Node: "web01", FleetStage: "site", NodeJobAttempt: 1, Response: protocol.Response{Status: "succeeded", Results: []protocol.Result{done("write_site_file", "succeeded", "changed"), done("a", "succeeded", "unchanged")}}},
		{Node: "web02", FleetStage: "base", Response: protocol.Response{Status: "failed", Error: "SSH 203.0.113.12: connection refused"}},
		{Node: "web03", FleetStage: "base", Response: protocol.Response{Status: "unknown"}},
	}}
	got := recapText(t, r, "nodes")
	for _, want := range []string{
		"  web01   succeeded     2 changed   1 unchanged   0 failed\n",
		"  web02   failed        1 failed (fleet stage base)\n",
		"  web03   unconfirmed   1 not finished (fleet stage base)   0 failed\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
}

// With grouped output, servers whose recap rows match share one row.
func TestGroupedOutputSharesOneRecapRowAmongMatchingServers(t *testing.T) {
	t.Parallel()
	entry := func(node, change string) controller.Entry {
		return controller.Entry{Node: node, FleetStage: "site", NodeJobAttempt: 1, Response: protocol.Response{Status: "succeeded", Results: []protocol.Result{done("write_site_file", "succeeded", change)}}}
	}
	r := &controller.Run{ID: "x", Entries: []controller.Entry{entry("web01", "changed"), entry("web02", "unchanged"), entry("web03", "changed")}}
	got := recapText(t, r, "summary")
	for _, want := range []string{
		"2 nodes [web01, web03]   succeeded   1 changed   0 failed",
		"1 node [web02]           succeeded   1 unchanged   0 failed",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("summary missing %q in:\n%s", want, got)
		}
	}
	got = recapText(t, r, "nodes")
	for _, want := range []string{
		"  web01   succeeded   1 changed   0 failed\n",
		"  web02   succeeded   1 unchanged   0 failed\n",
		"  web03   succeeded   1 changed   0 failed\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("nodes missing %q in:\n%s", want, got)
		}
	}
}

func TestFleetStageSummaryDistinguishesPendingFromStopped(t *testing.T) {
	t.Parallel()
	r := &controller.Run{Status: "running", Entries: []controller.Entry{
		{Node: "web01", FleetStage: "prepare", NodeJobAttempt: 1, Response: protocol.Response{Status: "succeeded"}},
		{Node: "web01", FleetStage: "deploy", JobID: "j1", Response: protocol.Response{Status: "running"}},
		{Node: "web01", FleetStage: "verify", Response: protocol.Response{Status: "pending"}},
		{Node: "web01", FleetStage: "cleanup", Response: protocol.Response{Status: ""}},
	}}
	got := formatFleetStageSummary(r, nil)
	if !strings.Contains(got, "2 not started") || strings.Contains(got, "stopped") {
		t.Fatalf("pending stages misreported as stopped: %q", got)
	}
}
