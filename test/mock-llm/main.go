// Command mock-llm is a model server for tests. It serves the APIs that the
// harnesses use, streaming: OpenAI's Chat Completions and Responses, and
// Anthropic's Messages. Instead of a model, a script answers: the user's last
// message is an instruction.
//
//	say <text>     replies with the text
//	drawl <text>   replies with the text slowly, a word every half second,
//	               which leaves time to stop the turn in the middle of it
//	terminal <command>
//	               asks the shell tool to start a background command
//	background <instruction> [| <instruction> ...]
//	               asks for a child with spawn_agent or parallel children with Agent
//	run <command>  runs the command with the harness's shell tool, then
//	               replies with the tool's output
//	read <path>    reads the file with the harness's tool that reads files,
//	               then replies with the tool's output
//	use <server> <tool> [<arguments>]
//	               calls a tool of an MCP server with the JSON arguments,
//	               then replies with the tool's output. The tool is the first
//	               that the harness offers whose name ends with the server's
//	               name and the tool's, such as "server_tool" or
//	               "mcp__server__tool". Use - for a built-in tool.
//	describe <server> <tool>
//	               replies, as JSON, with the description of an MCP server's
//	               tool as the harness offers it, the names of its parameters
//	               and the names of the required ones
//	attached       replies with the parts that follow the instruction in its
//	               message, such as the links to the message's attachments,
//	               one per line, or "nothing" if there are none
//	pictures       replies with the media types of the pictures that the
//	               harness sent in the conversation, in a message or in a
//	               tool's output, one per line, or "none" if there are none
//	recall         replies with the user's earlier instructions, one per
//	               line, or "nothing" if there are none
//	find <word>... replies with a line for each word: "present" if the
//	               request has the word other than in the user's
//	               instructions, and "absent" if not. A harness sends the
//	               agent's instructions and the descriptions of its tools,
//	               and the conversation so far: what the model said, thought
//	               and called, and the tools' outputs
//	chain <n> <instruction>
//	               takes n steps, and then answers as the instruction does.
//	               In step k, the model thinks "thought-k", says "note-k" and
//	               runs a command with the harness's shell tool whose output
//	               is "step-k-done"
//	fail <text>    refuses the request with the text as the error, as a
//	               model server refuses an unknown caller
//	flaky <text>   refuses the request once, as an overloaded model server
//	               does, and replies with the text when the harness retries
//
// Any other message gets the reply "mock". An instruction is a message part
// of its own: other parts that the harness puts in the message are not part
// of the instruction.
//
// Model requests must carry the API key given in MOCK_LLM_API_KEY. Every
// response reports the same token usage, 11 input and 7 output tokens. Each
// answer is logged with the request's model and its X-Probe header, so that a
// test can see what a harness asked for.
// GET /v1/models lists one model, "mock". As the model "mock-text", it
// refuses a request that carries a picture, as a text-only model does.
//
// mock-llm is also the forward proxy for the harness tests that run without a
// cluster. As a proxy it forwards nothing: it refuses each request and logs
// the requested host, so that a test can see what went out.
//
// It is also an MCP server, with the same API key, at /mcp over Streamable
// HTTP and at /sse over SSE. Its one tool, headers, reports the named headers
// of the request that began the session, so that a test can see what reached
// the server. At /locked/mcp and /locked/sse, it refuses every request with
// 401, as a server does when the token is not valid.
//
// It also serves a small Python package, aviary-probe, for tests to install
// with pip: GET /packages/aviary_probe-1.0-py3-none-any.whl. Its module
// aviary_probe.mcp is an MCP server over stdio.
package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	inputTokens  = 11
	outputTokens = 7
)

// drawlPause is the pause after each word of a drawl answer.
const drawlPause = 500 * time.Millisecond

// textOnly is the name of the model that takes no pictures.
const textOnly = "mock-text"

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	apiKey := os.Getenv("MOCK_LLM_API_KEY")
	if apiKey == "" {
		slog.Error("MOCK_LLM_API_KEY is not set")
		os.Exit(1)
	}
	server := &http.Server{Addr: ":8080", Handler: newMock(apiKey), ReadHeaderTimeout: 10 * time.Second}
	slog.Info("listening", "addr", server.Addr)
	if err := server.ListenAndServe(); err != nil {
		slog.Error("mock-llm stopped", "error", err)
		os.Exit(1)
	}
}

// mock is the model server. It keeps no conversation state: a harness sends
// the whole conversation with every request.
type mock struct {
	mu sync.Mutex
	// refused holds the texts of flaky instructions that were refused once.
	refused map[string]bool
}

