package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"mmx/internal/config"
	"mmx/internal/modules"
	"mmx/internal/release"
)

const moduleUsageCallSiteWrapWidth = 72

// moduleUsageCommand shows which modules the project's playbooks use, of which
// kind, where their files are, and every place that calls them. It is local:
// it reads the project as validate does and contacts no node.
func moduleUsageCommand(args []string) (int, error) {
	fs := flag.NewFlagSet("module-usage", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "structured output")
	only := fs.String("module", "", "show where the named module is used")
	var playbooks []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0, nil
			}
			return 4, err
		}
		if fs.NArg() == 0 {
			break
		}
		playbooks, args = append(playbooks, fs.Arg(0)), fs.Args()[1:]
	}
	if len(playbooks) > 1 {
		return 4, fmt.Errorf("module-usage takes at most one playbook name")
	}
	project, err := config.FindProject(".")
	if err != nil {
		return 4, err
	}
	if err := config.CheckOfficialExtraModulesVersion(config.OfficialExtraModulesDirectory()); err != nil {
		return 4, err
	}
	usage, err := config.ModuleUsageOf(project, playbooks)
	if err != nil {
		return 4, err
	}
	if *only != "" {
		var kept []config.UsedModule
		for _, m := range usage.Modules {
			if m.Name == *only {
				kept = append(kept, m)
			}
		}
		if len(kept) == 0 {
			return 4, fmt.Errorf("no node task calls the module %s", *only)
		}
		usage = config.ModuleUsage{Modules: kept}
	}
	if *asJSON {
		return encode(struct {
			SchemaVersion int `json:"schema_version"`
			config.ModuleUsage
		}{1, usage})
	}
	if err := writeModuleUsage(os.Stdout, usage, styleFor(os.Stdout)); err != nil {
		return 4, err
	}
	return 0, nil
}

func writeModuleUsage(out io.Writer, usage config.ModuleUsage, st style) error {
	if !st.color {
		out = terminalSafe(out)
	}
	w := bufio.NewWriter(out)
	groups := []struct {
		title string
		kinds []string
	}{
		{"Core modules (built into MMX)", []string{modules.KindCore}},
		{"Official extra modules (Starlark, shipped with MMX " + release.Version + ")", []string{modules.KindOfficialExtra}},
		{"The project's own modules", []string{modules.KindProjectStarlark, modules.KindProjectExecutable}},
	}
	first := true
	hasUncheckedExecutable := false
	for _, group := range groups {
		var matched []config.UsedModule
		for _, m := range usage.Modules {
			if slices.Contains(group.kinds, m.Kind) {
				matched = append(matched, m)
			}
		}
		if len(matched) == 0 {
			continue
		}
		if !first {
			fmt.Fprintln(w)
		}
		first = false
		fmt.Fprintln(w, st.heading(group.title))
		table := tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)
		for _, m := range matched {
			places := make([]string, len(m.Calls))
			for i, call := range m.Calls {
				places[i] = escapeControlCharacters(call.Place())
			}
			wrapped := wrapCommaList(places, moduleUsageCallSiteWrapWidth)
			switch m.Kind {
			case modules.KindCore, modules.KindOfficialExtra:
				fmt.Fprintf(table, "  %s\t%s\n", escapeControlCharacters(m.Name), wrapped[0])
				for _, line := range wrapped[1:] {
					fmt.Fprintf(table, "  \t%s\n", line)
				}
			default:
				kind := "Starlark"
				if m.Kind == modules.KindProjectExecutable {
					kind = "executable (" + escapeControlCharacters(m.Interpreter) + ")"
					if !m.DryrunCheckedByMMX {
						kind += " *"
						hasUncheckedExecutable = true
					}
				}
				fmt.Fprintf(table, "  %s\t%s   %s\n", escapeControlCharacters(m.Name), escapeControlCharacters(m.Directory), kind)
				for _, line := range wrapped {
					fmt.Fprintf(table, "  \t%s\n", line)
				}
			}
		}
		if err := table.Flush(); err != nil {
			return err
		}
	}
	if hasUncheckedExecutable {
		fmt.Fprintln(w, "\n"+st.dim("* MMX cannot check the executable module's dryrun: MMX cannot see what the executable changes, so the module itself must keep the dryrun promise."))
	}
	if len(usage.NotUsed) > 0 {
		fmt.Fprintf(w, "\n%s %s\n", st.heading("The project's own modules that no node task calls:"), escapeControlCharacters(strings.Join(usage.NotUsed, ", ")))
	}
	return w.Flush()
}

// wrapCommaList joins items with ", " and wraps onto continuation lines when
// adding an item would exceed width, keeping a trailing comma on wrapped lines.
func wrapCommaList(items []string, width int) []string {
	if len(items) == 0 {
		return []string{""}
	}
	var lines []string
	current := items[0]
	for _, item := range items[1:] {
		if len(current)+2+len(item) > width {
			lines = append(lines, current+",")
			current = item
		} else {
			current += ", " + item
		}
	}
	lines = append(lines, current)
	return lines
}
