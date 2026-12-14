package main

import (
	"os"

	"mmx/internal/access"
)

// style applies ANSI SGR color sequences to already terminal-safe text when
// writing to an interactive terminal. Node-supplied text must pass through
// escapeControlCharacters before styling so remote output can never inject
// terminal control sequences.
type style struct {
	color bool
}

// styleFor enables color only when f is an interactive terminal, NO_COLOR is
// not set, and TERM is not "dumb".
func styleFor(f *os.File) style {
	if f == nil || !access.IsTerminal(int(f.Fd())) {
		return style{}
	}
	if os.Getenv("NO_COLOR") != "" {
		return style{}
	}
	if os.Getenv("TERM") == "dumb" {
		return style{}
	}
	return style{color: true}
}

func (s style) wrap(code, text string) string {
	if !s.color || text == "" {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

func (s style) heading(text string) string { return s.wrap("1", text) }
func (s style) bold(text string) string    { return s.wrap("1", text) }
func (s style) dim(text string) string     { return s.wrap("2", text) }
func (s style) ok(text string) string      { return s.wrap("32", text) }
func (s style) changed(text string) string { return s.wrap("33", text) }
func (s style) failed(text string) string  { return s.wrap("1;31", text) }
func (s style) accent(text string) string  { return s.wrap("36", text) }