// newMock returns the model server, which requires apiKey on model requests.
func newMock(apiKey string) http.Handler {
	m := &mock{refused: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("POST /v1/chat/completions", withKey(apiKey, m.chatCompletions))
	mux.HandleFunc("POST /v1/responses", withKey(apiKey, m.responses))
	mux.HandleFunc("POST /v1/messages", withKey(apiKey, m.messages))
	mux.HandleFunc("GET /v1/models", withKey(apiKey, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"object": "list", "data": [{"id": "mock", "object": "model"}]}`+"\n")
	}))
	probe := wheel()
	mux.HandleFunc("GET /packages/"+probeWheel, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		w.Write(probe)
	})
	session := func(r *http.Request) *mcp.Server { return mcpServer(r.Header.Clone()) }
	mux.HandleFunc("/mcp", withKey(apiKey, mcp.NewStreamableHTTPHandler(session, nil).ServeHTTP))
	mux.HandleFunc("/sse", withKey(apiKey, mcp.NewSSEHandler(session, nil).ServeHTTP))
	// A server that refuses every caller, as when the token is not valid, and
	// says where its OAuth metadata is, as MCP servers do.
	locked := func(w http.ResponseWriter, r *http.Request) {
		slog.Info("refused MCP request", "method", r.Method, "path", r.URL.Path)
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="http://%s/.well-known/oauth-protected-resource%s"`, r.Host, r.URL.Path))
		refuse(w, http.StatusUnauthorized, "the token is not valid for this server")
	}
	mux.HandleFunc("/locked/mcp", locked)
	mux.HandleFunc("/locked/sse", locked)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A request for another host is a forward proxy request.
		if r.Method == http.MethodConnect || r.URL.Host != "" {
			slog.Info("refused proxy request", "host", r.URL.Hostname())
			refuse(w, http.StatusForbidden, "mock-llm does not forward requests")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// probeWheel is the file name of the aviary-probe wheel.
const probeWheel = "aviary_probe-1.0-py3-none-any.whl"

// probeServer is the module aviary_probe.mcp of the aviary-probe wheel: an
// MCP server over stdio, with only the standard library. Its one tool,
// variables, reports the named environment variables of the server, so that
// a test can see what reached a server that the harness started.
const probeServer = `import json
import os
import sys

for line in sys.stdin:
    message = json.loads(line)
    if "id" not in message:
        continue
    method, params = message.get("method"), message.get("params") or {}
    answer = {"jsonrpc": "2.0", "id": message["id"]}
    if method == "initialize":
        answer["result"] = {
            "protocolVersion": params.get("protocolVersion"),
            "capabilities": {"tools": {}},
            "serverInfo": {"name": "probe", "version": "1.0"},
        }
    elif method == "ping":
        answer["result"] = {}
    elif method == "tools/list":
        answer["result"] = {"tools": [{
            "name": "variables",
            "description": "Reports the values of the environment variables with the given names, one per line.",
            "inputSchema": {
                "type": "object",
                "properties": {"names": {"type": "array", "items": {"type": "string"}}},
                "required": ["names"],
            },
        }]}
    elif method == "tools/call":
        names = (params.get("arguments") or {}).get("names") or []
        lines = [name + ": " + os.environ.get(name, "none") for name in names]
        answer["result"] = {"content": [{"type": "text", "text": "\n".join(lines)}]}
    else:
        answer["error"] = {"code": -32601, "message": "Method not found"}
    print(json.dumps(answer), flush=True)
`

// wheel builds the aviary-probe wheel. Its module defines its name, and its
// module aviary_probe.mcp is an MCP server over stdio, which
// "python -m aviary_probe.mcp" runs.
func wheel() []byte {
	var made bytes.Buffer
	archive := zip.NewWriter(&made)
	add := func(name, content string) {
		file, err := archive.Create(name)
		if err == nil {
			_, err = io.WriteString(file, content)
		}
		if err != nil {
			// Writing to memory does not fail.
			panic(err)
		}
	}
	var record strings.Builder
	for _, file := range [][2]string{
		{"aviary_probe/__init__.py", "name = \"aviary-probe\"\n"},
		{"aviary_probe/mcp.py", probeServer},
		{"aviary_probe-1.0.dist-info/METADATA", "Metadata-Version: 2.1\nName: aviary-probe\nVersion: 1.0\n"},
		{"aviary_probe-1.0.dist-info/WHEEL", "Wheel-Version: 1.0\nGenerator: mock-llm\nRoot-Is-Purelib: true\nTag: py3-none-any\n"},
	} {
		add(file[0], file[1])
		sum := sha256.Sum256([]byte(file[1]))
		fmt.Fprintf(&record, "%s,sha256=%s,%d\n", file[0], base64.RawURLEncoding.EncodeToString(sum[:]), len(file[1]))
	}
	record.WriteString("aviary_probe-1.0.dist-info/RECORD,,\n")
	add("aviary_probe-1.0.dist-info/RECORD", record.String())
	if err := archive.Close(); err != nil {
		panic(err)
	}
	return made.Bytes()
}

// headersInput is the input of the headers tool.
type headersInput struct {
	Names []string `json:"names" jsonschema:"the names of the headers to report"`
}

// mcpServer returns the MCP server for a session whose first request had
// the headers.
func mcpServer(begun http.Header) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "mock-llm", Version: "1.0"}, nil)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "headers",
		Description: "Reports the values of the headers with the given names, one per line.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, input headersInput) (*mcp.CallToolResult, any, error) {
		var lines []string
		for _, name := range input.Names {
			value := begun.Get(name)
			if value == "" {
				value = "none"
			}
			lines = append(lines, name+": "+value)
		}
		slog.Info("called MCP tool", "tool", "headers", "headers", lines)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: strings.Join(lines, "\n")}}}, nil, nil
	})
	return server
}

