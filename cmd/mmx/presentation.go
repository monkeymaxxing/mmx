package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"mmx/internal/config"
	"mmx/internal/controller"
	"mmx/internal/protocol"
	"mmx/internal/value"
)

type diffMode string

func (d *diffMode) String() string   { return string(*d) }
func (d *diffMode) IsBoolFlag() bool { return true }
func (d *diffMode) Set(s string) error {
	switch s {
	case "true":
		*d = "preview"
	case "false":
		*d = ""
	case "all":
		*d = "all"
	default:
		return fmt.Errorf("use --diff for previews or --diff=all for complete saved differences")
	}
	return nil
}

type presentation struct {
	mode, state   string
	showUnchanged bool
	// headerPrinted: live progress already printed the run header on stderr.
	headerPrinted bool
	// clearProgress erases a live TTY status line before stdout prints the report.
	clearProgress func()
	diff          diffMode
	outStyle      style
	errStyle      style
	errTTY        bool
	// hiddenTasks counts unchanged/skipped leaf tasks omitted from the default view.
	hiddenTasks int
	// Artifacts not available locally, found by verifyDiffs.
	unavailable map[string]bool
}

func (p *presentation) choose(r *controller.Run) {
	if p.mode != "auto" && p.mode != "" {
		return
	}
	// Runtime node selections cannot be known at admission. Use the upper
	// bound then, and keep the chosen view for this command's lifetime.
	p.mode = "nodes"
	if count, _ := selectedNodes(r); count > 10 {
		p.mode = "summary"
	}
}

func (p *presentation) runDir(r *controller.Run) string { return filepath.Join(p.state, "runs", r.ID) }

// writeHeader prints the compact run header once per command.
func (p *presentation) writeHeader(w io.Writer, r *controller.Run, st style) {
	if p.headerPrinted {
		return
	}
	p.headerPrinted = true
	kind := "Run"
	if r.Dryrun {
		kind = "Dryrun"
	}
	entry := r.Project.PlaybookName
	if r.EntryPoint == controller.RunCommandEntryPoint {
		entry = "run-command"
	}
	title := kind + " " + controller.ShortID(r.ID)
	if entry != "" {
		title += " — " + escapeControlCharacters(entry)
	}
	if r.Project.Project != "" {
		title += " (" + escapeControlCharacters(r.Project.Project) + ")"
	}
	fmt.Fprintln(w, st.heading(title))

	var meta []string
	if r.InventoryName != "" {
		meta = append(meta, fmt.Sprintf("Inventory: %s (%s)", escapeControlCharacters(r.InventoryName), nodeCount(len(r.Inventory.Nodes))))
	}
	if len(r.Limit) > 0 {
		meta = append(meta, "Limit: "+escapeControlCharacters(strings.Join(r.Limit, ",")))
	}
	if len(r.Project.OnlyFleetStages) > 0 {
		meta = append(meta, "Only fleet stages: "+escapeControlCharacters(strings.Join(r.Project.OnlyFleetStages, ",")))
	}
	if p.mode == "summary" {
		meta = append(meta, "Output: summary")
	}
	if len(meta) > 0 {
		fmt.Fprintln(w, st.dim(strings.Join(meta, "  |  ")))
	}
}

type outcomeGroup struct {
	fleetStage string
	nodes      []string
	result     protocol.Result
	wrapper    bool
}

func outcomeGroups(r *controller.Run, grouped bool) []outcomeGroup {
	var groups []outcomeGroup
	indices := map[string]int{}
	for _, en := range r.OrderedEntries() {
		for _, result := range en.Response.Results {
			isWrapper := wrapsOthers(result.Task, en.Response.Results)
			result = result.Safe()
			b, _ := json.Marshal(result)
			key := en.FleetStage + "\x00" + fmt.Sprint(isWrapper) + "\x00" + string(b)
			if index, ok := indices[key]; grouped && ok {
				groups[index].nodes = append(groups[index].nodes, en.Node) //nolint:nilaway // The index is stored when its group is appended and read only after a successful lookup.
			} else {
				indices[key] = len(groups)
				groups = append(groups, outcomeGroup{en.FleetStage, []string{en.Node}, result, isWrapper})
			}
		}
	}
	return groups
}

