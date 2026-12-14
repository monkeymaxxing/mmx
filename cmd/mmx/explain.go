package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"mmx/internal/config"
	"mmx/internal/modules"
)

func explain(w io.Writer, view config.Inspection, styles ...style) error {
	var st style
	if len(styles) > 0 {
		st = styles[0]
	}
	if !st.color {
		w = terminalSafe(w)
	}
	buffer := bufio.NewWriter(w)
	w = buffer
	fmt.Fprintf(w, "%s\n", st.heading("Project "+escapeControlCharacters(view.Project)))
	if len(view.Limit) > 0 {
		fmt.Fprintf(w, "%s\n", st.dim("Limit "+escapeControlCharacters(strings.Join(view.Limit, ","))))
	}
	if len(view.OnlyFleetStages) > 0 {
		fmt.Fprintf(w, "%s\n", st.dim("Only fleet stages "+escapeControlCharacters(strings.Join(view.OnlyFleetStages, ","))))
	}
	for _, v := range view.CommandLineVars {
		fmt.Fprintf(w, "Command-line variable %s = %s\n", st.bold(escapeControlCharacters(v.Field)), formatExplainValue(v.Value))
		fmt.Fprintf(w, "  %s\n", st.dim("from "+escapeControlCharacters(v.Source.String())))
	}
	for _, fleetStage := range view.FleetStages {
		var nodes string
		switch {
		case fleetStage.LeftOutByOnlyFleetStages:
			nodes = st.dim("not selected; left out by --only-fleet-stages")
		case fleetStage.Runtime:
			b, _ := json.Marshal(fleetStage.Selection)
			nodes = st.dim("node selection resolved during the run: ") + escapeControlCharacters(string(b))
		case fleetStage.LeftOutBecauseItSelectsNoNodes:
			nodes = st.dim("not selected; " + selectsNoNodes)
		case len(fleetStage.Nodes) == 0:
			nodes = st.dim("not selected; left out by the limit")
		default:
			nodes = st.accent(escapeControlCharacters(strings.Join(fleetStage.Nodes, ", ")))
		}
		if fleetStage.ForEachNodeLoop {
			nodes = "for each node: " + nodes
		}
		fmt.Fprintf(w, "\n%s → %s\n", st.bold(escapeControlCharacters(fleetStage.Path)), nodes)
		hasMeta := false
		if fleetStage.Condition != nil {
			condition, _ := json.Marshal(fleetStage.Condition)
			fmt.Fprintf(w, "  when: %s\n", escapeControlCharacters(string(condition)))
			hasMeta = true
		}
		if limit := string(fleetStage.MaxNodesAtOnce); limit != "" {
			if fleetStage.ResolvedMaxNodesAtOnce != nil && strings.HasSuffix(limit, "%") {
				limit += fmt.Sprintf(" = %d of %s", *fleetStage.ResolvedMaxNodesAtOnce, nodeCount(len(fleetStage.Nodes)))
			}
			fmt.Fprintf(w, "  max_nodes_at_once: %s\n", escapeControlCharacters(limit))
			hasMeta = true
		}
		if allowance := string(fleetStage.FailedNodesAllowed); allowance != "" {
			if fleetStage.AllowedFailures != nil && strings.HasSuffix(allowance, "%") {
				allowance += fmt.Sprintf(" = %d of %s", *fleetStage.AllowedFailures, nodeCount(len(fleetStage.Nodes)))
			}
			fmt.Fprintf(w, "  failed_nodes_allowed: %s\n", escapeControlCharacters(allowance))
			hasMeta = true
		}
		for taskIdx, task := range fleetStage.NodeTasks {
			if taskIdx > 0 || hasMeta {
				fmt.Fprintln(w)
			}
			action := task.Action
			if label := moduleKindLabels[task.ModuleKind]; label != "" {
				action += " (" + label + ")"
			}
			fmt.Fprintf(w, "  %s / %s: %s %s\n",
				st.accent(escapeControlCharacters(task.Node)),
				st.bold(escapeControlCharacters(task.Path)),
				escapeControlCharacters(action),
				st.dim("("+escapeControlCharacters(task.Status)+")"))
			fmt.Fprintf(w, "    %s\n", st.dim("at "+escapeControlCharacters(task.Source.String())))
			for _, arg := range append(append([]config.Argument{}, task.Arguments...), task.Timing...) {
				var valueText string
				switch arg.Status {
				case "condition":
					valueText = formatExplainValue(arg.Reference)
				case "secret":
					// A vault secret has a name; a secret output from another
					// node has only its reference.
					secretText := "secret: " + strings.Join(arg.Secrets, ", ")
					if len(arg.Secrets) == 0 {
						secretText = fmt.Sprint("secret: ", arg.Reference)
					}
					valueText = st.changed(truncateExplainText(escapeControlCharacters(secretText), 240))
				case "runtime", "conditional", "skipped":
					valueText = st.dim(escapeControlCharacters(arg.Status + " (not evaluated)"))
				default:
					valueText = formatExplainValue(arg.Value)
				}
				fmt.Fprintf(w, "    %s = %s\n", escapeControlCharacters(arg.Field), valueText)
				fmt.Fprintf(w, "      %s\n", st.dim("from "+escapeControlCharacters(arg.Source.String())))
				seen := map[config.Location]bool{arg.Source: true}
				for _, at := range arg.Origins {
					if at != (config.Location{}) && !seen[at] {
						fmt.Fprintf(w, "      %s\n", st.dim("value from "+escapeControlCharacters(at.String())))
						seen[at] = true
					}
				}
				if arg.Reference != nil && (arg.Status == "runtime" || arg.Status == "conditional" || arg.Status == "skipped") {
					fmt.Fprintf(w, "      %s\n", st.dim("reference "+formatExplainValue(arg.Reference)))
				}
			}
			for _, rendered := range task.RenderedTemplates {
				if rendered.Text == nil {
					fmt.Fprintf(w, "    %s, not rendered by mmx explain: %s\n", escapeControlCharacters(rendered.Field), escapeControlCharacters(rendered.NotRenderedBecause))
					continue
				}
				fmt.Fprintf(w, "    %s, rendered%s:\n", escapeControlCharacters(rendered.Field), escapeControlCharacters(forNode(task.Node)))
				lines := strings.Split(strings.TrimSuffix(*rendered.Text, "\n"), "\n")
				if *rendered.Text == "" {
					lines = []string{"(empty)"}
				}
				for _, line := range lines {
					fmt.Fprintln(w, strings.TrimRight("      "+escapeControlCharacters(line), " "))
				}
			}
			for _, expanded := range task.ExpandedInventoryGroupRules {
				fmt.Fprintf(w, "    %s%s, with one rule for each node of each from_inventory_group:\n", escapeControlCharacters(expanded.Field), escapeControlCharacters(forNode(task.Node)))
				for _, rule := range expanded.Rules {
					b, _ := json.Marshal(rule)
					fmt.Fprintf(w, "      %s\n", escapeControlCharacters(string(b)))
				}
			}
		}
		for i, file := range fleetStage.SaveOnControllerMachine {
			if i > 0 || len(fleetStage.NodeTasks) > 0 || hasMeta {
				fmt.Fprintln(w)
			}
			from := "the output " + file.Output
			if file.Template != "" {
				from = fmt.Sprintf("the template %s (%s)", file.Template, file.TemplateFile)
			}
			fmt.Fprintf(w, "  %s: writes on the controller machine from %s, permissions_mode %s\n", st.bold(config.ControllerMachineFileField(i)), escapeControlCharacters(from), escapeControlCharacters(file.PermissionsMode))
			fmt.Fprintf(w, "    %s\n", st.dim("at "+escapeControlCharacters(file.Source.String())))
			for _, saved := range file.Files {
				if saved.Node != "" {
					fmt.Fprintf(w, "    %s: %s\n", st.accent(escapeControlCharacters(saved.Node)), escapeControlCharacters(saved.File))
				} else {
					fmt.Fprintf(w, "    %s\n", escapeControlCharacters(saved.File))
				}
			}
			if file.FilesResolvedDuringRun {
				path, _ := json.Marshal(file.Path)
				fmt.Fprintf(w, "    files resolved during the run, from the path %s\n", escapeControlCharacters(string(path)))
			}
			if file.SecretReadableByGroup {
				fmt.Fprintf(w, "    secret_readable_by_group: true\n")
			}
			if file.DangerouslyLetEveryAccountReadSecret {
				fmt.Fprintf(w, "    dangerously_let_every_account_read_secret: true\n")
			}
		}
	}
	showHelperNodes(w, view.HelperNodes, st)
	return buffer.Flush()
}

// formatExplainValue formats an argument or reference value for human explain
// output: plain single-line strings print unquoted, while empty, multi-line,
// whitespace-padded strings and structured maps/lists stay compact JSON.
func formatExplainValue(v any) string {
	var text string
	if s, ok := v.(string); ok && isPlainExplainString(s) {
		text = escapeControlCharacters(s)
	} else {
		b, _ := json.Marshal(v)
		text = escapeControlCharacters(string(b))
	}
	return truncateExplainText(text, 240)
}

func isPlainExplainString(s string) bool {
	if s == "" || strings.TrimSpace(s) != s {
		return false
	}
	return !strings.ContainsAny(s, "\n\r\t")
}

func truncateExplainText(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit - 3
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}

// forNode names the node that a rendered view is for; a node selected during
// the run has no name yet.
func forNode(node string) string {
	if node == "" {
		return ""
	}
	return " for " + node
}

// moduleKindLabels name the kind beside a node task whose module is not core.
var moduleKindLabels = map[string]string{
	modules.KindOfficialExtra:     "official extra",
	modules.KindProjectStarlark:   "project's own, Starlark",
	modules.KindProjectExecutable: "project's own, executable",
}