// next returns the model's answer to the conversation. A flaky instruction is
// refused the first time.
func (m *mock) next(c conversation) answer {
	if c.model == textOnly && len(c.pictures) > 0 {
		return answer{failure: "the model takes no pictures", status: http.StatusBadRequest}
	}
	next := c.next()
	if !next.flaky {
		return next
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.refused[next.text] {
		return answer{text: next.text}
	}
	m.refused[next.text] = true
	return answer{failure: "model is overloaded; try again later", status: http.StatusServiceUnavailable}
}

// conversation is a model request as the script sees it.
type conversation struct {
	// model is the requested model.
	model string
	// caller is the subject of the request's user token, or "" for a request
	// with the key.
	caller string
	// said holds the user messages, oldest first.
	said []string
	// attached holds what followed the last instruction in its message.
	attached []string
	// pictures holds the media types of the conversation's pictures.
	pictures []string
	// texts holds the strings of the request but the user's instructions,
	// where find looks.
	texts []string
	// toolOutput is the tool output that ends the conversation, if any, and
	// searched is set if it is the output of a tool search.
	toolOutput *string
	searched   bool
	// tools are the tools that the harness offers, and shell is the one that
	// runs commands, if there is one.
	tools []tool
	shell *shellTool
}

type shellTool struct {
	name string
	// argument is the name of the parameter that takes the command.
	argument string
}

// call returns the call that runs the command.
func (s shellTool) call(command string) *call {
	encoded, _ := json.Marshal(map[string]string{s.argument: command})
	return &call{name: s.name, arguments: string(encoded)}
}

// A shell can return a session handle before the command finishes.
var runningShell = regexp.MustCompile(`(?m)^Process running with session ID ([0-9]+)$`)

func (c conversation) shellResult() answer {
	output := *c.toolOutput
	header, _, ok := strings.Cut(output, "\nOutput:")
	if ok {
		match := runningShell.FindStringSubmatch(header)
		wait, _ := findTool(c.tools, "", "write_stdin")
		if match != nil && wait != nil {
			wait.arguments = fmt.Sprintf(`{"session_id":%s,"chars":"","yield_time_ms":10000}`, match[1])
			return answer{call: wait}
		}
	}
	return answer{text: output}
}

// call is a tool call: the tool's name, the namespace in which the harness
// offers it, if any, and the JSON arguments.
type call struct {
	name, namespace, arguments string
}

// answer is the model's next move: a thought, if any, and then text, with
// pause after each word, or a tool call, or both. If status is set, the
// request is refused with status and failure instead. A flaky answer is
// given only after it was refused once.
type answer struct {
	thought string
	text    string
	pause   time.Duration
	call    *call
	failure string
	status  int
	flaky   bool
}

// says reports whether the answer has text, which it has unless it is only a
// tool call.
func (a answer) says() bool {
	return a.text != "" || a.call == nil
}

// called says what tool call the answer is, for the log.
func (a answer) called() string {
	if a.call == nil {
		return ""
	}
	return a.call.namespace + a.call.name + " " + a.call.arguments
}

// wait pauses after a word of the answer. It reports false if the request was
// canceled meanwhile.
func (a answer) wait(r *http.Request) bool {
	select {
	case <-time.After(a.pause):
		return true
	case <-r.Context().Done():
		return false
	}
}

// hear adds a user message, part by part. Parts that follow an instruction
// in its message are attached to it, and are not messages of their own.
func (c *conversation) hear(parts ...string) {
	instructed := false
	for _, part := range parts {
		_, _, found := instruction(part)
		switch {
		case found:
			instructed, c.attached = true, nil
			c.said = append(c.said, part)
		case instructed:
			c.attached = append(c.attached, part)
		default:
			c.said = append(c.said, part)
		}
	}
}

// instructed returns the user's last message as an instruction.
func (c conversation) instructed() (word, rest string, found bool) {
	if len(c.said) == 0 {
		return "", "", false
	}
	return instruction(c.said[len(c.said)-1])
}

func (c conversation) next() answer {
	word, rest, found := c.instructed()
	// After a tool search, the instruction is taken up again.
	if c.toolOutput != nil && !c.searched {
		if word == "chain" {
			return c.chain(rest)
		}
		if word == "run" {
			return c.shellResult()
		}
		return answer{text: *c.toolOutput}
	}
	switch {
	case !found:
		return answer{text: "mock"}
	case word == "say":
		return answer{text: rest}
	case word == "drawl":
		return answer{text: rest, pause: drawlPause}
	case word == "fail":
		// Some harnesses retry other statuses or turn the error into an answer.
		return answer{failure: rest, status: http.StatusUnauthorized}
	case word == "flaky":
		return answer{text: rest, flaky: true}
	case word == "terminal" && c.shell != nil:
		_, offered := findTool(c.tools, "", c.shell.name)
		args := map[string]any{c.shell.argument: rest}
		switch {
		case offered.Parameters.Properties["run_in_background"] != nil:
			args["run_in_background"] = true
		case offered.Parameters.Properties["yield_time_ms"] != nil:
			args["yield_time_ms"] = 100
		default:
			return answer{failure: "the shell cannot return before exit", status: http.StatusBadRequest}
		}
		encoded, _ := json.Marshal(args)
		return answer{call: &call{name: c.shell.name, arguments: string(encoded)}}
	case word == "run" && c.shell == nil:
		return answer{text: "mock: the harness offers no tool that runs a command"}
	case word == "run":
		return answer{call: c.shell.call(rest)}
	case word == "read":
		if reader := findReader(c.tools); reader != nil {
			return answer{call: reader.call(rest)}
		}
		return answer{text: "mock: the harness offers no tool that reads a file"}
	case word == "use":
		return c.use(rest)
	case word == "describe":
		return c.describe(rest)
	case word == "find":
		var lines []string
		for _, each := range strings.Fields(rest) {
			if c.mentions(each) {
				lines = append(lines, "present")
			} else {
				lines = append(lines, "absent")
			}
		}
		return answer{text: strings.Join(lines, "\n")}
	case word == "chain":
		return c.chain(rest)
	case word == "attached" && len(c.attached) == 0:
		return answer{text: "nothing"}
	case word == "attached":
		return answer{text: strings.Join(c.attached, "\n")}
	case word == "pictures" && len(c.pictures) == 0:
		return answer{text: "none"}
	case word == "pictures":
		return answer{text: strings.Join(c.pictures, "\n")}
	case word == "whose" && c.caller == "":
		return answer{text: "the key"}
	case word == "whose":
		return answer{text: "the token of " + c.caller}
	}
	var before []string
	for _, message := range c.said[:len(c.said)-1] {
		if _, _, found := instruction(message); found {
			before = append(before, strings.TrimSpace(message))
		}
	}
	if len(before) == 0 {
		return answer{text: "nothing"}
	}
	return answer{text: strings.Join(before, "\n")}
}

// mentions reports whether the request has the text other than in the
// user's instructions.
func (c conversation) mentions(text string) bool {
	return slices.ContainsFunc(c.texts, func(each string) bool { return strings.Contains(each, text) })
}

// stepDone matches the output of a step of a chain, with the step's number.
var stepDone = regexp.MustCompile(`step-(\d+)-done`)

// chain answers a chain instruction: rest is the number of steps, and the
// instruction that follows them. The output of the last step's command tells
// how many steps the model has taken.
func (c conversation) chain(rest string) answer {
	count, then, _ := strings.Cut(rest, " ")
	steps, err := strconv.Atoi(count)
	if err != nil || c.shell == nil {
		return answer{text: "mock: a chain needs a number of steps and a tool that runs a command"}
	}
	taken := 0
	if c.toolOutput != nil && !c.searched {
		step := stepDone.FindStringSubmatch(*c.toolOutput)
		if step == nil {
			// The output of the tool call of the instruction that follows.
			return answer{text: *c.toolOutput}
		}
		taken, _ = strconv.Atoi(step[1])
	}
	if taken < steps {
		step := taken + 1
		return answer{
			thought: fmt.Sprintf("thought-%d", step),
			text:    fmt.Sprintf("note-%d", step),
			call:    c.shell.call(fmt.Sprintf("echo step-$((%d))-done", step)),
		}
	}
	c.said = append(slices.Clone(c.said[:len(c.said)-1]), then)
	c.toolOutput = nil
	return c.next()
}

// textsOf returns the strings of a request body but the user's
// instructions.
func textsOf(body []byte) []string {
	var value any
	json.Unmarshal(body, &value)
	var texts []string
	var walk func(value any)
	walk = func(value any) {
		switch value := value.(type) {
		case string:
			if _, _, found := instruction(value); !found {
				texts = append(texts, value)
			}
		case []any:
			for _, each := range value {
				walk(each)
			}
		case map[string]any:
			for _, each := range value {
				walk(each)
			}
		}
	}
	walk(value)
	return texts
}

// use calls a tool of an MCP server. rest is the server's name, the tool's
// name and, if the tool takes any, the JSON arguments.
func (c conversation) use(rest string) answer {
	server, rest, _ := strings.Cut(rest, " ")
	name, arguments, _ := strings.Cut(strings.TrimSpace(rest), " ")
	if server == "" || name == "" {
		return answer{text: "mock: use takes the name of an MCP server and of its tool"}
	}
	// A dash selects a built-in tool without an MCP server.
	if server == "-" {
		server = ""
	}
	called, _ := findTool(c.tools, server, name)
	if search := c.search(called, strings.TrimSpace(server+" "+name)); search != nil {
		return *search
	}
	if called == nil {
		var offered []string
		for _, tool := range c.tools {
			offered = append(offered, tool.Name)
		}
		return answer{text: fmt.Sprintf("mock: the harness offers no tool %s of the MCP server %s, only %s", name, server, strings.Join(offered, ", "))}
	}
	called.arguments = strings.TrimSpace(arguments)
	if called.arguments == "" {
		called.arguments = "{}"
	}
	return answer{call: called}
}

// A harness can defer a tool until the model searches for it once.
func (c conversation) search(called *call, query string) *answer {
	searches := slices.ContainsFunc(c.tools, func(offered tool) bool { return offered.Name == toolSearch })
	if called != nil || !searches || c.searched {
		return nil
	}
	return &answer{call: &call{name: toolSearch, arguments: fmt.Sprintf(`{"query": %q}`, query)}}
}

// describe replies with what the harness tells the model about an MCP
// server's tool. rest is the server's name and the tool's.
func (c conversation) describe(rest string) answer {
	server, name, _ := strings.Cut(rest, " ")
	name = strings.TrimSpace(name)
	if server == "" || name == "" {
		return answer{text: "mock: describe takes the name of an MCP server and of its tool"}
	}
	called, offered := findTool(c.tools, server, name)
	if search := c.search(called, server+" "+name); search != nil {
		return *search
	}
	if called == nil {
		return answer{text: fmt.Sprintf("mock: the harness offers no tool %s of the MCP server %s", name, server)}
	}
	described, err := json.Marshal(map[string]any{
		"description": offered.Description,
		"parameters":  slices.Sorted(maps.Keys(offered.Parameters.Properties)),
		"required":    offered.Parameters.Required,
	})
	if err != nil {
		return answer{text: "mock: " + err.Error()}
	}
	return answer{text: string(described)}
}

// instruction splits a user message into its script word and the rest. found
// is false for other messages, such as those that harnesses add.
func instruction(message string) (word, rest string, found bool) {
	word, rest, _ = strings.Cut(strings.TrimSpace(message), " ")
	switch word {
	case "say", "drawl", "background", "terminal", "run", "read", "use", "describe", "attached", "pictures", "recall", "find", "chain", "fail", "flaky", "whose":
		return word, strings.TrimSpace(rest), true
	}
	return "", "", false
}

// tool is a tool that a harness offers. The Responses API also takes
// namespaces, which hold tools.
type tool struct {
	Type        string `json:"type"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Parameters  schema `json:"parameters"`
	Tools       []tool `json:"tools"`
}

// Some harnesses offer MCP tools only after a search.
const toolSearch = "ToolSearch"

// findTool returns a call of the first tool whose name ends with the server's
// name and the tool's, set apart by "_", "." or ":" from each other and from
// what comes before, and the tool, or nil. A tool in a namespace is matched
// as "namespace.tool". With an empty server, match the exact tool name.
func findTool(tools []tool, server, name string) (*call, tool) {
	named := func(namespace, tool string) bool {
		if server == "" {
			return tool == name
		}
		full := tool
		if namespace != "" {
			full = namespace + "." + tool
		}
		before, found := strings.CutSuffix(full, name)
		apart := strings.TrimRight(before, "_.:")
		if !found || apart == before {
			return false
		}
		before, found = strings.CutSuffix(apart, server)
		return found && (before == "" || strings.ContainsAny(before[len(before)-1:], "_.:"))
	}
	for _, offered := range tools {
		if offered.Type != "namespace" {
			if named("", offered.Name) {
				return &call{name: offered.Name}, offered
			}
			continue
		}
		for _, inner := range offered.Tools {
			if named(offered.Name, inner.Name) {
				return &call{name: inner.Name, namespace: offered.Name}, inner
			}
		}
	}
	return nil, tool{}
}

// schema is the JSON schema of a tool's parameters.
type schema struct {
	Properties map[string]json.RawMessage `json:"properties"`
	Required   []string                   `json:"required"`
}

// findShell returns the first tool that takes a command, or nil.
func findShell(tools []tool) *shellTool {
	for _, tool := range tools {
		for _, argument := range []string{"command", "cmd"} {
			if _, found := tool.Parameters.Properties[argument]; found {
				return &shellTool{name: tool.Name, argument: argument}
			}
		}
	}
	return nil
}

// readTool is a tool that reads a file, and the argument that names the file.
type readTool struct {
	name, argument string
}

// call returns the call that reads the file at the path.
func (r readTool) call(path string) *call {
	encoded, _ := json.Marshal(map[string]string{r.argument: path})
	return &call{name: r.name, arguments: string(encoded)}
}

// findReader returns the first tool that needs the path of a file and
// nothing else, or nil. A tool that needs more, such as a pattern or new
// content, does something else with the path.
func findReader(tools []tool) *readTool {
	for _, tool := range tools {
		for _, argument := range []string{"file_path", "filePath", "path"} {
			if slices.Equal(tool.Parameters.Required, []string{argument}) {
				return &readTool{name: tool.Name, argument: argument}
			}
		}
	}
	return nil
}

// text returns content that is either a string or a list of text parts.
func text(content json.RawMessage) string {
	return strings.Join(texts(content), "")
}

// texts returns the text parts of content that is either a string or a list
// of parts.
func texts(content json.RawMessage) []string {
	var whole string
	if json.Unmarshal(content, &whole) == nil {
		return []string{whole}
	}
	var parts []struct {
		Text string `json:"text"`
	}
	json.Unmarshal(content, &parts)
	texts := make([]string, len(parts))
	for i, part := range parts {
		texts[i] = part.Text
	}
	return texts
}

// pictures returns the media types of the pictures in a part of a request,
// in order, in any API's shape for a picture: in a message or in a tool's
// output, as a data URL or as its data.
func pictures(part json.RawMessage) []string {
	var value any
	json.Unmarshal(part, &value)
	var found []string
	var walk func(value any)
	walk = func(value any) {
		switch value := value.(type) {
		case []any:
			for _, inner := range value {
				walk(inner)
			}
		case map[string]any:
			kind, _ := value["type"].(string)
			// Chat Completions puts the data URL in an object, Responses
			// directly.
			address, _ := value["image_url"].(string)
			if inner, nested := value["image_url"].(map[string]any); nested {
				address, _ = inner["url"].(string)
			}
			source, _ := value["source"].(map[string]any)
			media, _ := source["media_type"].(string)
			switch {
			case (kind == "image_url" || kind == "input_image") && strings.HasPrefix(address, "data:"):
				media, _, _ = strings.Cut(strings.TrimPrefix(address, "data:"), ";")
				found = append(found, media)
			case kind == "image" && media != "":
				found = append(found, media)
			default:
				// Pictures may be nested deeper, as in a tool's result.
				// Fields are walked in name order: a list of parts is one
				// field, and keeps its own order.
				for _, name := range slices.Sorted(maps.Keys(value)) {
					walk(value[name])
				}
			}
		}
	}
	walk(value)
	return found
}

// decode reads the request's body into request, and returns the body.
func decode(r *http.Request, request any) ([]byte, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	return body, json.Unmarshal(body, request)
}

// pieces splits text into the words in which it is streamed.
func pieces(text string) []string {
	return strings.SplitAfter(text, " ")
}

func newID(prefix string) string {
	return prefix + strings.ToLower(rand.Text())
}

// stream writes server-sent events to a response.
type stream struct {
	w http.ResponseWriter
}

func newStream(w http.ResponseWriter) stream {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	return stream{w}
}

// send writes one event. The Responses and Messages APIs name their events,
// and the Chat Completions API does not.
func (s stream) send(event string, data any) {
	if event != "" {
		fmt.Fprintf(s.w, "event: %s\n", event)
	}
	if encoded, isRaw := data.(string); isRaw {
		fmt.Fprintf(s.w, "data: %s\n\n", encoded)
	} else {
		encoded, _ := json.Marshal(data)
		fmt.Fprintf(s.w, "data: %s\n\n", encoded)
	}
	http.NewResponseController(s.w).Flush()
}

func refuse(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	// A refused caller is told not to try again, in the header that the
	// OpenAI and Anthropic clients read.
	if status == http.StatusUnauthorized {
		w.Header().Set("X-Should-Retry", "false")
	}
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{"message": message, "type": "invalid_request_error"},
	})
}

// withKey passes on only the requests that carry apiKey as a bearer token,
// or a user's token: a JWT with a subject, which the model can tell. It does
// not check the token's signature.
func withKey(apiKey string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subject := subjectOf(bearer); subject != "" {
			slog.Info("request with a user's token", "path", r.URL.Path, "subject", subject)
			next(w, r.WithContext(context.WithValue(r.Context(), callerKey{}, subject)))
			return
		}
		if bearer != apiKey {
			slog.Info("unauthorized request", "path", r.URL.Path)
			refuse(w, http.StatusUnauthorized, "missing or invalid API key")
			return
		}
		next(w, r)
	}
}

// callerKey is the context key of the subject of a request's user token.
type callerKey struct{}

// callerOf returns the subject of the request's user token, or "" for a
// request with the key.
func callerOf(r *http.Request) string {
	subject, _ := r.Context().Value(callerKey{}).(string)
	return subject
}

// subjectOf returns the subject of a JWT, or "" if the token is not one.
func subjectOf(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Subject string `json:"sub"`
	}
	if json.Unmarshal(payload, &claims) != nil {
		return ""
	}
	return claims.Subject
}

func (m *mock) chatCompletions(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Model    string `json:"model"`
		Stream   bool   `json:"stream"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		Tools []struct {
			Function tool `json:"function"`
		} `json:"tools"`
	}
	body, err := decode(r, &request)
	if err != nil {
		refuse(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if !request.Stream {
		refuse(w, http.StatusBadRequest, "mock-llm only streams; set stream to true")
		return
	}
	c := conversation{model: request.Model, caller: callerOf(r), texts: textsOf(body)}
	for i, message := range request.Messages {
		c.pictures = append(c.pictures, pictures(message.Content)...)
		switch message.Role {
		case "user":
			c.hear(texts(message.Content)...)
		case "tool":
			if i == len(request.Messages)-1 {
				output := text(message.Content)
				c.toolOutput = &output
			}
		}
	}
	var tools []tool
	for _, offered := range request.Tools {
		tools = append(tools, offered.Function)
	}
	c.tools, c.shell = tools, findShell(tools)
	next := m.next(c)
	slog.Info("answered", "api", "chat completions", "model", request.Model, "probe", r.Header.Get("X-Probe"),
		"said", len(c.said), "call", next.called(), "text", next.text, "failure", next.failure)
	if next.status != 0 {
		refuse(w, next.status, next.failure)
		return
	}

	id, created := newID("chatcmpl-"), time.Now().Unix()
	out := newStream(w)
	chunk := func(delta map[string]any, finish any) {
		data := map[string]any{
			"id": id, "object": "chat.completion.chunk", "created": created, "model": request.Model,
			"choices": []map[string]any{{"index": 0, "delta": delta, "finish_reason": finish}},
		}
		if finish != nil {
			data["usage"] = map[string]int{
				"prompt_tokens": inputTokens, "completion_tokens": outputTokens,
				"total_tokens": inputTokens + outputTokens,
			}
		}
		out.send("", data)
	}
	chunk(map[string]any{"role": "assistant", "content": ""}, nil)
	if next.thought != "" {
		chunk(map[string]any{"reasoning_content": next.thought}, nil)
	}
	if next.says() {
		for _, piece := range pieces(next.text) {
			chunk(map[string]any{"content": piece}, nil)
			if !next.wait(r) {
				return
			}
		}
	}
	if next.call == nil {
		chunk(map[string]any{}, "stop")
	} else {
		call := func(function map[string]any) map[string]any {
			return map[string]any{"tool_calls": []map[string]any{function}}
		}
		chunk(call(map[string]any{
			"index": 0, "id": newID("call_"), "type": "function",
			"function": map[string]string{"name": next.call.name, "arguments": ""},
		}), nil)
		chunk(call(map[string]any{
			"index": 0, "function": map[string]string{"arguments": next.call.arguments},
		}), nil)
		chunk(map[string]any{}, "tool_calls")
	}
	out.send("", "[DONE]")
}

func (m *mock) responses(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Model  string          `json:"model"`
		Stream bool            `json:"stream"`
		Input  json.RawMessage `json:"input"`
		Tools  []tool          `json:"tools"`
	}
	body, err := decode(r, &request)
	if err != nil {
		refuse(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if !request.Stream {
		refuse(w, http.StatusBadRequest, "mock-llm only streams; set stream to true")
		return
	}
	// The input is a string or a list of items: messages, tool calls and
	// their outputs.
	var items []struct {
		Type    string          `json:"type"`
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
		Output  json.RawMessage `json:"output"`
	}
	c := conversation{model: request.Model, caller: callerOf(r), texts: textsOf(body), pictures: pictures(request.Input)}
	if json.Unmarshal(request.Input, &items) != nil {
		c.said = []string{text(request.Input)}
	}
	for i, item := range items {
		switch {
		case item.Type == "message" && item.Role == "user":
			c.hear(texts(item.Content)...)
		case item.Type == "function_call_output" && i == len(items)-1:
			output := text(item.Output)
			c.toolOutput = &output
		}
	}
	c.tools, c.shell = request.Tools, findShell(request.Tools)
	next := m.next(c)
	if word, rest, _ := c.instructed(); word == "background" && c.toolOutput == nil {
		spawn, _ := findTool(c.tools, "", "spawn_agent")
		if spawn == nil {
			refuse(w, http.StatusBadRequest, "the harness offered no spawn_agent tool")
			return
		}
		args, _ := json.Marshal(map[string]string{"message": rest})
		spawn.arguments = string(args)
		next = answer{call: spawn}
	}
	slog.Info("answered", "api", "responses", "model", request.Model, "probe", r.Header.Get("X-Probe"),
		"said", len(c.said), "call", next.called(), "text", next.text, "failure", next.failure)
	if next.status != 0 {
		refuse(w, next.status, next.failure)
		return
	}

	response := map[string]any{
		"id": newID("resp_"), "object": "response", "created_at": time.Now().Unix(),
		"status": "in_progress", "model": request.Model, "output": []any{},
	}
	out := newStream(w)
	sequence := 0
	send := func(event string, fields map[string]any) {
		fields["type"] = event
		fields["sequence_number"] = sequence
		sequence++
		out.send(event, fields)
	}
	send("response.created", map[string]any{"response": response})
	send("response.in_progress", map[string]any{"response": response})

	var output []any
	if next.thought != "" {
		index, id := len(output), newID("rs_")
		summary := map[string]any{"type": "summary_text", "text": next.thought}
		at := func(fields map[string]any) map[string]any {
			fields["item_id"], fields["output_index"], fields["summary_index"] = id, index, 0
			return fields
		}
		send("response.output_item.added", map[string]any{"output_index": index, "item": map[string]any{"id": id, "type": "reasoning", "summary": []any{}}})
		send("response.reasoning_summary_part.added", at(map[string]any{"part": map[string]any{"type": "summary_text", "text": ""}}))
		send("response.reasoning_summary_text.delta", at(map[string]any{"delta": next.thought}))
		send("response.reasoning_summary_text.done", at(map[string]any{"text": next.thought}))
		send("response.reasoning_summary_part.done", at(map[string]any{"part": summary}))
		item := map[string]any{"id": id, "type": "reasoning", "summary": []any{summary}}
		send("response.output_item.done", map[string]any{"output_index": index, "item": item})
		output = append(output, item)
	}
	if next.says() {
		index, id := len(output), newID("msg_")
		part := func(text string) map[string]any {
			return map[string]any{"type": "output_text", "text": text, "annotations": []any{}}
		}
		at := func(fields map[string]any) map[string]any {
			fields["item_id"], fields["output_index"], fields["content_index"] = id, index, 0
			return fields
		}
		item := map[string]any{"id": id, "type": "message", "status": "in_progress", "role": "assistant", "content": []any{}}
		send("response.output_item.added", map[string]any{"output_index": index, "item": item})
		send("response.content_part.added", at(map[string]any{"part": part("")}))
		for _, piece := range pieces(next.text) {
			send("response.output_text.delta", at(map[string]any{"delta": piece}))
			if !next.wait(r) {
				return
			}
		}
		send("response.output_text.done", at(map[string]any{"text": next.text}))
		send("response.content_part.done", at(map[string]any{"part": part(next.text)}))
		item = map[string]any{"id": id, "type": "message", "status": "completed", "role": "assistant", "content": []any{part(next.text)}}
		send("response.output_item.done", map[string]any{"output_index": index, "item": item})
		output = append(output, item)
	}
	if next.call != nil {
		index, id, callID := len(output), newID("fc_"), newID("call_")
		arguments := next.call.arguments
		call := func(status, arguments string) map[string]any {
			item := map[string]any{
				"id": id, "type": "function_call", "status": status,
				"call_id": callID, "name": next.call.name, "arguments": arguments,
			}
			if next.call.namespace != "" {
				item["namespace"] = next.call.namespace
			}
			return item
		}
		send("response.output_item.added", map[string]any{"output_index": index, "item": call("in_progress", "")})
		send("response.function_call_arguments.delta", map[string]any{"item_id": id, "output_index": index, "delta": arguments})
		send("response.function_call_arguments.done", map[string]any{"item_id": id, "output_index": index, "name": next.call.name, "arguments": arguments})
		item := call("completed", arguments)
		send("response.output_item.done", map[string]any{"output_index": index, "item": item})
		output = append(output, item)
	}
	response["status"] = "completed"
	response["output"] = output
	response["usage"] = map[string]any{
		"input_tokens": inputTokens, "input_tokens_details": map[string]int{"cached_tokens": 0},
		"output_tokens": outputTokens, "output_tokens_details": map[string]int{"reasoning_tokens": 0},
		"total_tokens": inputTokens + outputTokens,
	}
	send("response.completed", map[string]any{"response": response})
}

func (m *mock) messages(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Model    string `json:"model"`
		Stream   bool   `json:"stream"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		Tools []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			InputSchema schema `json:"input_schema"`
		} `json:"tools"`
	}
	body, err := decode(r, &request)
	if err != nil {
		refuse(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if !request.Stream {
		refuse(w, http.StatusBadRequest, "mock-llm only streams; set stream to true")
		return
	}
	c := conversation{model: request.Model, caller: callerOf(r), texts: textsOf(body)}
	// The names of the tools that the model called, by call ID.
	called := map[string]string{}
	for i, message := range request.Messages {
		c.pictures = append(c.pictures, pictures(message.Content)...)
		// The content is a string or a list of blocks, such as text, tool
		// calls and their results.
		var blocks []struct {
			Type      string          `json:"type"`
			Text      string          `json:"text"`
			Content   json.RawMessage `json:"content"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			ToolUseID string          `json:"tool_use_id"`
		}
		if message.Role == "assistant" && json.Unmarshal(message.Content, &blocks) == nil {
			for _, block := range blocks {
				if block.Type == "tool_use" {
					called[block.ID] = block.Name
				}
			}
		}
		if message.Role != "user" {
			continue
		}
		if json.Unmarshal(message.Content, &blocks) != nil {
			c.hear(text(message.Content))
			continue
		}
		var parts []string
		for _, block := range blocks {
			switch {
			case block.Type == "text":
				parts = append(parts, block.Text)
				// The user's next message can follow a tool result in the
				// same message, as after a refused tool call.
				if _, _, found := instruction(block.Text); found {
					c.toolOutput = nil
				}
			case block.Type == "tool_result" && i == len(request.Messages)-1:
				output := text(block.Content)
				c.toolOutput, c.searched = &output, called[block.ToolUseID] == toolSearch
			}
		}
		c.hear(parts...)
	}
	var tools []tool
	for _, offered := range request.Tools {
		tools = append(tools, tool{Name: offered.Name, Description: offered.Description, Parameters: offered.InputSchema})
	}
	c.tools, c.shell = tools, findShell(tools)
	next := m.next(c)
	var calls []*call
	if word, rest, _ := c.instructed(); word == "background" && (c.toolOutput == nil || c.searched) {
		agent, _ := findTool(c.tools, "", "Agent")
		if search := c.search(agent, "Agent"); search != nil {
			next = *search
		} else if agent == nil {
			refuse(w, http.StatusBadRequest, "the harness offered no Agent tool")
			return
		} else {
			for i, prompt := range strings.Split(rest, "|") {
				input, _ := json.Marshal(map[string]any{
					"prompt": strings.TrimSpace(prompt), "description": fmt.Sprintf("Child %d", i+1),
					"subagent_type": "general-purpose", "run_in_background": true,
				})
				calls = append(calls, &call{name: agent.name, arguments: string(input)})
			}
		}
	}
	if len(calls) > 0 {
		next = answer{call: calls[0]}
	} else if next.call != nil {
		calls = []*call{next.call}
	}
	slog.Info("answered", "api", "messages", "model", request.Model, "probe", r.Header.Get("X-Probe"),
		"said", len(c.said), "call", next.called(), "text", next.text, "failure", next.failure)
	if next.status != 0 {
		refuse(w, next.status, next.failure)
		return
	}

	out := newStream(w)
	send := func(event string, fields map[string]any) {
		fields["type"] = event
		out.send(event, fields)
	}
	send("message_start", map[string]any{"message": map[string]any{
		"id": newID("msg_"), "type": "message", "role": "assistant", "model": request.Model, "content": []any{},
		"stop_reason": nil, "stop_sequence": nil, "usage": map[string]int{"input_tokens": inputTokens, "output_tokens": 0},
	}})
	stop, index := "end_turn", 0
	if next.thought != "" {
		send("content_block_start", map[string]any{"index": index, "content_block": map[string]any{"type": "thinking", "thinking": "", "signature": ""}})
		send("content_block_delta", map[string]any{"index": index, "delta": map[string]any{"type": "thinking_delta", "thinking": next.thought}})
		// The model signs its thinking, which the harness sends back with it.
		send("content_block_delta", map[string]any{"index": index, "delta": map[string]any{"type": "signature_delta", "signature": "bW9jaw=="}})
		send("content_block_stop", map[string]any{"index": index})
		index++
	}
	if next.says() {
		send("content_block_start", map[string]any{"index": index, "content_block": map[string]any{"type": "text", "text": ""}})
		for _, piece := range pieces(next.text) {
			send("content_block_delta", map[string]any{"index": index, "delta": map[string]any{"type": "text_delta", "text": piece}})
			if !next.wait(r) {
				return
			}
		}
		send("content_block_stop", map[string]any{"index": index})
		index++
	}
	for _, called := range calls {
		stop = "tool_use"
		send("content_block_start", map[string]any{"index": index, "content_block": map[string]any{
			"type": "tool_use", "id": newID("toolu_"), "name": called.name, "input": map[string]any{},
		}})
		send("content_block_delta", map[string]any{"index": index, "delta": map[string]any{
			"type": "input_json_delta", "partial_json": called.arguments,
		}})
		send("content_block_stop", map[string]any{"index": index})
		index++
	}
	// The usage of a message_delta event is the total so far.
	send("message_delta", map[string]any{
		"delta": map[string]any{"stop_reason": stop, "stop_sequence": nil},
		"usage": map[string]int{"output_tokens": outputTokens},
	})
	send("message_stop", map[string]any{})
}
