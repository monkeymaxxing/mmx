package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"mmx/internal/config"
	"mmx/internal/controller"
	"mmx/internal/protocol"
)

// Count servers, not node/fleet stage entries, by their highest-ranked status. A
// server is finished only when all of its recorded fleet stages completed; failed and
// prerequisite-blocked servers are counted apart. Work a stop or stopping
// policy kept from starting counts as not started.
func summary(r *controller.Run) string {
	byNode := map[string][]controller.Entry{}
	for _, en := range r.Entries {
		byNode[en.Node] = append(byNode[en.Node], en)
	}
	counts := map[string]int{}
	for _, entries := range byNode {
		worst, begun := "succeeded", false
		for _, en := range entries {
			status := en.Response.Status
			if en.NodeJobAttempt > 0 || en.JobID != "" || len(en.Response.Results) > 0 || protocol.Completed(status) {
				begun = true
			} else if !protocol.Failure(status) && !protocol.Uncertain(status) {
				status = "pending"
			}
			if protocol.Rank(status) > protocol.Rank(worst) {
				worst = status
			}
		}
		state := "waiting"
		switch {
		case protocol.Completed(worst):
			state = "finished"
		case protocol.Unconfirmed(worst):
			state = "unconfirmed"
		case protocol.Uncertain(worst):
			state = "running"
		case protocol.Failure(worst):
			state = worst // failed or blocked
		case protocol.Terminal(worst) || begun && (protocol.Terminal(r.Status) || r.StopRequested):
			state = "stopped partway through"
		case !begun:
			state = "not started"
		}
		counts[state]++
	}
	var parts []string
	for _, state := range []string{"finished", "running", "failed", "blocked", "stopped partway through", "waiting", "not started", "unconfirmed"} {
		if counts[state] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[state], state))
		}
	}
	awaiting := r.FleetStagesAwaitingNodeSelection
	for _, sel := range r.Selections {
		awaiting = awaiting || !sel.Resolved
	}
	if awaiting {
		parts = append(parts, "more fleet stages awaiting node or loop item selection")
	}
	return strings.Join(parts, " · ")
}

// selectedNodes counts the nodes a run selected. While selections still
// resolve during the run, the nodes its limit keeps, or the whole inventory,
// bound the count instead.
func selectedNodes(r *controller.Run) (count int, bound bool) {
	if r.FleetStagesAwaitingNodeSelection {
		// A for_each_node iteration the limit keeps also works on helper
		// nodes outside the limit.
		helpers := false
		// The traversal callback always returns nil and traversal has no other error source.
		_ = config.WalkFleetStages(r.Project.FleetStages, func(_ string, s config.FleetStage) error {
			helpers = helpers || s.ForEachNode != nil
			return nil
		})
		if limit, err := config.NewLimit(r.Inventory, r.Limit); err == nil && limit != nil && !helpers {
			return len(limit), true
		}
		return len(r.Inventory.Nodes), true
	}
	nodes := map[string]bool{}
	for _, en := range r.Entries {
		nodes[en.Node] = true
	}
	return len(nodes), false
}

func activeEntryText(en controller.Entry, stopRequested bool) (string, bool) {
	var activity string
	switch {
	case en.Response.Status == "running" && en.Transfer != nil:
		p := en.Transfer
		activity = fmt.Sprintf("transferring files — %.1f / %.1f MiB (%d/%d files)", float64(p.Bytes)/(1024*1024), float64(p.Total)/(1024*1024), p.Completed, p.Files)
	case en.Response.Status == "running":
		activity = "running"
		if en.JobID == "" {
			activity = "connecting"
			if stopRequested {
				activity = "canceling the connection; no node job accepted"
			}
		} else if stopRequested {
			activity = "stop unconfirmed"
			if en.Response.StopRequested {
				activity = "finishing current work; stop acknowledged"
			}
		}
		if en.Response.CurrentTask != "" {
			activity += " (" + escapeControlCharacters(en.Response.CurrentTask) + ")"
		}
	case en.Response.Status == "rebooting":
		activity = "node is rebooting; waiting for the node to return after restart"
	case protocol.Unconfirmed(en.Response.Status):
		activity = "unconfirmed; work may still be running"
		if en.Response.Error != "" {
			activity += " — " + escapeControlCharacters(en.Response.Error)
		}
	default:
		return "", false
	}
	return activity, true
}

