package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"

	"mmx/internal/config"
)

// nodesView is mmx nodes: every inventory node and group, and each fleet stage's
// selection after the limit, taken from the inspection explain and run use.
type nodesView struct {
	SchemaVersion int    `json:"schema_version"`
	Playbook      string `json:"playbook,omitempty"`
	// Inventory is the inventory's name, as in the results of a run.
	Inventory     string              `json:"inventory"`
	InventoryFile string              `json:"inventory_file"`
	Limit         []string            `json:"limit,omitempty"`
	Nodes         []nodeRow           `json:"nodes"`
	Groups        map[string][]string `json:"groups"`
	FleetStages   []fleetStageRow     `json:"fleet_stages,omitempty"`

	OnlyFleetStages []string            `json:"only_fleet_stages,omitempty"`
	HelperNodes     []config.HelperNode `json:"helper_nodes,omitempty"`
}
type nodeRow struct {
	Name    string   `json:"name"`
	Address string   `json:"address"`
	User    string   `json:"ssh_user,omitempty"`
	Groups  []string `json:"groups,omitempty"`
}
type fleetStageRow struct {
	FleetStage string   `json:"fleet_stage"`
	Selection  any      `json:"selection"`
	Runtime    bool     `json:"resolved_during_run,omitempty"`
	Nodes      []string `json:"nodes,omitempty"`
	LeftOut    []string `json:"left_out,omitempty"`

	ExceptNodes              any  `json:"except_nodes,omitempty"`
	LeftOutByOnlyFleetStages bool `json:"left_out_by_only_fleet_stages,omitempty"`
	// LeftOutBecauseItSelectsNoNodes: its own selection is empty, and
	// skip_when_no_nodes_are_selected leaves it out of the run.
	LeftOutBecauseItSelectsNoNodes bool `json:"left_out_because_it_selects_no_nodes,omitempty"`
	// NarrowedByWhen: a when, of the fleet stage or of its for_each_node
	// loop, is checked for each node during the run.
	NarrowedByWhen bool `json:"narrowed_during_run_by_when,omitempty"`
}

func newNodesView(playbook string, inv config.Inventory, inspection config.Inspection) nodesView {
	view := nodesView{SchemaVersion: 1, Playbook: playbook, Inventory: inv.Name, InventoryFile: inv.Path, Limit: inspection.Limit, OnlyFleetStages: inspection.OnlyFleetStages, Groups: map[string][]string{}}
	for name, group := range inv.Groups {
		view.Groups[name] = group.Nodes
	}
	for name, h := range inv.Nodes {
		view.Nodes = append(view.Nodes, nodeRow{Name: name, Address: h.Address, User: h.User, Groups: config.NodeGroups(inv, name)})
	}
	sort.Slice(view.Nodes, func(i, j int) bool { return view.Nodes[i].Name < view.Nodes[j].Name })
	for _, fleetStage := range inspection.FleetStages {
		// A for_each_node loop is shown through its iterations' fleet stages;
		// one that selects no nodes has none, so it is shown itself.
		if fleetStage.ForEachNodeLoop && !fleetStage.LeftOutBecauseItSelectsNoNodes {
			continue
		}
		view.FleetStages = append(view.FleetStages, fleetStageRow{FleetStage: fleetStage.Path, Selection: fleetStage.Selection, Runtime: fleetStage.Runtime, Nodes: fleetStage.Nodes, LeftOut: fleetStage.LeftOut, ExceptNodes: fleetStage.ExceptNodes, LeftOutByOnlyFleetStages: fleetStage.LeftOutByOnlyFleetStages, LeftOutBecauseItSelectsNoNodes: fleetStage.LeftOutBecauseItSelectsNoNodes, NarrowedByWhen: fleetStage.NarrowedByWhen})
	}
	view.HelperNodes = inspection.HelperNodes
	return view
}

