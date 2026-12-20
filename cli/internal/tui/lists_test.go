package tui

import (
	"context"
	"image/color"
	"net/http"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/google/uuid"

	v1 "aviary/api/v1"
)

// A filter narrows a list to the rows whose names have the text, esc clears
// it, and enter opens the row that is left.
func TestFilteringAList(t *testing.T) {
	responses := installation()
	writer := v1.Agent{ID: "a2", Space: "team-a", Name: "Writer", Harness: "opencode", Provider: "p1", Model: "small"}
	responses["GET /v1/agents?space=team-a"] = v1.Agents{Agents: []v1.Agent{reviewer, writer}}
	sessions(responses)
	responses["GET /v1/agents/a2"] = writer
	responses["GET /v1/agents/a2/sessions?limit=50&order=active"] = v1.Sessions{}
	_, api := serve(t, responses)
	a := open(t, api, "team-a")
	press(t, a, "a")
	shows(t, a, "reviewer", "Writer")

	press(t, a, "/")
	typing(t, a, "WRI")
	shows(t, a, "/ WRI", "Writer")
	if strings.Contains(screenOf(a), "reviewer") {
		t.Errorf("a row that does not match is listed:\n%s", screenOf(a))
	}
	// Keys that quit or go back are typed in the filter.
	typing(t, a, "q")
	shows(t, a, "No match.")
	press(t, a, "esc")
	shows(t, a, "reviewer", "Writer")
	if strings.Contains(screenOf(a), "/ WRI") {
		t.Errorf("the filter is shown after esc:\n%s", screenOf(a))
	}

	press(t, a, "/")
	typing(t, a, "wri")
	press(t, a, "enter")
	shows(t, a, "Writer", "Sessions")
}

// A provider or MCP server list fills a status column as the checks end.
func TestTheStatusOfProvidersAndServers(t *testing.T) {
	responses := installation()
	responses["POST /v1/mcp-servers/check"] = v1.Check{Reached: true, Status: http.StatusUnauthorized}
	responses["GET /v1/mcp-servers?space=team-a"] = v1.McpServers{McpServers: []v1.McpServer{docs,
		{ID: "m2", Space: "team-a", Name: "local", Transport: v1.TransportStdio, Command: "uvx"}}}
	_, api := serve(t, responses)
	a := open(t, api, "team-a")
	press(t, a, "p")
	shows(t, a, "Status", "✓ 2 models")
	press(t, a, "esc", "m")
	shows(t, a, "⚠ 401", "stdio")

	responses["POST /v1/providers/check"] = v1.Check{Reached: false, Reason: "refused"}
	press(t, a, "esc", "p", "r")
	shows(t, a, "✗ not reached")
}

// A check page tells what it will save.
func TestACheckPageTellsWhatItSaves(t *testing.T) {
	_, api := serve(t, installation())
	a := open(t, api, "team-a")
	press(t, a, "p", "n")
	typing(t, a, "gateway")
	press(t, a, "enter")
	typing(t, a, "https://gw.example.com/v1")
	press(t, a, "enter", "enter", "enter")
	shows(t, a, "Will save", "gateway", "https://gw.example.com/v1", "no key")
}

// The call screen gives the agent's address, a curl command and a program.
func TestCallingAnAgent(t *testing.T) {
	_, api := serve(t, installation())
	a := open(t, api, "team-a")
	press(t, a, "a", "c")
	shows(t, a, "/a2a/agents/a1/message:send", "A2A-Version: 1.0", "Authorization: Bearer", "a2a-sdk", "create_client")
	call := a.top().(*callScreen)
	command := call.curl()
	_, rest, _ := strings.Cut(command, `"messageId": "`)
	id, _, _ := strings.Cut(rest, `"`)
	if uuid.Validate(id) != nil || call.curl() != command {
		t.Fatalf("expected a fixed message ID in %s", command)
	}
	if newCall(call.env, call.agent).curl() == command {
		t.Error("another example reused the same message ID")
	}
	_, cmd := a.Update(pressOf("y"))
	if cmd == nil {
		t.Error("y does not copy the command")
	}
}