func nodeLabel(nodes []string, grouped bool) string {
	if !grouped {
		return nodes[0]
	}
	return fmt.Sprintf("%s [%s]", nodeCount(len(nodes)), strings.Join(nodes, ", "))
}

// showTaskIndex walks the run's saved playbook definitions to find every
// explicit `show` task path so show output is always displayed while unchanged
// module values (such as systemd_scheduled_job timestamps) stay hidden.
func showTaskIndex(p config.Project) map[string]bool {
	index := map[string]bool{}
	var walkTasks func(stage, prefix string, tasks []config.Task)
	walkTasks = func(stage, prefix string, tasks []config.Task) {
		for i, t := range tasks {
			name := config.TaskName(t, i)
			path := name
			if prefix != "" {
				path = prefix + "/" + name
			}
			if t.Show != nil {
				index[stage+"\x00"+path] = true
			}
			for _, child := range t.Children() {
				childPrefix := path
				if child.Phase != "" {
					childPrefix = path + "/" + child.Phase
				}
				walkTasks(stage, childPrefix, child.NodeTasks)
			}
		}
	}
	_ = config.WalkFleetStages(p.FleetStages, func(stagePath string, s config.FleetStage) error {
		walkTasks(stagePath, "", s.NodeTasks)
		return nil
	})
	return index
}

// stripLoopKeys removes bracketed loop suffixes (such as "[0]" or "[app01]")
// so runtime fleet-stage and task paths match static playbook definitions.
func stripLoopKeys(path string) string {
	if !strings.Contains(path, "[") {
		return path
	}
	var b strings.Builder
	depth := 0
	for i := 0; i < len(path); i++ {
		switch path[i] {
		case '[':
			depth++
		case ']':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 {
				b.WriteByte(path[i])
			}
		}
	}
	return b.String()
}

// Current response outcomes supersede copies in task results. Keep a task's
// secret marking even when its later restore outcome arrives on its own.
func currentOwedRestores(response protocol.Response) []protocol.OwedRestore {
	byChange := map[string]protocol.OwedRestore{}
	remember := func(restore protocol.OwedRestore) {
		restore.Secret = restore.Secret || byChange[restore.OwedRestoreID].Secret
		byChange[restore.OwedRestoreID] = restore.Safe()
	}
	var collect func([]protocol.Result)
	collect = func(results []protocol.Result) {
		for _, result := range results {
			result = result.Safe()
			collect(result.Tries)
			collect(result.Items)
			if result.OwedRestore != nil {
				remember(*result.OwedRestore)
			}
		}
	}
	collect(response.Results)
	for _, restore := range response.OwedRestores {
		remember(restore)
	}
	var restores []protocol.OwedRestore
	for _, id := range slices.Sorted(maps.Keys(byChange)) {
		restores = append(restores, byChange[id])
	}
	return restores
}

type entryGroup struct {
	en       controller.Entry
	nodes    []string
	restores []protocol.OwedRestore
}

func groupEntries(r *controller.Run, grouped bool) []entryGroup {
	var entries []entryGroup
	indices := map[string]int{}
	for _, en := range r.OrderedEntries() {
		restores := currentOwedRestores(en.Response)
		b, _ := json.Marshal([]any{en.Response.Status, en.Response.Error, en.Housekeeping, en.Response.Housekeeping, en.Response.Outputs, restores})
		key := en.FleetStage + "\x00" + string(b)
		if i, ok := indices[key]; grouped && ok {
			entries[i].nodes = append(entries[i].nodes, en.Node) //nolint:nilaway // The index is stored when its entry is appended and read only after a successful lookup.
		} else {
			indices[key] = len(entries)
			entries = append(entries, entryGroup{en, []string{en.Node}, restores})
		}
	}
	return entries
}

func hasDirectoryChange(result protocol.Result) bool {
	d := result.DirectoryChange
	if d == nil {
		return false
	}
	return result.Change != "unchanged" || result.Status == "failed" || d.Changes > 0 || d.Applied > 0 || len(d.CreatedParentDirectories) > 0
}

