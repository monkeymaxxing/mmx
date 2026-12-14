package main

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"mmx/internal/controller"
	"mmx/internal/protocol"
)

// serverSummary aggregates one node's outcomes across all of its fleet stages.
type serverSummary struct {
	status          string
	begun           bool
	changed         int
	mayChange       int
	notChecked      int
	unchanged       int
	skipped         int
	unfinished      int
	failed          int
	stageFailed     []string // fleet stages that failed outside a node task
	stageUnfinished []string // fleet stages that did not finish outside a node task
}

// add counts one fleet stage's node tasks on the server. A node task block,
// role call, or loop parent is counted through the node tasks inside it so
// no work is counted twice.
func (s *serverSummary) add(en controller.Entry) {
	status := en.Response.Status
	if en.NodeJobAttempt > 0 || en.JobID != "" || len(en.Response.Results) > 0 || protocol.Completed(status) {
		s.begun = true
	} else if !protocol.Failure(status) && !protocol.Uncertain(status) {
		status = "pending"
	}
	if s.status == "" || protocol.Rank(status) > protocol.Rank(s.status) {
		s.status = status
	}

	results := en.Response.Results
	taskFailed, taskUnfinished := false, false
	for _, result := range results {
		if wrapsOthers(result.Task, results) {
			continue
		}
		switch {
		case protocol.Failure(result.Status):
			s.failed++
			taskFailed = true
		case result.Status == "not_checked" || hasItemNotChecked(result.Items):
			s.notChecked++
		case !protocol.Completed(result.Status):
			s.unfinished++
			taskUnfinished = true
		case result.Change == "changed" || result.Change == "would_change":
			s.changed++
		case result.Change == "unknown":
			s.mayChange++
		case result.Status == "skipped":
			s.skipped++
		default:
			s.unchanged++
		}
	}
	// A fleet stage can fail or stop outside its node tasks, such as when
	// MMX cannot reach the server.
	switch {
	case protocol.Failure(en.Response.Status) && !taskFailed:
		s.failed++
		s.stageFailed = append(s.stageFailed, en.FleetStage)
	case !protocol.Completed(en.Response.Status) && !protocol.Failure(en.Response.Status) && !taskUnfinished:
		s.unfinished++
		s.stageUnfinished = append(s.stageUnfinished, en.FleetStage)
	}
}

func (s *serverSummary) state(r *controller.Run) string {
	switch {
	case s.status == "" || protocol.Completed(s.status):
		return "succeeded"
	case protocol.Unconfirmed(s.status):
		return "unconfirmed"
	case protocol.Uncertain(s.status):
		return "running"
	case protocol.Failure(s.status):
		return s.status // failed or blocked
	case protocol.Terminal(s.status) || s.begun && (protocol.Terminal(r.Status) || r.StopRequested):
		return "stopped"
	case !s.begun:
		return "not started"
	default:
		return "waiting"
	}
}

// wrapsOthers reports a node task block, role call, or loop parent: a result
// whose task path prefixes the flattened child results inside it.
func wrapsOthers(task string, results []protocol.Result) bool {
	if task == "" {
		return false
	}
	for _, other := range results {
		if strings.HasPrefix(other.Task, task+"/") || strings.HasPrefix(other.Task, task+"[") {
			return true
		}
	}
	return false
}

func hasItemNotChecked(items []protocol.Result) bool {
	for _, item := range items {
		if item.Status == "not_checked" || hasItemNotChecked(item.Items) {
			return true
		}
	}
	return false
}

type recapRow struct {
	label     string
	state     string
	summary   *serverSummary
	plainKey  string
	nodes     []string
	dryrun    bool
}

func (s *serverSummary) plainMetrics(dryrun bool) string {
	var parts []string
	changedLabel, mayLabel := "changed", "may have changed"
	if dryrun {
		changedLabel, mayLabel = "would change", "may change"
	}
	if s.changed > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", s.changed, changedLabel))
	}
	if s.mayChange > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", s.mayChange, mayLabel))
	}
	if s.notChecked > 0 {
		parts = append(parts, fmt.Sprintf("%d not checked yet", s.notChecked))
	}
	if s.unchanged > 0 {
		parts = append(parts, fmt.Sprintf("%d unchanged", s.unchanged))
	}
	if s.skipped > 0 {
		parts = append(parts, fmt.Sprintf("%d skipped", s.skipped))
	}
	if s.unfinished > 0 {
		part := fmt.Sprintf("%d not finished", s.unfinished)
		if len(s.stageUnfinished) > 0 {
			part += " (fleet stage " + strings.Join(s.stageUnfinished, ", ") + ")"
		}
		parts = append(parts, part)
	}
	failPart := fmt.Sprintf("%d failed", s.failed)
	if len(s.stageFailed) > 0 {
		failPart += " (fleet stage " + strings.Join(s.stageFailed, ", ") + ")"
	}
	parts = append(parts, failPart)
	return strings.Join(parts, "   ")
}

