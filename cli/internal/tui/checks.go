package tui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	v1 "aviary/api/v1"
	"github.com/charmbracelet/x/ansi"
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
}

// checking is a check, whose check and err are set once done is closed.
type checking struct {
	done    chan struct{}
	checked v1.Check
	err     error
}

// checkAll begins the checks of what the space holds.
func checkAll(e *env, h held) *checks {
	c := &checks{of: map[string]*checking{}}
	begin := func(id string, check func(ctx context.Context) (v1.Check, error)) {
		one := &checking{done: make(chan struct{})}
		c.of[id] = one
		go func() {
			defer close(one.done)
			ctx, cancel := context.WithTimeout(e.ctx, checkWait)
			defer cancel()
			one.checked, one.err = check(ctx)
		}()
	}
	for _, provider := range h.providers {
		begin(provider.ID, func(ctx context.Context) (v1.Check, error) { return e.api.CheckProvider(ctx, provider) })
	}
	for _, server := range h.servers {
		if server.Transport == v1.TransportHTTP {
			begin(server.ID, func(ctx context.Context) (v1.Check, error) { return e.api.CheckMcpServer(ctx, server) })
		}
	}
	return c
}

// result waits for the check of the ID and returns it. It reports false if
// there is no check of the ID.
func (c *checks) result(id string) (v1.Check, error, bool) {
	one := c.of[id]
	if one == nil {
		return v1.Check{}, nil, false
	}
	<-one.done
	return one.checked, one.err, true
}

// label says in short what the check of the ID found: whether the endpoint
// answered, and how many of the items it lists, or, in amber, that it lists
// none, and why where it refused to.
func (c *checks) label(id, item string) string {
	checked, err, found := c.result(id)
	switch {
	case !found:
		return ""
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