func taskHasFailure(result protocol.Result) bool {
	if protocol.Failure(result.Status) {
		return true
	}
	if result.Status != "not_checked" && !protocol.Completed(result.Status) {
		return true
	}
	return false
}

func taskHasChange(result protocol.Result) bool {
	if result.Change == "changed" || result.Change == "would_change" || result.Change == "unknown" {
		return true
	}
	if result.Status == "not_checked" || hasItemNotChecked(result.Items) {
		return true
	}
	if result.FileChange != nil || hasDirectoryChange(result) {
		return true
	}
	return false
}

type controllerFile struct {
	path string
	file controller.ControllerMachineFile
}

func (p *presentation) human(w io.Writer, r *controller.Run, details bool) error {
	st := p.outStyle
	// When color is off, belt-and-suspenders wrap in terminalSafe. When color
	// is on, every untrusted string is passed through escapeControlCharacters
	// before styling so nodes can never inject ANSI sequences.
	if !st.color {
		w = terminalSafe(w)
	}
	grouped := p.mode == "summary"
	p.hiddenTasks = 0
	showTasks := showTaskIndex(r.Project)
	entries := groupEntries(r, grouped)
	groups := outcomeGroups(r, grouped)

	// Track which (fleetStage, nodeLabel) already have a failed task printed so
	// we don't redundantly repeat the entry's generic error unless it adds info.
	stageHasFailedTask := map[string]bool{}
	for _, g := range groups {
		if taskHasFailure(g.result) {
			stageHasFailedTask[g.fleetStage+"\x00"+nodeLabel(g.nodes, grouped)] = true
		}
	}

	var failedTasks, changedTasks, outputTasks, unchangedTasks []outcomeGroup
	for _, g := range groups {
		res := g.result
		isShow := showTasks[stripLoopKeys(g.fleetStage)+"\x00"+stripLoopKeys(res.Task)]
		switch {
		case taskHasFailure(res):
			if g.wrapper && stageHasFailedTask[g.fleetStage+"\x00"+nodeLabel(g.nodes, grouped)] && res.Omitted == "" {
				// Avoid repeating a role/block/loop wrapper when its failing child is already listed.
				if hasFailingChild(g.fleetStage, res.Task, g.nodes, groups) {
					continue
				}
			}
			failedTasks = append(failedTasks, g)
		case r.EntryPoint == controller.RunCommandEntryPoint:
			if !g.wrapper {
				outputTasks = append(outputTasks, g)
			}
		case taskHasChange(res):
			if g.wrapper && !p.showUnchanged && res.Omitted == "" {
				continue
			}
			changedTasks = append(changedTasks, g)
		case isShow || res.Omitted != "":
			outputTasks = append(outputTasks, g)
		default:
			if p.showUnchanged {
				unchangedTasks = append(unchangedTasks, g)
			} else if !g.wrapper {
				p.hiddenTasks++
			}
		}
	}

	// Collect entry-level failures/blocked/stopped/unconfirmed (outside tasks, or with extra error text).
	var failedEntries []entryGroup
	for _, eg := range entries {
		status := eg.en.Response.Status
		if !protocol.Completed(status) {
			failedEntries = append(failedEntries, eg)
		}
	}

	// Collect selection-level errors, loop iteration errors, and loop iteration outputs.
	type selectionError struct {
		path, status, message string
	}
	type selectionOutputs struct {
		path    string
		outputs map[string]any
	}
	var selErrors []selectionError
	var selOutputs []selectionOutputs
	selPaths := make([]string, 0, len(r.Selections))
	for path := range r.Selections {
		selPaths = append(selPaths, path)
	}
	sort.Strings(selPaths)
	for _, path := range selPaths {
		sel := r.Selections[path]
		if sel == nil {
			continue
		}
		if sel.Response.Error != "" {
			selErrors = append(selErrors, selectionError{path, sel.Response.Status, sel.Response.Error})
		}
		for _, item := range sel.Items {
			response := sel.Iterations[item.Key]
			if response.Error != "" {
				selErrors = append(selErrors, selectionError{fmt.Sprintf("%s[%s]", path, item.Key), response.Status, response.Error})
			} else if details && len(response.Outputs) > 0 {
				selOutputs = append(selOutputs, selectionOutputs{fmt.Sprintf("%s[%s]", path, item.Key), response.Outputs})
			}
		}
	}

	// Collect active owed restores (excluding not_needed).
	type restoreItem struct {
		fleetStage string
		nodes      []string
		restore    protocol.OwedRestore
	}
	var restores []restoreItem
	for _, eg := range entries {
		for _, restore := range eg.restores {
			switch restore.RestoreStatus {
			case "succeeded", "running", "not_started", "required", "failed":
				restores = append(restores, restoreItem{eg.en.FleetStage, eg.nodes, restore})
			}
		}
	}

	// Collect housekeeping warnings.
	type housekeepingItem struct {
		fleetStage string
		nodes      []string
		warning    string
	}
	var housekeeping []housekeepingItem
	for _, eg := range entries {
		for _, warning := range append(append([]string(nil), eg.en.Housekeeping...), eg.en.Response.Housekeeping...) {
			housekeeping = append(housekeeping, housekeepingItem{eg.en.FleetStage, eg.nodes, warning})
		}
	}

	// Collect controller machine files.
	var changedControllerFiles, unchangedControllerFiles []controllerFile
	for _, path := range selPaths {
		sel := r.Selections[path]
		if sel == nil {
			continue
		}
		for _, file := range sel.ControllerMachineFiles {
			if file.Result.Change != "unchanged" || protocol.Failure(file.Result.Status) || file.Result.FileChange != nil {
				changedControllerFiles = append(changedControllerFiles, controllerFile{path, file})
			} else if p.showUnchanged {
				unchangedControllerFiles = append(unchangedControllerFiles, controllerFile{path, file})
			}
		}
	}

	printedSection := false
	sectionBreak := func() {
		if printedSection {
			fmt.Fprintln(w)
		}
		printedSection = true
	}

	// 1. FAILED / STOPPED / UNCONFIRMED
	if len(failedEntries) > 0 || len(failedTasks) > 0 || len(selErrors) > 0 {
		sectionBreak()
		heading := "FAILED"
		if len(failedTasks) == 0 && len(selErrors) == 0 {
			allNonFail := true
			for _, eg := range failedEntries {
				if protocol.Failure(eg.en.Response.Status) {
					allNonFail = false
					break
				}
			}
			if allNonFail {
				heading = "INCOMPLETE"
			}
		}
		fmt.Fprintln(w, st.failed(heading))
		fmt.Fprintln(w)

		// Show entry-level problems that aren't solely represented by a task failure
		// (or that carry a distinct stage error message, such as worker interruption).
		printedEntryFailure := false
		for _, eg := range failedEntries {
			label := nodeLabel(eg.nodes, grouped)
			hasTask := stageHasFailedTask[eg.en.FleetStage+"\x00"+label]
			if hasTask && (eg.en.Response.Error == "" || entryErrorDuplicatesTask(eg.en.FleetStage, eg.nodes, eg.en.Response.Error, failedTasks)) {
				continue
			}
			printedEntryFailure = true
			fmt.Fprintf(w, "  %s  %s: %s\n",
				st.accent(escapeControlCharacters(eg.en.FleetStage)),
				formatNodeBracket(label, st),
				styleState(escapeControlCharacters(eg.en.Response.Status), st))
			if eg.en.Response.Error != "" {
				fmt.Fprintf(w, "    %s\n", escapeControlCharacters(eg.en.Response.Error))
			}
		}
		if len(failedTasks) > 0 {
			if printedEntryFailure {
				fmt.Fprintln(w)
			}
			if err := p.writeTaskGroups(w, r, failedTasks, grouped, details, "failed", st); err != nil {
				return err
			}
		}
		for _, se := range selErrors {
			fmt.Fprintf(w, "  %s: %s — %s\n",
				st.accent(escapeControlCharacters(se.path)),
				styleState(escapeControlCharacters(se.status), st),
				escapeControlCharacters(se.message))
		}
	}

	// 2. RESTORES (owed restores after failures)
	if len(restores) > 0 {
		sectionBreak()
		fmt.Fprintln(w, st.heading("RESTORES"))
		fmt.Fprintln(w)
		for _, item := range restores {
			restore := item.restore
			location := escapeControlCharacters(item.fleetStage) + " / " + escapeControlCharacters(nodeLabel(item.nodes, grouped))
			var outcome string
			subject, changeLabel := restore.DestinationFile, "file change"
			if subject == "" {
				subject, changeLabel = restore.ChangeSubject, "membership change"
			}
			switch restore.RestoreStatus {
			case "succeeded":
				outcome = escapeControlCharacters(subject) + " was restored to its previous state"
			case "running":
				outcome = "the restore of " + escapeControlCharacters(subject) + " is still running"
			case "not_started", "required":
				outcome = "the restore of " + escapeControlCharacters(subject) + " has not started yet"
			case "failed":
				outcome = "the restore of " + escapeControlCharacters(subject) + " failed"
			}
			fmt.Fprintf(w, "  %s / %s %s: %s\n", location, changeLabel, escapeControlCharacters(restore.OwedRestoreID), outcome)
			if restore.OriginalFailureReason != "" {
				fmt.Fprintf(w, "    why the change was not kept: %s\n", escapeControlCharacters(restore.OriginalFailureReason))
			}
			if restore.RestoreStatus == "failed" {
				if restore.RestoreFailureReason != "" {
					fmt.Fprintf(w, "    why the restore failed: %s\n", escapeControlCharacters(restore.RestoreFailureReason))
				}
				yesNo := func(done bool) string {
					if done {
						return "yes"
					}
					return "no"
				}
				if restore.DestinationFile == "" {
					fmt.Fprintf(w, "    Previous membership restored in both firewall layers: %s.\n", yesNo(restore.PreviousMembershipRestored))
				} else {
					fmt.Fprintf(w, "    previous file put back: %s; previous configuration activated: %s; virtual devices of the new file removed: %s\n", yesNo(restore.PreviousFileRestored), yesNo(restore.PreviousConfigActivated), yesNo(restore.ObsoleteVirtualDevicesRemoved))
				}
				if restore.RestoreServiceUnit != "" {
					fmt.Fprintf(w, "    after you corrected the cause, run on the node: systemctl start %s\n", escapeControlCharacters(restore.RestoreServiceUnit))
				}
			} else if restore.RestoreStatus != "succeeded" && restore.RestoreServiceUnit != "" {
				fmt.Fprintf(w, "    restore service on the node: %s\n", escapeControlCharacters(restore.RestoreServiceUnit))
			}
		}
	}

	// 3. CHANGED / WOULD CHANGE
	if len(changedTasks) > 0 || len(changedControllerFiles) > 0 {
		sectionBreak()
		heading := "CHANGED"
		if r.Dryrun {
			heading = "WOULD CHANGE"
		}
		fmt.Fprintln(w, st.changed(heading))
		fmt.Fprintln(w)
		if len(changedTasks) > 0 {
			if err := p.writeTaskGroups(w, r, changedTasks, grouped, details, "changed", st); err != nil {
				return err
			}
		}
		if len(changedControllerFiles) > 0 {
			if len(changedTasks) > 0 {
				fmt.Fprintln(w)
			}
			p.writeControllerFiles(w, changedControllerFiles, st)
		}
	}

	// 4. OUTPUT (explicit show tasks, run-command, housekeeping, and results details)
	hasDetailsOutputs := false
	if details {
		for _, eg := range entries {
			if len(eg.en.Response.Outputs) > 0 && (p.showUnchanged || !protocol.Completed(eg.en.Response.Status)) {
				hasDetailsOutputs = true
				break
			}
		}
	}
	hasFacts := false
	if details && !grouped {
		for _, en := range r.OrderedEntries() {
			if en.Response.Facts != nil {
				hasFacts = true
				break
			}
		}
	}
	if len(outputTasks) > 0 || len(housekeeping) > 0 || hasDetailsOutputs || len(selOutputs) > 0 || hasFacts {
		sectionBreak()
		fmt.Fprintln(w, st.heading("OUTPUT"))
		fmt.Fprintln(w)
		if len(outputTasks) > 0 {
			if err := p.writeTaskGroups(w, r, outputTasks, grouped, details, "output", st); err != nil {
				return err
			}
		}
		for _, hk := range housekeeping {
			fmt.Fprintf(w, "  %s  %s  housekeeping: %s\n",
				st.accent(escapeControlCharacters(hk.fleetStage)),
				formatNodeBracket(nodeLabel(hk.nodes, grouped), st),
				escapeControlCharacters(hk.warning))
		}
		if hasDetailsOutputs {
			for _, eg := range entries {
				if len(eg.en.Response.Outputs) > 0 && (p.showUnchanged || !protocol.Completed(eg.en.Response.Status)) {
					b, _ := json.Marshal(value.Display(eg.en.Response.Outputs))
					fmt.Fprintf(w, "  %s  %s  outputs: %s\n",
						st.accent(escapeControlCharacters(eg.en.FleetStage)),
						formatNodeBracket(nodeLabel(eg.nodes, grouped), st),
						escapeControlCharacters(string(b)))
				}
			}
		}
		for _, so := range selOutputs {
			b, _ := json.Marshal(value.Display(so.outputs))
			fmt.Fprintf(w, "  %s  outputs: %s\n",
				st.accent(escapeControlCharacters(so.path)),
				escapeControlCharacters(string(b)))
		}
		if hasFacts {
			for _, en := range r.OrderedEntries() {
				if en.Response.Facts == nil {
					continue
				}
				fmt.Fprintf(w, "  %s  %s  facts collected at %s\n",
					st.accent(escapeControlCharacters(en.FleetStage)),
					formatNodeBracket(en.Node, st),
					en.Response.Facts.CollectedAt.Format(time.RFC3339Nano))
				if len(en.FactsChanged) > 0 {
					fmt.Fprintf(w, "    facts changed since the previous reading in the run: %s\n", escapeControlCharacters(strings.Join(en.FactsChanged, ", ")))
				}
				paths := make([]string, 0, len(en.Response.Facts.Unavailable))
				for path := range en.Response.Facts.Unavailable {
					paths = append(paths, path)
				}
				sort.Strings(paths)
				for _, path := range paths {
					fmt.Fprintf(w, "    %s unavailable: %s\n", escapeControlCharacters(path), escapeControlCharacters(en.Response.Facts.Unavailable[path]))
				}
			}
		}
	}

	// 5. UNCHANGED / SKIPPED (only when --show-unchanged or filtered by --task)
	if p.showUnchanged && (len(unchangedTasks) > 0 || len(unchangedControllerFiles) > 0) {
		sectionBreak()
		fmt.Fprintln(w, st.dim("UNCHANGED / SKIPPED"))
		fmt.Fprintln(w)
		if len(unchangedTasks) > 0 {
			if err := p.writeTaskGroups(w, r, unchangedTasks, grouped, details, "unchanged", st); err != nil {
				return err
			}
		}
		if len(unchangedControllerFiles) > 0 {
			if len(unchangedTasks) > 0 {
				fmt.Fprintln(w)
			}
			p.writeControllerFiles(w, unchangedControllerFiles, st)
		}
	}

	// 6. PREVIOUS ATTEMPTS diffs under --diff=all
	if p.diff == "all" {
		prevPrinted := false
		for _, en := range r.OrderedEntries() {
			for n, a := range en.PreviousNodeJobAttempts {
				for _, result := range a.Response.Results {
					location := fmt.Sprintf("%s / %s / previous attempt %d", en.FleetStage, en.Node, n+1)
					if !prevPrinted {
						sectionBreak()
						fmt.Fprintln(w, st.heading("PREVIOUS ATTEMPTS"))
						fmt.Fprintln(w)
						prevPrinted = true
					}
					if err := p.resultDiffs(w, r, result.Safe(), location); err != nil {
						return err
					}
				}
			}
		}
	}

	// When nothing failed, nothing changed, and no output was printed on a
	// normal run, state that cleanly before the recap.
	if !printedSection && len(r.Entries) > 0 {
		sectionBreak()
		if r.Dryrun {
			fmt.Fprintln(w, st.ok("No changes needed."))
		} else {
			fmt.Fprintln(w, st.ok("No changes."))
		}
	}

	// 7. RECAP (always at the bottom)
	if len(r.Entries) > 0 || len(collectUnselectedStages(r)) > 0 {
		sectionBreak()
		writeRecap(w, r, grouped, p.showUnchanged, st)
	}
	return nil
}