// The home screen counts the agents of each space, and a space lists its
// newest sessions, which open their conversation.
func TestAgentCountsAndRecentSessions(t *testing.T) {
	responses := installation()
	sessions(responses)
	responses["GET /v1/spaces/team-a/sessions?limit=5&order=active"] = responses["GET /v1/agents/a1/sessions?limit=50&order=active"]
	_, api := serve(t, responses)
	a := open(t, api, "")
	shows(t, a, "Agents")
	for _, line := range strings.Split(screenOf(a), "\n") {
		if strings.Contains(line, "team-a") && !strings.Contains(line, " 1 ") {
			t.Errorf("team-a does not show its agent count: %q", line)
		}
	}
	press(t, a, "down", "enter")
	shows(t, a, "Recent sessions", "reviewer", "Review the release notes", "failed", "just now")
	press(t, a, "down", "down", "down", "down", "down", "enter")
	shows(t, a, "reviewer · Review the release notes")
}

// Only the home screen has the logo, and only where the terminal has the
// rows for it.
func TestTheLogoIsOnTheHomeScreen(t *testing.T) {
	_, api := serve(t, installation())
	a := open(t, api, "")
	shows(t, a, "█████╗")
	_, cmd := a.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	settle(t, a, cmd)
	if strings.Contains(screenOf(a), "█████╗") {
		t.Errorf("the logo is shown in 24 rows:\n%s", screenOf(a))
	}
	_, cmd = a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	settle(t, a, cmd)
	press(t, a, "down", "enter")
	if strings.Contains(screenOf(a), "█████╗") {
		t.Errorf("the logo is shown in a space:\n%s", screenOf(a))
	}
}

// The palette follows the terminal's background.
func TestThePaletteFollowsTheBackground(t *testing.T) {
	t.Cleanup(func() { applyPalette(true) })
	_, api := serve(t, installation())
	a := open(t, api, "")
	darkSky := sky
	a.Update(tea.BackgroundColorMsg{Color: color.White})
	if dark || sky == darkSky {
		t.Error("the palette stays dark on a light background")
	}
	if _, ok := sky.(color.Color); !ok || titleStyle.GetForeground() != sky {
		t.Error("the styles do not take the light palette")
	}
	a.Update(tea.BackgroundColorMsg{Color: color.Black})
	if !dark || sky != darkSky {
		t.Error("the palette does not return to the dark one")
	}
}

// A check that has not ended is labeled as going on, and tells its screen as
// it ends.
func TestChecksTellAsTheyEnd(t *testing.T) {
	responses := installation()
	responses["POST /v1/providers/check"] = func(string) any {
		time.Sleep(50 * time.Millisecond)
		return v1.Check{Reached: true, Status: http.StatusOK, Models: []string{"big"}}
	}
	_, api := serve(t, responses)
	e := &env{ctx: context.Background(), api: api}
	c := checkAll(e, held{providers: []v1.Provider{models}})
	if label := ansi.Strip(c.label("p1", "model")); label != "checking…" {
		t.Errorf("label = %q, want checking…", label)
	}
	to := newHelp(nil)
	msg := c.wait(to)()
	if told, ok := msg.(toMsg); !ok || told.to != screen(to) || told.msg != (checkEnded{}) {
		t.Fatalf("msg = %#v, want the end of the check for the screen", msg)
	}
	if cmd := c.took(to); cmd != nil || c.ended != 1 {
		t.Errorf("took = %v, ended = %d, want no more waiting and 1 end", cmd, c.ended)
	}
	if label := ansi.Strip(c.label("p1", "model")); label != "✓ 1 model" {
		t.Errorf("label = %q, want ✓ 1 model", label)
	}
}