func (s *serverSummary) styledMetrics(dryrun bool, st style) string {
	var parts []string
	changedLabel, mayLabel := "changed", "may have changed"
	if dryrun {
		changedLabel, mayLabel = "would change", "may change"
	}
	if s.changed > 0 {
		parts = append(parts, st.changed(fmt.Sprintf("%d %s", s.changed, changedLabel)))
	}
	if s.mayChange > 0 {
		parts = append(parts, st.changed(fmt.Sprintf("%d %s", s.mayChange, mayLabel)))
	}
	if s.notChecked > 0 {
		parts = append(parts, st.dim(fmt.Sprintf("%d not checked yet", s.notChecked)))
	}
	if s.unchanged > 0 {
		parts = append(parts, st.dim(fmt.Sprintf("%d unchanged", s.unchanged)))
	}
	if s.skipped > 0 {
		parts = append(parts, st.dim(fmt.Sprintf("%d skipped", s.skipped)))
	}
	if s.unfinished > 0 {
		part := fmt.Sprintf("%d not finished", s.unfinished)
		if len(s.stageUnfinished) > 0 {
			part += " (fleet stage " + escapeControlCharacters(strings.Join(s.stageUnfinished, ", ")) + ")"
		}
		parts = append(parts, st.changed(part))
	}
	failPart := fmt.Sprintf("%d failed", s.failed)
	if len(s.stageFailed) > 0 {
		failPart += " (fleet stage " + escapeControlCharacters(strings.Join(s.stageFailed, ", ")) + ")"
	}
	if s.failed > 0 {
		parts = append(parts, st.failed(failPart))
	} else {
		parts = append(parts, st.dim(failPart))
	}
	return strings.Join(parts, "   ")
}

func styleState(state string, st style) string {
	switch state {
	case "succeeded":
		return st.ok(state)
	case "failed", "blocked":
		return st.failed(state)
	case "stopped", "running", "unconfirmed":
		return st.changed(state)
	default:
		return st.dim(state)
	}
}

// writeRecap writes the aligned per-server recap and fleet-stage summary.
func writeRecap(w io.Writer, r *controller.Run, grouped, showUnselected bool, st style) {
	var order []string
	byServer := map[string]*serverSummary{}
	for _, en := range r.OrderedEntries() {
		s := byServer[en.Node]
		if s == nil {
			s = &serverSummary{}
			byServer[en.Node] = s
			order = append(order, en.Node)
		}
		s.add(en)
	}

	var rows []recapRow
	indices := map[string]int{}
	anyNotChecked := false
	for _, node := range order {
		s := byServer[node]
		if s.notChecked > 0 {
			anyNotChecked = true
		}
		state := s.state(r)
		key := state + "\x00" + s.plainMetrics(r.Dryrun)
		if i, ok := indices[key]; grouped && ok {
			rows[i].nodes = append(rows[i].nodes, node)
			continue
		}
		indices[key] = len(rows)
		rows = append(rows, recapRow{state: state, summary: s, plainKey: key, nodes: []string{node}, dryrun: r.Dryrun})
	}

	unselected := collectUnselectedStages(r)
	if len(rows) == 0 && len(unselected) == 0 {
		return
	}

	fmt.Fprintln(w, st.heading("RECAP"))
	fmt.Fprintln(w)

	labelWidth, stateWidth := 0, 0
	for i := range rows {
		rows[i].label = escapeControlCharacters(nodeLabel(rows[i].nodes, grouped))
		if len(rows[i].label) > labelWidth {
			labelWidth = len(rows[i].label)
		}
		if len(rows[i].state) > stateWidth {
			stateWidth = len(rows[i].state)
		}
	}
	for _, row := range rows {
		labelPad := strings.Repeat(" ", labelWidth-len(row.label))
		statePad := strings.Repeat(" ", stateWidth-len(row.state))
		fmt.Fprintf(w, "  %s%s   %s%s   %s\n",
			st.bold(row.label), labelPad,
			styleState(row.state, st), statePad,
			row.summary.styledMetrics(row.dryrun, st))
	}
	if anyNotChecked {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "  "+st.dim("Note: \"not checked yet\" tasks usually check what earlier node tasks install or create; mmx run checks them for real."))
	}

	if stageLine := formatFleetStageSummary(r, unselected); stageLine != "" {
		if len(rows) > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintln(w, "  "+st.dim(stageLine))
	}
	if len(unselected) > 0 && (showUnselected || len(rows) == 0) {
		for _, item := range unselected {
			fmt.Fprintf(w, "  %s: not selected — %s\n", escapeControlCharacters(item.path), escapeControlCharacters(item.reason))
		}
	}
}

