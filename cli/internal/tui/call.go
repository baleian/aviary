package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/google/uuid"

	v1 "aviary/api/v1"
)

// callScreen tells how an application calls an agent over A2A: its address,
// and a request that sends it a message.
type callScreen struct {
	env       *env
	agent     v1.Agent
	messageID string
}

func newCall(e *env, agent v1.Agent) *callScreen {
	return &callScreen{env: e, agent: agent, messageID: uuid.NewString()}
}

func (c *callScreen) title() string { return "Call" }

func (c *callScreen) init() tea.Cmd { return nil }

// address returns the agent's A2A address, below the one that the agents'
// cards name, or else below the API's.
func (c *callScreen) address() string {
	below := c.env.a2a
	if below == "" {
		below = c.env.api.Address()
	}
	return strings.TrimRight(below, "/") + "/a2a/agents/" + c.agent.ID
}

// signedIn reports whether the API takes the callers for people, who send
// their token.
func (c *callScreen) signedIn() bool { return c.env.me.Kind == "person" }

// curl returns the command that sends the agent a message.
func (c *callScreen) curl() string {
	lines := []string{
		"curl -X POST " + c.address() + "/message:send \\",
		"  -H 'Content-Type: application/json' -H 'A2A-Version: 1.0' \\",
	}
	if c.signedIn() {
		lines = append(lines, `  -H "Authorization: Bearer $TOKEN" \`)
	}
	return strings.Join(append(lines,
		`  -d '{"message": {"messageId": "`+c.messageID+`", "role": "ROLE_USER", "parts": [{"text": "Hello"}]}}'`), "\n")
}

// python returns a program that sends the agent a message with the A2A SDK.
func (c *callScreen) python() string {
	client := "httpx.AsyncClient(timeout=None)"
	if c.signedIn() {
		client = `httpx.AsyncClient(timeout=None, headers={"Authorization": f"Bearer {TOKEN}"})`
	}
	return strings.Join([]string{
		"import asyncio, httpx",
		"from a2a.client import ClientConfig, create_client",
		"from a2a.helpers import get_stream_response_text, new_text_message",
		"from a2a.types import Role, SendMessageRequest",
		"",
		"async def main():",
		"    config = ClientConfig(httpx_client=" + client + ")",
		`    async with await create_client("` + c.address() + `", config) as agent:`,
		`        message = new_text_message("Hello", role=Role.ROLE_USER)`,
		"        async for event in agent.send_message(SendMessageRequest(message=message)):",
		`            print(get_stream_response_text(event), end="", flush=True)`,
		"",
		"asyncio.run(main())",
	}, "\n")
}

func (c *callScreen) update(msg tea.Msg) tea.Cmd {
	if key, ok := msg.(tea.KeyPressMsg); ok && shortcut(key) == "y" {
		return tea.Batch(tea.SetClipboard(c.curl()), told("Copied the curl command."))
	}
	return nil
}

func (c *callScreen) view(width, height int) string {
	lines := []string{" " + titleStyle.Render("Call "+c.agent.Name), "",
		" " + mutedStyle.Render("A2A address  ") + c.address()}
	if c.signedIn() {
		lines = append(lines, " "+mutedStyle.Render("TOKEN below is your sign-in token."))
	}
	lines = append(lines, "", " "+headingStyle.Render("curl")+mutedStyle.Render(" · y copies it"),
		" "+mutedStyle.Render("Retry with the same command and identity. Use a new messageId for a new message."))
	for _, line := range strings.Split(c.curl(), "\n") {
		lines = append(lines, "   "+line)
	}
	lines = append(lines, "", " "+headingStyle.Render("Python")+mutedStyle.Render(" · pip install a2a-sdk httpx"))
	for _, line := range strings.Split(c.python(), "\n") {
		lines = append(lines, "   "+line)
	}
	return strings.Join(lines, "\n")
}

func (c *callScreen) hints() []hint { return []hint{{"y", "copy the curl command"}} }

func (c *callScreen) help() []helpSection {
	return helpOf("Call an agent", []hint{{"y", "copy the curl command"}}, false)
}