func hasFailingChild(fleetStage, task string, nodes []string, groups []outcomeGroup) bool {
	for _, other := range groups {
		if other.fleetStage != fleetStage {
			continue
		}
		if !taskHasFailure(other.result) {
			continue
		}
		if (strings.HasPrefix(other.result.Task, task+"/") || strings.HasPrefix(other.result.Task, task+"[")) && slices.Equal(other.nodes, nodes) {
			return true
		}
	}
	return false
}

// entryErrorDuplicatesTask reports when a node job's top-level Error string
// merely repeats the failing task's own name or reason already printed below.
func entryErrorDuplicatesTask(fleetStage string, nodes []string, entryErr string, failedTasks []outcomeGroup) bool {
	for _, g := range failedTasks {
		if g.fleetStage != fleetStage || !slices.Equal(g.nodes, nodes) {
			continue
		}
		if g.result.Task != "" && (strings.HasPrefix(entryErr, g.result.Task+":") || strings.HasPrefix(entryErr, g.result.Task+" ")) {
			return true
		}
		if g.result.Reason != "" && entryErr == g.result.Reason {
			return true
		}
	}
	return false
}

func formatNodeBracket(label string, st style) string {
	safe := escapeControlCharacters(label)
	if strings.Contains(safe, "[") {
		return st.bold(safe)
	}
	return st.dim("[") + st.bold(safe) + st.dim("]")
}