// showNodes prints the view. Summary output, the automatic choice above ten
// nodes, gives counts per group and fleet stage instead of node lists.
func showNodes(out io.Writer, view nodesView, mode string, asJSON bool, styles ...style) (int, error) {
	if asJSON {
		return encode(view)
	}
	var st style
	if len(styles) > 0 {
		st = styles[0]
	}
	if !st.color {
		out = terminalSafe(out)
	}
	if mode == "auto" {
		mode = "nodes"
		if len(view.Nodes) > 10 {
			mode = "summary"
		}
	}
	list := func(nodes []string) string {
		if mode == "summary" {
			return nodeCount(len(nodes))
		}
		return strings.Join(nodes, ", ")
	}
	if view.Playbook != "" {
		fmt.Fprintf(out, "Playbook: %s   ", escapeControlCharacters(view.Playbook))
	}
	fmt.Fprintf(out, "Inventory: %s (%s, %s)\n", escapeControlCharacters(view.Inventory), escapeControlCharacters(displayPath(view.InventoryFile)), nodeCount(len(view.Nodes)))
	if len(view.Limit) > 0 {
		fmt.Fprintf(out, "Limit: %s\n", escapeControlCharacters(strings.Join(view.Limit, ",")))
	}
	if len(view.OnlyFleetStages) > 0 {
		fmt.Fprintf(out, "Only fleet stages: %s\n", escapeControlCharacters(strings.Join(view.OnlyFleetStages, ",")))
	}
	if mode != "summary" {
		fmt.Fprintln(out, "\n"+st.heading("Nodes"))
		w := tabwriter.NewWriter(out, 0, 0, 3, ' ', 0)
		for _, h := range view.Nodes {
			user := h.User
			if user == "" {
				user = "-"
			}
			fmt.Fprintf(w, "  %s\t%s\t%s\t%s\n", escapeControlCharacters(h.Name), escapeControlCharacters(h.Address), escapeControlCharacters(user), escapeControlCharacters(strings.Join(h.Groups, ", ")))
		}
		if err := w.Flush(); err != nil {
			return 0, err
		}
	}
	if len(view.Groups) > 0 {
		fmt.Fprintln(out, "\n"+st.heading("Groups"))
		w := tabwriter.NewWriter(out, 0, 0, 3, ' ', 0)
		names := make([]string, 0, len(view.Groups))
		for name := range view.Groups {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			fmt.Fprintf(w, "  %s\t%s\n", escapeControlCharacters(name), escapeControlCharacters(list(view.Groups[name])))
		}
		if err := w.Flush(); err != nil {
			return 0, err
		}
	}
	if len(view.FleetStages) == 0 {
		return 0, nil
	}
	heading := "Fleet stages"
	if len(view.Limit) > 0 {
		heading += " (limit applied)"
	}
	fmt.Fprintln(out, "\n"+st.heading(heading))
	var buf bytes.Buffer
	w := tabwriter.NewWriter(&buf, 0, 0, 3, ' ', 0)
	leftOut := make([]bool, len(view.FleetStages))
	for i, fleetStage := range view.FleetStages {
		selected := list(fleetStage.Nodes)
		written := selector(fleetStage.Selection)
		if fleetStage.ExceptNodes != nil {
			written += " except " + selector(fleetStage.ExceptNodes)
		}
		switch {
		case fleetStage.LeftOutByOnlyFleetStages:
			selected = "none; left out by --only-fleet-stages"
			leftOut[i] = true
		case fleetStage.Runtime:
			selected = "resolved during the run"
		case fleetStage.LeftOutBecauseItSelectsNoNodes:
			selected = "none; " + selectsNoNodes
			leftOut[i] = true
		case len(fleetStage.Nodes) == 0:
			selected = "none; left out by the limit"
			leftOut[i] = true
		}
		if fleetStage.NarrowedByWhen {
			selected += "; narrowed during the run by `when`"
		}
		fmt.Fprintf(w, "  %s\t%s\t→ %s\n", escapeControlCharacters(fleetStage.FleetStage), escapeControlCharacters(written), escapeControlCharacters(selected))
	}
	w.Flush()
	for i, line := range strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n") {
		if i < len(leftOut) && leftOut[i] {
			line = st.dim(line)
		}
		if _, err := fmt.Fprintln(out, line); err != nil {
			return 0, err
		}
	}
	showHelperNodes(out, view.HelperNodes, st)
	return 0, nil
}

// showHelperNodes lists the nodes outside the limit that kept for_each_node
// iterations work on, with those fleet stages. nodes, explain, dryrun, and
// run print it before any connection.
func showHelperNodes(out io.Writer, helpers []config.HelperNode, styles ...style) {
	if len(helpers) == 0 {
		return
	}
	var st style
	if len(styles) > 0 {
		st = styles[0]
	}
	fmt.Fprintln(out, "\n"+st.heading("Nodes outside --limit that help selected nodes"))
	w := tabwriter.NewWriter(out, 0, 0, 3, ' ', 0)
	for _, helper := range helpers {
		fmt.Fprintf(w, "  %s\t%s\n", escapeControlCharacters(helper.Node), escapeControlCharacters(strings.Join(helper.FleetStages, ", ")))
	}
	w.Flush()
}

// selector shows a written nodes field: a name, a reference, or a list.
func selector(v any) string {
	if v == nil {
		return "-"
	}
	if list, ok := v.([]any); ok {
		names := make([]string, len(list))
		for i, name := range list {
			names[i] = fmt.Sprint(name)
		}
		return strings.Join(names, ", ")
	}
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func nodeCount(n int) string {
	if n == 1 {
		return "1 node"
	}
	return fmt.Sprintf("%d nodes", n)
}

// displayPath shows a path relative to the current directory when it can.
func displayPath(path string) string {
	if dir, err := os.Getwd(); err == nil {
		if rel, err := filepath.Rel(dir, path); err == nil {
			return rel
		}
	}
	return path
}