func activeDetails(w io.Writer, r *controller.Run) {
	for _, en := range r.Entries {
		activity, ok := activeEntryText(en, r.StopRequested)
		if !ok {
			continue
		}
		fmt.Fprintf(w, "  %s  [%s]: %s\n", escapeControlCharacters(en.FleetStage), escapeControlCharacters(en.Node), activity)
	}
}

func countChangedTasks(results []protocol.Result) int {
	n := 0
	for _, res := range results {
		if wrapsOthers(res.Task, results) {
			continue
		}
		if res.Change == "changed" || res.Change == "would_change" {
			n++
		}
	}
	return n
}

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// liveProgress streams human-friendly progress on interactive terminals
// (in-place status line + live change/failure milestones) while keeping
// non-TTY/piped stderr free of polling noise.
func liveProgress(w io.Writer, jsonOutput bool, display ...*presentation) func(*controller.Run) {
	p := &presentation{mode: "auto"}
	if len(display) > 0 && display[0] != nil {
		p = display[0]
	}
	st := p.errStyle
	tty := p.errTTY
	if !tty && !st.color {
		w = terminalSafe(w)
	}
	var last time.Time
	var previous string
	started, stopping := false, false
	hasTransient := false
	frame := 0
	announced := map[string]string{}

	clearLine := func() {
		if hasTransient {
			fmt.Fprint(w, "\r\033[2K")
			hasTransient = false
		}
	}
	p.clearProgress = clearLine

	return func(r *controller.Run) {
		if r.StopRequested && !stopping {
			stopping = true
			clearLine()
			fmt.Fprintln(w, "Stop requested. No new work will start.\nEach node will finish the current node task or node task block.\nWaiting for the nodes to stop. Press Ctrl-C again to leave the display.")
			last = time.Time{}
		}
		if jsonOutput || !tty {
			return
		}
		if !started {
			started = true
			p.choose(r)
			p.writeHeader(w, r, st)
			fmt.Fprintln(w)
		}
		// Announce notable stage completions live as they happen.
		for _, en := range r.OrderedEntries() {
			status := en.Response.Status
			if !protocol.Terminal(status) && !protocol.Unconfirmed(status) {
				continue
			}
			key := en.FleetStage + "\x00" + en.Node
			if announced[key] == status {
				continue
			}
			announced[key] = status
			stage := escapeControlCharacters(en.FleetStage)
			node := escapeControlCharacters(en.Node)
			switch {
			case protocol.Failure(status) || protocol.Unconfirmed(status):
				clearLine()
				line := fmt.Sprintf("  %s  %s  %s", st.failed(fmt.Sprintf("%-9s", status)), st.accent(stage), formatNodeBracket(node, st))
				if en.Response.Error != "" {
					line += " — " + escapeControlCharacters(firstLine(en.Response.Error))
				}
				fmt.Fprintln(w, line)
			case status == "succeeded":
				if changed := countChangedTasks(en.Response.Results); changed > 0 {
					clearLine()
					verb := "changed"
					if r.Dryrun {
						verb = "would chg"
					}
					unit := "tasks"
					if changed == 1 {
						unit = "task"
					}
					fmt.Fprintf(w, "  %s  %s  %s %s\n",
						st.changed(fmt.Sprintf("%-9s", verb)),
						st.accent(stage),
						formatNodeBracket(node, st),
						st.dim(fmt.Sprintf("(%d %s)", changed, unit)))
				}
			}
		}
		if time.Since(last) < 250*time.Millisecond {
			return
		}
		statusLine := formatLiveStatusLine(r, spinnerFrames[frame%len(spinnerFrames)], st)
		frame++
		if statusLine != "" && statusLine != previous {
			fmt.Fprintf(w, "\r\033[2K%s", statusLine)
			hasTransient = true
			previous, last = statusLine, time.Now()
		}
	}
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func formatLiveStatusLine(r *controller.Run, spin string, st style) string {
	type active struct {
		stage, node, activity string
	}
	var running []active
	for _, en := range r.Entries {
		if activity, ok := activeEntryText(en, r.StopRequested); ok {
			running = append(running, active{escapeControlCharacters(en.FleetStage), escapeControlCharacters(en.Node), activity})
		}
	}
	switch len(running) {
	case 0:
		if s := summary(r); s != "" {
			return st.accent(spin) + " " + st.dim(s)
		}
		return ""
	case 1:
		a := running[0]
		return fmt.Sprintf("%s %s %s %s", st.accent(spin), st.accent(a.stage), formatNodeBracket(a.node, st), st.dim(a.activity))
	default:
		first := running[0]
		return fmt.Sprintf("%s %s  %s %s %s",
			st.accent(spin),
			st.dim(fmt.Sprintf("%d active", len(running))),
			st.accent(first.stage),
			formatNodeBracket(first.node, st),
			st.dim(first.activity))
	}
}

func output(r *controller.Run, jsonOutput, details bool, p *presentation, err error) (int, error) {
	if p.clearProgress != nil {
		p.clearProgress()
	}
	p.choose(r)
	if p.diff == "all" {
		if e := p.verifyDiffs(r); e != nil {
			return 4, e
		}
	}
	if jsonOutput {
		entries := r.OrderedEntries()
		view := map[string]any{"schema_version": 1, "id": r.ID, "short_id": controller.ShortID(r.ID), "limit": r.Limit, "only_fleet_stages": r.Project.OnlyFleetStages, "created": r.Created, "finished": r.Finished, "status": r.Status, "stop_requested": r.StopRequested, "dryrun": r.Dryrun, "project": r.Project.Project, "entries": entries, "inventory": r.InventoryName, "playbook": r.Project.PlaybookName, "entry_point": r.EntryPoint, "selections": r.Selections, "fleet_stages_awaiting_node_selection": r.FleetStagesAwaitingNodeSelection, "secret_inputs_refreshed": r.SecretsRefreshed}
		if e := p.encodeRun(os.Stdout, view, r); e != nil {
			return 4, e
		}
	} else {
		st := p.outStyle
		var out io.Writer = os.Stdout
		if !st.color {
			out = terminalSafe(os.Stdout)
		}
		if !p.headerPrinted {
			p.writeHeader(out, r, st)
			fmt.Fprintln(out)
		}
		if r.SecretsRefreshed {
			fmt.Fprintln(out, st.dim("Secret inputs refreshed for unfinished work."))
			fmt.Fprintln(out)
		}
		if e := p.human(out, r, details); e != nil {
			return 4, e
		}
		fmt.Fprintln(out)
		id := controller.ShortID(r.ID)
		runSummary := summary(r)
		statusLine := fmt.Sprintf("Run %s: %s", id, styleState(escapeControlCharacters(r.Status), st))
		if runSummary != "" {
			statusLine += " " + st.dim("(nodes: "+escapeControlCharacters(runSummary)+")")
		}
		fmt.Fprintln(out, statusLine)
		fmt.Fprintln(out, st.dim("Saved: "+escapeControlCharacters(p.runDir(r))))
		if !protocol.Terminal(r.Status) && p.mode == "nodes" {
			activeDetails(out, r)
		}
		if !protocol.Terminal(r.Status) {
			fmt.Fprintf(out, "Check progress: mmx status %s\nRequest stop:   mmx stop %s\n", id, id)
		} else if r.Status != "succeeded" {
			fmt.Fprintf(out, "Inspect:                mmx results %s\n", id)
			// mmx resume refuses a dryrun.
			if !r.Dryrun {
				fmt.Fprintf(out, "Resume unfinished work: mmx resume %s\n", id)
			}
			if r.EntryPoint != controller.RunCommandEntryPoint {
				fmt.Fprintf(out, "Start a new run:        mmx run %s\n", escapeControlCharacters(r.Project.PlaybookName))
			}
		} else if p.hiddenTasks > 0 && !p.showUnchanged {
			fmt.Fprintln(out, st.dim(fmt.Sprintf("Show all tasks: mmx results %s --show-unchanged", id)))
		}
		// A node that MMX could not reach may be gone for good; then mmx
		// resume cannot finish its work, and this command records it.
		unreachable := map[string]bool{}
		for _, en := range r.Entries {
			if en.Response.Status == "unknown" && en.Response.Error != "" && !unreachable[en.Node] {
				unreachable[en.Node] = true
				node := escapeControlCharacters(en.Node)
				fmt.Fprintf(out, "If server %s is gone for good: mmx mark-node-work-failed --node %s %s\n", node, node, id)
			}
		}
	}
	if errors.Is(err, context.Canceled) {
		return 130, nil
	}
	if err != nil {
		return 4, err
	}
	return runExitCode(r), nil
}

// selectsNoNodes is why nodes, explain, and a run's output report a fleet
// stage or for_each_node loop as not selected when its own selection is
// empty.
const selectsNoNodes = "selection contains no nodes (skip_when_no_nodes_are_selected)"

func fileChanges(w io.Writer, result protocol.Result, indent string, diff bool, st style) {
	if c := result.FileChange; c != nil {
		action := map[string]string{"create": "created", "update": "updated", "remove": "removed", "replace": "replaced"}[c.Action]
		if result.Change == "would_change" {
			action = "would " + c.Action
		}
		if protocol.Failure(result.Status) {
			action = "requested " + c.Action
		}
		fmt.Fprintf(w, "%s%s %q\n", indent, escapeControlCharacters(action), escapeControlCharacters(c.Path))
		describe := func(s *protocol.FileState) string {
			if s == nil {
				return "absent"
			}
			if s.Kind == "symlink" {
				return fmt.Sprintf("link to %q", escapeControlCharacters(s.Target))
			}
			if s.Kind == "directory" {
				return fmt.Sprintf("directory, permissions_mode %s, uid %d, gid %d", escapeControlCharacters(s.Mode), s.UID, s.GID)
			}
			if s.SHA256 != "" {
				return fmt.Sprintf("%d bytes, sha256 %s, permissions_mode %s, uid %d, gid %d", s.Size, escapeControlCharacters(s.SHA256), escapeControlCharacters(s.Mode), s.UID, s.GID)
			}
			return fmt.Sprintf("%d bytes, permissions_mode %s, uid %d, gid %d", s.Size, escapeControlCharacters(s.Mode), s.UID, s.GID)
		}
		fmt.Fprintf(w, "%s  %s\n", indent, st.dim(describe(c.Before)+" -> "+describe(c.After)))
		if c.OriginalFileCopiedTo != "" {
			verb := "copied the original file to"
			if result.Change == "would_change" {
				verb = "would copy the original file to"
			}
			fmt.Fprintf(w, "%s  %s %q\n", indent, verb, escapeControlCharacters(c.OriginalFileCopiedTo))
		}
		if diff {
			if c.Diff != "" {
				writeDiffLines(w, c.Diff, indent+"  ", st)
			}
			if c.DiffOmitted != "" {
				fmt.Fprintf(w, "%s  %s\n", indent, st.dim(escapeControlCharacters(c.DiffOmitted)))
			}
		}
	}
}

func directoryChanges(w io.Writer, result protocol.Result, indent string, details bool, st style) {
	d := result.DirectoryChange
	if d == nil {
		return
	}
	fmt.Fprintf(w, "%sdirectory %q\n", indent, escapeControlCharacters(d.Path))
	var summaryLine strings.Builder
	fmt.Fprintf(&summaryLine, "checked %d directories and %d files; ", d.Directories, d.Files)
	if result.Change == "would_change" {
		fmt.Fprintf(&summaryLine, "%d entries would change", d.Changes)
	} else {
		updates := d.Applied
		if len(result.Tries) > 1 {
			updates = 0
			for _, attempt := range result.Tries {
				if attempt.DirectoryChange != nil {
					updates += attempt.DirectoryChange.Applied
				}
			}
		}
		if d.Copy {
			fmt.Fprintf(&summaryLine, "%d entries updated; %d unchanged", updates, d.Directories+d.Files-d.Changes)
		} else {
			fmt.Fprintf(&summaryLine, "%d metadata updates", updates)
		}
	}
	if result.Status == "failed" {
		summaryLine.WriteString(" before failure; inspection may be incomplete")
	}
	fmt.Fprintf(w, "%s  %s\n", indent, st.dim(summaryLine.String()))
	if len(d.CreatedParentDirectories) > 0 {
		verb := "created"
		if result.Change == "would_change" {
			verb = "would create"
		}
		fmt.Fprintf(w, "%s  %s the missing parent directories %s, owner root, permissions_mode 0755\n", indent, verb, escapeControlCharacters(strings.Join(d.CreatedParentDirectories, ", ")))
	}
	if d.SkippedSymlinks+d.SkippedSpecial+d.SkippedMounts > 0 {
		fmt.Fprintf(w, "%s  skipped %d symlinks, %d special files, %d different-device mount points\n", indent, d.SkippedSymlinks, d.SkippedSpecial, d.SkippedMounts)
	}
	if details {
		for i := range d.Examples {
			sample := result
			sample.FileChange = &d.Examples[i]
			// Each example is a requested change, not proof of its completion.
			if d.Applied < d.Changes && result.Change != "would_change" {
				sample.Status = "failed"
			}
			fileChanges(w, sample, indent+"  ", d.Copy, st)
		}
		if omitted := d.Changes - len(d.Examples); omitted > 0 {
			fmt.Fprintf(w, "%s  %d further entries omitted from examples\n", indent, omitted)
		}
	}
}
