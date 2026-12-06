package tui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	v1 "aviary/api/v1"
)

// checkWait is how long a check of a model provider or an MCP server may
// take.
const checkWait = 15 * time.Second

// checks are the checks of a space's model providers and MCP servers at
// URLs, which begin together, each told when it ends.
type checks struct {
	// of is the check of each provider and server by ID. It does not change
	// once the checks begin.
	of map[string]*checking
	// ends takes the ID of each check as it ends. pending counts the ends
	// that the screen has not read, and ended those that it has: a form binds
	// its options to ended, which changes as a check ends.
	ends    chan string
	pending int
	ended   int
}

// checking is a check, whose check and err are set once done is closed.
type checking struct {
	done    chan struct{}
	checked v1.Check
	err     error
}

// checkEnded tells a screen that one of its checks ended.
type checkEnded struct{}

// checkProvider checks the provider within the time that a check may take.
func checkProvider(e *env, provider v1.Provider) (v1.Check, error) {
	ctx, cancel := context.WithTimeout(e.ctx, checkWait)
	defer cancel()
	return e.api.CheckProvider(ctx, provider)
}

// checkServer checks the MCP server within the time that a check may take.
func checkServer(e *env, server v1.McpServer) (v1.Check, error) {
	ctx, cancel := context.WithTimeout(e.ctx, checkWait)
	defer cancel()
	return e.api.CheckMcpServer(ctx, server)
}

// checkAll begins the checks of what the space holds.
func checkAll(e *env, h held) *checks {
	c := &checks{of: map[string]*checking{}, ends: make(chan string, len(h.providers)+len(h.servers))}
	begin := func(id string, check func() (v1.Check, error)) {
		one := &checking{done: make(chan struct{})}
		c.of[id] = one
		c.pending++
		go func() {
			one.checked, one.err = check()
			close(one.done)
			c.ends <- id
		}()
	}
	for _, provider := range h.providers {
		begin(provider.ID, func() (v1.Check, error) { return checkProvider(e, provider) })
	}
	for _, server := range h.servers {
		if server.Transport == v1.TransportHTTP {
			begin(server.ID, func() (v1.Check, error) { return checkServer(e, server) })
		}
	}
	return c
}

// wait returns the command that gives the screen checkEnded when the next
// check ends, or nil if none is left.
func (c *checks) wait(to screen) tea.Cmd {
	if c == nil || c.pending == 0 {
		return nil
	}
	return func() tea.Msg {
		<-c.ends
		return toMsg{to, checkEnded{}}
	}
}

// took notes a check that ended, of which the screen was told, and returns
// the command that waits for the next.
func (c *checks) took(to screen) tea.Cmd {
	c.pending--
	c.ended++
	return c.wait(to)
}

// result returns the check of the ID if it has ended. It reports whether
// there is a check of the ID, and whether it has ended.
func (c *checks) result(id string) (checked v1.Check, err error, found, done bool) {
	one := c.of[id]
	if one == nil {
		return v1.Check{}, nil, false, false
	}
	select {
	case <-one.done:
		return one.checked, one.err, true, true
	default:
		return v1.Check{}, nil, true, false
	}
}

// label says in short what the check of the ID found: whether the endpoint
// answered, and how many of the items it lists, or, in amber, that it lists
// none, and why where it refused to.
func (c *checks) label(id, item string) string {
	checked, err, found, done := c.result(id)
	switch {
	case !found:
		return ""
	case !done:
		return mutedStyle.Render("checking…")
	case err != nil:
		return mutedStyle.Render("? not checked")
	case !checked.Reached:
		return errorStyle.Render("✗ not reached")
	}
	if listed := listedOf(checked, item); len(listed) > 0 {
		return goodStyle.Render("✓ " + counted(len(listed), item))
	}
	warning := "⚠ no " + item + "s"
	if refusal := refusalShown(checked); refusal != "" {
		warning += ": " + refusal
	}
	return goodStyle.Render("✓ reached") + "  " + warnStyle.Render(warning)
}

// checkStatus says in few words what a check found, for a column of a table.
func checkStatus(checked v1.Check, err error, item string) string {
	switch {
	case err != nil:
		return mutedStyle.Render("? not checked")
	case !checked.Reached:
		return errorStyle.Render("✗ not reached")
	}
	if listed := listedOf(checked, item); len(listed) > 0 {
		return goodStyle.Render("✓ " + counted(len(listed), item))
	}
	if checked.Status != 0 && checked.Status != http.StatusOK {
		return warnStyle.Render(fmt.Sprintf("⚠ %d", checked.Status))
	}
	return warnStyle.Render("⚠ no " + item + "s")
}

// refusalShown says in short why an endpoint that answered listed nothing:
// its status where it was not a success, or else the reason, and what it
// said.
func refusalShown(checked v1.Check) string {
	shown := checked.Reason
	if checked.Status != 0 && checked.Status != http.StatusOK {
		shown = fmt.Sprintf("%d %s", checked.Status, http.StatusText(checked.Status))
	}
	if checked.Message != "" {
		shown += ", " + checked.Message
	}
	return shown
}

// listedOf returns what the check listed of the items, models or tools.
func listedOf(checked v1.Check, item string) []string {
	if item == "tool" {
		return checked.Tools
	}
	return checked.Models
}

// said shows what a check found, a line each: whether the endpoint answered,
// in green, or not, in red, and, in amber, that it listed nothing, with why
// and what it said where it refused to, wrapped to width cells. It reports
// whether the endpoint answered. err is that of the check, of which only a
// time out is shown: other errors are the request's to fix.
func said(checked v1.Check, err error, item string, width int) (string, bool, error) {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return errorStyle.Render("✗ Not checked: the check did not end in " + checkWait.String() + "."), false, nil
	case err != nil:
		return "", false, err
	case !checked.Reached:
		return errorStyle.Render("✗ Not reached: " + checked.Reason + "."), false, nil
	}
	if listed := listedOf(checked, item); len(listed) > 0 {
		return goodStyle.Render("✓ Reached: it lists " + counted(len(listed), item) + "."), true, nil
	}
	warning := "⚠ It lists no " + item + "s."
	if checked.Reason != "" {
		warning = "⚠ It lists no " + item + "s: " + checked.Reason + "."
	}
	lines := []string{goodStyle.Render("✓ Reached."), warnStyle.Render(warning)}
	if checked.Message != "" {
		text := `It said: "` + checked.Message + `"`
		if width > 2 {
			text = ansi.Wrap(text, width-2, "")
		}
		for _, line := range strings.Split(text, "\n") {
			lines = append(lines, warnStyle.Render("  "+line))
		}
	}
	return strings.Join(lines, "\n"), true, nil
}

// counted returns a count of things, such as "1 model" or "12 tools".
func counted(n int, thing string) string {
	if n == 1 {
		return "1 " + thing
	}
	return fmt.Sprintf("%d %ss", n, thing)
}