func (p *presentation) writeTaskGroups(w io.Writer, r *controller.Run, groups []outcomeGroup, grouped, details bool, section string, st style) error {
	lastHeader := ""
	for _, group := range groups {
		result := group.result
		label := nodeLabel(group.nodes, grouped)
		header := group.fleetStage + "\x00" + label
		if header != lastHeader {
			if lastHeader != "" {
				fmt.Fprintln(w)
			}
			fmt.Fprintf(w, "  %s  %s\n", st.accent(escapeControlCharacters(group.fleetStage)), formatNodeBracket(label, st))
			lastHeader = header
		}
		bullet := st.changed("•")
		switch section {
		case "failed":
			bullet = st.failed("✗")
		case "output":
			bullet = st.accent("•")
		case "unchanged":
			bullet = st.dim("·")
		}
		taskName := escapeControlCharacters(result.Task)
		var suffix string
		switch section {
		case "failed":
			statusText := escapeControlCharacters(result.Status)
			if result.Change != "" && result.Change != "unchanged" {
				statusText += ", " + escapeControlCharacters(result.Change)
			}
			suffix = "  " + st.failed("("+statusText+")")
		case "changed":
			switch {
			case result.Status == "not_checked":
				suffix = "  " + st.dim("(not checked yet)")
			case result.Change == "unknown":
				if r.Dryrun {
					suffix = "  " + st.changed("(may change)")
				} else {
					suffix = "  " + st.changed("(may have changed)")
				}
			case result.Status != "succeeded":
				suffix = "  " + st.dim("("+escapeControlCharacters(result.Status)+", "+escapeControlCharacters(result.Change)+")")
			}
		case "unchanged":
			suffix = "  " + st.dim("("+escapeControlCharacters(result.Status)+", "+escapeControlCharacters(result.Change)+")")
		}
		if result.Reason != "" {
			suffix += " — " + escapeControlCharacters(result.Reason)
		}
		fmt.Fprintf(w, "    %s %s%s\n", bullet, taskName, suffix)

		if result.Omitted != "" {
			fmt.Fprintf(w, "        %s\n", st.dim(escapeControlCharacters(result.Omitted)))
		}
		if v := result.CheckNewFile; v != nil {
			line := "check_new_file: " + escapeControlCharacters(v.Status)
			if v.Reason != "" {
				line += " — " + escapeControlCharacters(v.Reason)
			}
			if v.Status == "failed" {
				fmt.Fprintf(w, "        %s\n", st.failed(line))
			} else {
				fmt.Fprintf(w, "        %s\n", st.dim(line))
			}
			if details || v.Status == "failed" {
				commandOutput(w, *v, "          ")
			}
		}
		if result.Value != nil || result.ValueSet {
			b, _ := json.Marshal(value.Display(result.Value))
			fmt.Fprintf(w, "        %s\n", escapeControlCharacters(string(b)))
		}
		if result.PublicKey != "" {
			fmt.Fprintf(w, "        public_key: %s\n", escapeControlCharacters(result.PublicKey))
		}
		for _, name := range slices.Sorted(maps.Keys(result.ModuleOutputs)) {
			b, _ := json.Marshal(value.Display(result.ModuleOutputs[name]))
			fmt.Fprintf(w, "        %s: %s\n", escapeControlCharacters(name), escapeControlCharacters(string(b)))
		}
		if result.Diff != "" && p.diff != "" {
			writeDiffLines(w, result.Diff, "        ", st)
		}
		if details || result.Status == "failed" || r.EntryPoint == controller.RunCommandEntryPoint {
			commandOutput(w, result, "        ")
		}
		location := group.fleetStage + " / " + label
		fileChanges(w, result, "        ", p.diff == "preview", st)
		if section == "unchanged" || hasDirectoryChange(result) {
			directoryChanges(w, result, "        ", p.diff == "preview", st)
		}
		if p.diff == "all" {
			if err := p.resultDiffs(w, r, result, location); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *presentation) writeControllerFiles(w io.Writer, files []controllerFile, st style) {
	lastPath := ""
	for _, cf := range files {
		if cf.path != lastPath {
			if lastPath != "" {
				fmt.Fprintln(w)
			}
			fmt.Fprintf(w, "  %s  %s\n", st.accent(escapeControlCharacters(cf.path)), formatNodeBracket("controller machine", st))
			lastPath = cf.path
		}
		result := cf.file.Result.Safe()
		taskLabel := escapeControlCharacters(result.Task)
		if cf.file.Node != "" {
			taskLabel += " from " + escapeControlCharacters(cf.file.Node)
		}
		bullet := st.changed("•")
		suffix := ""
		if protocol.Failure(result.Status) {
			bullet = st.failed("✗")
			suffix = "  " + st.failed("("+escapeControlCharacters(result.Status)+")")
		} else if result.Change == "unchanged" {
			bullet = st.dim("·")
			suffix = "  " + st.dim("("+escapeControlCharacters(result.Status)+", "+escapeControlCharacters(result.Change)+")")
		}
		if result.Reason != "" {
			suffix += " — " + escapeControlCharacters(result.Reason)
		}
		fmt.Fprintf(w, "    %s %s%s\n", bullet, taskLabel, suffix)
		fileChanges(w, result, "        ", p.diff != "", st)
	}
}

func writeDiffLines(w io.Writer, diff, indent string, st style) {
	for _, raw := range strings.Split(strings.TrimSuffix(diff, "\n"), "\n") {
		line := escapeControlCharacters(raw)
		switch {
		case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
			fmt.Fprintln(w, indent+st.ok(line))
		case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
			fmt.Fprintln(w, indent+st.failed(line))
		case strings.HasPrefix(line, "@@"):
			fmt.Fprintln(w, indent+st.accent(line))
		default:
			fmt.Fprintln(w, indent+line)
		}
	}
}

// commandOutput prints a safe result's exit code and captured streams, marking
// text cut at the capture limit.
func commandOutput(w io.Writer, result protocol.Result, indent string) {
	if result.HTTPStatusCode != 0 {
		fmt.Fprintf(w, "%shttp_status_code: %d\n", indent, result.HTTPStatusCode)
	}
	if result.ResponseBody != "" {
		safeBody := escapeControlCharacters(strings.TrimSuffix(result.ResponseBody, "\n"))
		fmt.Fprintln(w, indent+"response_body: "+strings.ReplaceAll(safeBody, "\n", "\n"+indent))
	}
	if result.ExitCode != 0 {
		fmt.Fprintf(w, "%sexit code: %d\n", indent, result.ExitCode)
	}
	for _, text := range []string{result.Stdout, result.Stderr} {
		if text != "" {
			safeText := escapeControlCharacters(strings.TrimSuffix(text, "\n"))
			fmt.Fprintln(w, indent+strings.ReplaceAll(safeText, "\n", "\n"+indent))
		}
	}
}