type unselectedStage struct {
	path   string
	kind   string // "only", "limit", "empty"
	reason string
}

func collectUnselectedStages(r *controller.Run) []unselectedStage {
	var out []unselectedStage
	for _, fleetStage := range r.Project.FleetStages {
		if !r.Project.KeepsFleetStage(fleetStage.ID) {
			out = append(out, unselectedStage{
				path:   fleetStage.ID,
				kind:   "only",
				reason: "left out by --only-fleet-stages",
			})
		}
	}
	paths := make([]string, 0, len(r.Selections))
	for path := range r.Selections {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		sel := r.Selections[path]
		if sel == nil {
			continue
		}
		if sel.LeftOutBecauseItSelectsNoNodes {
			out = append(out, unselectedStage{path: path, kind: "empty", reason: selectsNoNodes})
		} else if sel.Resolved && !sel.Loop && len(sel.Nodes) == 0 || sel.Resolved && sel.Loop && len(sel.Items) == 0 && len(sel.LeftOut) > 0 {
			out = append(out, unselectedStage{path: path, kind: "limit", reason: "left out by the limit"})
		}
	}
	return out
}

func formatFleetStageSummary(r *controller.Run, unselected []unselectedStage) string {
	stageStatus := map[string]string{}
	for _, en := range r.OrderedEntries() {
		status := en.Response.Status
		if prev, ok := stageStatus[en.FleetStage]; !ok || protocol.Rank(status) > protocol.Rank(prev) {
			stageStatus[en.FleetStage] = status
		}
	}
	counts := map[string]int{}
	for _, status := range stageStatus {
		switch {
		case status == "succeeded":
			counts["succeeded"]++
		case status == "skipped":
			counts["skipped"]++
		case protocol.Failure(status):
			counts[status]++
		case protocol.Unconfirmed(status):
			counts["unconfirmed"]++
		case protocol.Uncertain(status):
			counts["running"]++
		case status == "" || status == "pending":
			counts["not started"]++
		case status == "stopped":
			counts["stopped"]++
		default:
			counts["waiting"]++
		}
	}
	var parts []string
	for _, state := range []string{"succeeded", "skipped", "failed", "blocked", "stopped", "running", "unconfirmed", "waiting", "not started"} {
		if n := counts[state]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, state))
		}
	}
	if len(unselected) > 0 {
		byKind := map[string]int{}
		for _, item := range unselected {
			byKind[item.kind]++
		}
		var reasons []string
		if n := byKind["limit"]; n > 0 {
			reasons = append(reasons, fmt.Sprintf("%d excluded by --limit", n))
		}
		if n := byKind["only"]; n > 0 {
			reasons = append(reasons, fmt.Sprintf("%d excluded by --only-fleet-stages", n))
		}
		if n := byKind["empty"]; n > 0 {
			reasons = append(reasons, fmt.Sprintf("%d matched no nodes", n))
		}
		part := fmt.Sprintf("%d not selected", len(unselected))
		if len(reasons) > 0 {
			part += " (" + strings.Join(reasons, ", ") + ")"
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return ""
	}
	// Only show the fleet-stage breakdown when stages were skipped, unselected,
	// or did not all succeed.
	if counts["succeeded"] == len(stageStatus) && len(unselected) == 0 {
		return ""
	}
	return "Fleet stages: " + strings.Join(parts, ", ")
}
