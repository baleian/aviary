package e2e

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/coder/websocket"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	v1 "aviary/api/v1"
)

// TestAviary runs the tests on the installation that `make e2e-up` makes,
// where callers do not sign in. The tests under "turns" run in parallel, each
// with its own sessions.
func TestAviary(t *testing.T) {
	if signingIn {
		t.Skip("callers sign in: TestSignIn tests this installation")
	}
	if !t.Run("the installation runs turns", installation) {
		t.Fatal("the installation runs no turns; not running the other tests")
	}
	if os.Getenv("AVIARY_E2E_HANDOFF") == "1" {
		t.Run("a turn outlives its Supervisor", handoff)
	}
	t.Run("turns", func(t *testing.T) {
		// Start the long waits first, so the other sessions can run during them.
		for _, harness := range harnesses {
			t.Run(harness+" background work outlives two turns", func(t *testing.T) {
				t.Parallel()
				background(t, harness)
			})
			t.Run(harness+" agent draws surfaces and waits on one", func(t *testing.T) {
				t.Parallel()
				surfaces(t, harness)
			})
		}
		t.Run("a terminal wakes a sleeping sandbox", func(t *testing.T) {
			t.Parallel()
			terminal(t)
		})
		for _, harness := range harnesses {
			for name, test := range map[string]func(*testing.T, string){
				"%s session continues":                    continues,
				"idle %s session sleeps and recalls":      sleeps,
				"%s agent uses MCP servers":               mcpServers,
				"%s agent calls an agent":                 agentCalls,
				"%s session turns MCP servers on and off": sessionMcpServers,
				"%s harness that hangs is ended alone":    hung,
			} {
				t.Run(fmt.Sprintf(name, harness), func(t *testing.T) {
					t.Parallel()
					test(t, harness)
				})
			}
		}
		for name, test := range map[string]func(*testing.T){
			"a sandbox reaches only the hosts that it may": egress,
			"a turn is cancelled":                          cancel,
			"a sandbox that runs out of memory says so":    outOfMemory,
			"a failed turn says why":                       failure,
			"a session is ended":                           ended,
			"a client follows a turn again":                resubscribes,
			"the CLI talks to an agent":                    commandLine,
			"an agent uses the API only to call agents":    onlyCalls,
			"a Space makes and deletes a space":            spacesFollowDeclarations,
			"a space's secret store gives values by key":   secretStore,
			"a client follows a space and a session":       follows,
			"a message gives the agent a file":             files,
			"a session's workspace is read and changed":    workspace,
			"a picture and a request are whole":            longValues,
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				test(t)
			})
		}
	})
}

// unique returns prefix with a random suffix.
func unique(prefix string) string {
	return prefix + "-" + strings.ToLower(rand.Text())[:8]
}

// In a new cluster, the first sandbox of a harness may take longer to start
// than a turn waits for it, so the first turns are retried until one of each
// harness completes.
func installation(t *testing.T) {
	if count := len(pods(t, system, "app.kubernetes.io/name=aviary,app.kubernetes.io/component=supervisor")); count != 2 {
		t.Fatalf("the installation runs %d Supervisors, want 2; run `make e2e` to install Aviary", count)
	}
	for _, harness := range harnesses {
		t.Run(harness, func(t *testing.T) {
			t.Parallel()
			c := talk(t, agentOf(t, harness))
			before := metrics(t, "supervisor")
			for deadline := time.Now().Add(5 * time.Minute); ; {
				last := c.end(c.send("say ready").ID)
				if last.State == "completed" {
					break
				}
				if last.Failure["reason"] != "startup_timed_out" || time.Now().After(deadline) {
					t.Fatalf("no %s turn completed; the last one ended as %s %v", harness, last.State, last.Failure)
				}
				t.Logf("a %s turn ended as %s %v; retrying", harness, last.State, last.Failure)
			}

			ended := `aviary_turns_ended_total{harness="` + harness + `",reason="",state="completed"}`
			generated := `aviary_turn_generated_bytes_sum{harness="` + harness + `",state="completed"}`
			eventually(t, soon, "the Supervisors did not report the completed turn and its output", func() bool {
				after := metrics(t, "supervisor")
				return total(after, ended) > total(before, ended) && total(after, generated) > total(before, generated)
			})
			if total(metrics(t, "state-metrics"), `aviary_sandboxes{state="awake"}`) == 0 {
				t.Error("no awake sandbox reported")
			}
		})
	}
}

// Run alone so the followed turn identifies exactly one pod.
func handoff(t *testing.T) {
	const supervisors = "app.kubernetes.io/name=aviary,app.kubernetes.io/component=supervisor"
	eventually(t, soon, "expected a budget for one Supervisor eviction", func() bool {
		budget, err := cluster.PolicyV1().PodDisruptionBudgets(system).Get(ctx, "aviary-supervisor", metav1.GetOptions{})
		return err == nil && budget.Status.CurrentHealthy == 2 && budget.Status.DisruptionsAllowed == 1
	})
	// Background work outlives the Supervisor too, where a harness reports it.
	var c *conversation
	var children []v1.Work
	word := unique("child")
	for _, harness := range harnesses {
		c = talk(t, agentOf(t, harness))
		// A harness can make an additional model request to name a new session.
		c.run("say ready")
		if tracked := workOf(t, c.session, false).Tracked; tracked != nil && *tracked {
			children = twoSubagents(t, c, word)
			break
		}
	}
	words := unique("start") + strings.Repeat(" word", 24) + " " + unique("end")
	message := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("drawl "+words))
	task := c.tell(message)
	eventually(t, patience, "no partial output before handoff", func() bool {
		read, err := c.remote.GetTask(ctx, &a2a.GetTaskRequest{ID: task.ID})
		return err == nil && read.Status.State == a2a.TaskStateWorking && len(read.Artifacts) > 0
	})

	var owner *corev1.Pod
	for _, pod := range pods(t, system, supervisors) {
		count := total(podMetrics(t, pod.Name), "aviary_turns_followed{")
		if count == 0 {
			continue
		}
		if count != 1 || owner != nil {
			t.Fatal("cannot identify a single follower")
		}
		owner = &pod
	}
	if owner == nil {
		t.Fatal("no Supervisor follows the running turn")
	}
	start := time.Now()
	t.Logf("replacing %s while it follows %s", owner.Name, task.ID)
	if err := cluster.CoreV1().Pods(system).EvictV1(ctx, &policyv1.Eviction{
		ObjectMeta:    metav1.ObjectMeta{Name: owner.Name, Namespace: system},
		DeleteOptions: &metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &owner.UID}},
	}); err != nil {
		t.Fatal(err)
	}
	eventually(t, patience, "the replacement Supervisors did not become ready", func() bool {
		ready := 0
		for _, pod := range pods(t, system, supervisors) {
			if pod.UID == owner.UID {
				return false
			}
			for _, condition := range pod.Status.Conditions {
				if condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue {
					ready++
				}
			}
		}
		return ready == 2
	})
	// A sender that missed the first reply retries against a surviving replica.
	if retry := c.tell(message); retry.ID != task.ID || retry.ContextID != task.ContextID {
		t.Fatalf("retry after replacement returned %s in %s, want %s in %s", retry.ID, retry.ContextID, task.ID, task.ContextID)
	}
	end := c.end(task.ID)
	if end.State != "completed" || end.Incomplete || strings.Join(strings.Fields(end.said()), " ") != words {
		t.Fatalf("after replacement: %s %v, said %q", end.State, end.Failure, end.said())
	}
	eventually(t, soon, "no surviving Supervisor recorded the end of the turn", func() bool {
		for _, line := range supervisorLog(t) {
			if line["msg"] == "turn ended" && line["turn"] == end.ID {
				return true
			}
		}
		return false
	})
	calls := 0
	for _, line := range logOf(t, "aviary-e2e", "app.kubernetes.io/name=mock-llm", "mock-llm") {
		if line["msg"] == "answered" && line["text"] == words {
			calls++
		}
	}
	if calls != 1 {
		t.Fatalf("the model received %d requests for %q, want 1", calls, words)
	}
	t.Logf("completed %s after %s with one model call", task.ID, time.Since(start))
	if children != nil {
		stopFirst(t, c, children)
		finishSecond(t, c, children, word)
	}
	if next := c.run("say next"); next.Seq != end.Seq+1 || strings.TrimSpace(next.said()) != "next" {
		t.Fatalf("unexpected next turn: %+v", next)
	}
}

// A session keeps its conversation and its files across turns in its own
// sandbox, and the agent gets its instructions in every turn.
func continues(t *testing.T, harness string) {
	word, content, file := unique("plum"), unique("content"), unique("note")+".txt"
	agent := agentOf(t, harness, func(a *v1.Agent) { a.Instructions = "The word of the day is " + word + "." })
	c := talk(t, agent)
	write := fmt.Sprintf("run printf %s > %s", content, file)
	first := c.run(write)
	// A harness reports the usage of one model response or of all of them,
	// and every mock-llm response reports the same usage.
	answers := first.Usage["total_tokens"] / 18
	if answers < 1 || first.Usage["input_tokens"] != 11*answers || first.Usage["output_tokens"] != 7*answers {
		t.Errorf("first turn usage = %v, want 11 input and 7 output tokens per model response", first.Usage)
	}
	if second := c.run("recall"); !strings.Contains(second.said(), write) {
		t.Errorf("the second turn did not recall the first: said %q", second.said())
	}
	third := c.run("run cat " + file)
	if !strings.Contains(third.said(), content) || !strings.Contains(third.tools(), content) {
		t.Errorf("the third turn did not read the file of the first: said %q, tool calls %s", third.said(), third.tools())
	}
	checkTimes(t, third)
	if fourth := c.run("find " + word); !strings.Contains(fourth.said(), "present") {
		t.Errorf("the model was not sent the agent's instructions: said %q", fourth.said())
	}
}

// A client uploads a file for a message, which the object storage keeps.
// The message that names the file has it written into the sandbox of its
// turn, where the agent reads it, and the client reads the file back at its
// URL.
func files(t *testing.T) {
	agent := agentOf(t, harnesses[0])
	content := unique("content")
	upload, err := http.NewRequestWithContext(ctx, "POST", apiURL+"/v1/agents/"+agent+"/files?name=notes.txt", strings.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	upload.Header.Set("Content-Type", "text/plain")
	uploaded, err := http.DefaultClient.Do(upload)
	if err != nil {
		t.Fatal(err)
	}
	var file v1.File
	err = json.NewDecoder(uploaded.Body).Decode(&file)
	uploaded.Body.Close()
	if uploaded.StatusCode != http.StatusCreated || err != nil || file.URL == "" {
		t.Fatalf("upload: status %d, %+v, %v", uploaded.StatusCode, file, err)
	}
	c := talk(t, agent)
	read := c.end(c.send("run cat /home/.attachments/1/notes.txt", &a2a.Part{Content: a2a.URL(file.URL)}).ID)
	if read.State != "completed" || !strings.Contains(read.tools(), content) {
		t.Errorf("the turn that names the file ended as %s %v, with tool calls %s; want the file read", read.State, read.Failure, read.tools())
	}
	downloaded, err := http.Get(file.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer downloaded.Body.Close()
	if body, err := io.ReadAll(downloaded.Body); downloaded.StatusCode != http.StatusOK || err != nil || string(body) != content {
		t.Errorf("download: status %d, %q, %v; want the file", downloaded.StatusCode, body, err)
	}
}

// What is too long for the record of a turn is at an address of its own: a
// picture that the agent looks at, and a command that it asks a person to
// allow, which runs as it was shown.
func longValues(t *testing.T) {
	// This harness gives a picture as its file has it, and asks before it runs
	// a command if a file of the workspace says so.
	const harness = "opencode"
	if !slices.Contains(harnesses, harness) {
		t.Skipf("the installation has no %s", harness)
	}
	agent := agentOf(t, harness)
	c := talk(t, agent)
	c.run("say ready")
	write := func(name string, content []byte) {
		t.Helper()
		if status, _, answer := asked(t, "PUT", c.session, "/content?path="+name, bytes.NewReader(content)); status != http.StatusCreated {
			t.Fatalf("write %s: %d %s", name, status, answer)
		}
	}
	record := func(id string) v1.Turn {
		t.Helper()
		var listed v1.Turns
		if status := request(t, "GET", "/v1/sessions/"+c.session+"/turns?turn="+id, "", &listed); status != http.StatusOK || len(listed.Turns) != 1 {
			t.Fatalf("read turn %s: status %d, %d turns", id, status, len(listed.Turns))
		}
		return listed.Turns[0]
	}
	// The value at the place in one of the turn's items.
	value := func(of v1.Turn, place, query string) []byte {
		t.Helper()
		for _, each := range of.Excerpts {
			if strings.HasSuffix(each.At, place) {
				status, body := exchange(t, "", "GET", fmt.Sprintf("/v1/sessions/%s/turns/%s/bodies/%s?end=%d%s", c.session, of.ID, each.ID, each.End, query), "")
				if status != http.StatusOK {
					t.Fatalf("read %+v: %d %.200s", each, status, body)
				}
				return body
			}
		}
		t.Fatalf("the turn ended as %s with no long value at %s: %+v", of.State, place, of.Excerpts)
		return nil
	}

	noise := image.NewNRGBA(image.Rect(0, 0, 800, 800))
	if _, err := rand.Read(noise.Pix); err != nil {
		t.Fatal(err)
	}
	var picture bytes.Buffer
	if err := png.Encode(&picture, noise); err != nil {
		t.Fatal(err)
	}
	write("noise.png", picture.Bytes())
	looked := c.run("read /home/workspace/noise.png")
	if shown := value(record(looked.ID), "/data", "&decode=base64"); !bytes.Equal(shown, picture.Bytes()) {
		t.Errorf("the turn shows a picture of %d bytes, want the file of %d", len(shown), picture.Len())
	}

	// A harness reads its settings as it starts, and other instructions of its
	// agent start another one.
	write("opencode.json", []byte(`{"permission": {"bash": "ask"}}`))
	var asks v1.Agent
	request(t, "GET", "/v1/agents/"+agent, "", &asks)
	asks.Instructions = "Ask first."
	changed, err := json.Marshal(asks)
	if err != nil {
		t.Fatal(err)
	}
	if status := request(t, "PUT", "/v1/agents/"+agent, string(changed), nil); status != http.StatusOK {
		t.Fatalf("change the agent's instructions: status %d", status)
	}
	command := "echo '" + strings.Repeat("a long line of a command\n", 4000) + "the end' | wc -c"
	task := c.send("run " + command)
	var asking v1.Turn
	eventually(t, patience, "the agent did not ask before it ran the command", func() bool {
		asking = record(string(task.ID))
		return asking.Waiting || asking.EndedAt != nil
	})
	if shown := value(asking, "/tool_call/input/command", ""); string(shown) != command {
		t.Errorf("the request shows %d bytes of the command, want %d", len(shown), len(command))
	}
	c.tell(a2a.NewMessageForTask(a2a.MessageRoleUser, task, a2a.NewTextPart("allow once")))
	if allowed := c.end(task.ID); allowed.State != "completed" || !strings.Contains(allowed.said(), "100008") {
		t.Errorf("the turn whose command was allowed ended as %s %v, and said %q", allowed.State, allowed.Failure, allowed.said())
	}
}

// What a turn leaves running goes on beside the next turns, and keeps its
// sandbox awake while that of an idle session sleeps. A client follows it
// over the API and stops one piece alone. The agent goes on by itself when
// the other has ended.
func background(t *testing.T, harness string) {
	agent := agentOf(t, harness)
	peer := talk(t, agent)
	peer.run("say idle")
	flag, status := execute(t, peer.session, false, "sh", "-ec", `test -n "$AVIARY_HARNESS_COMMAND"; if test "${AVIARY_ACP_VERSION:-1}" = 2; then echo 2; else echo "${AVIARY_ACP_SUBAGENTS:-0}"; fi`)
	if flag != "0\n" && flag != "1\n" && flag != "2\n" {
		t.Fatalf("read image declaration: %q %s", flag, status)
	}
	if tracked := workOf(t, peer.session, false).Tracked; tracked == nil || *tracked != (flag != "0\n") {
		t.Fatalf("the image declares %q, and the session reports its background work: %v", flag, tracked)
	}
	if flag == "0\n" {
		t.Skip("image does not declare ACP subagents")
	}
	var shell *conversation
	var command v1.Work
	var read int64
	if flag == "2\n" {
		shell = talk(t, agent)
		began := shell.run("terminal echo up; until test -e ready; do sleep 0.2; done; echo down")
		eventually(t, soon, "the output of the background command is not listed", func() bool {
			work := workOf(t, shell.session, false).Work
			if len(work) != 1 {
				return false
			}
			command = work[0]
			var printed string
			printed, read = toldBy(t, shell.session, command, 0)
			return strings.Contains(printed, "up")
		})
		if command.Kind != v1.WorkTerminal || command.State != v1.WorkRunning || command.TurnID != began.ID || !strings.Contains(command.Title, "echo up") {
			t.Errorf("the background command is listed as %+v", command)
		}
	}
	c := talk(t, agent)
	word := unique("child")
	children := twoSubagents(t, c, word)
	eventually(t, 2*time.Minute, "idle peer did not sleep", func() bool {
		return sessionOf(t, peer.session).Sandbox == "asleep"
	})
	if shell != nil {
		if sessionOf(t, shell.session).Sandbox != "awake" {
			t.Fatal("the sandbox slept with a running terminal")
		}
		if reply := shell.run("say second"); strings.TrimSpace(reply.said()) != "second" {
			t.Fatalf("unexpected reply during terminal work: %+v", reply)
		}
		execute(t, shell.session, false, "touch", "ready")
		eventually(t, soon, "the background command did not end", func() bool {
			ended := workOf(t, shell.session, true).Work
			return len(ended) == 1 && ended[0].ID == command.ID
		})
		if printed, _ := toldBy(t, shell.session, command, read); !strings.Contains(printed, "down") || strings.Contains(printed, "up") {
			t.Errorf("the command then printed %q", printed)
		}
	}
	if sessionOf(t, c.session).Sandbox != "awake" {
		t.Fatal("the sandbox slept with an active child")
	}

	words := unique("talk") + strings.Repeat(" word", 12)
	task := c.send("drawl " + words)
	eventually(t, patience, "the next turn did not begin to answer", func() bool {
		began, err := c.remote.GetTask(ctx, &a2a.GetTaskRequest{ID: task.ID})
		return err == nil && len(began.Artifacts) > 0
	})
	stopFirst(t, c, children)
	if next := c.end(task.ID); next.State != "completed" || strings.Join(strings.Fields(next.said()), " ") != words {
		t.Fatalf("the turn during which a subagent was stopped: %+v", next)
	}
	finishSecond(t, c, children, word)
	if flag == "2\n" {
		eventually(t, soon, "the agent did not go on after its subagent", func() bool {
			var turns v1.Turns
			request(t, "GET", "/v1/sessions/"+c.session+"/turns?turn="+string(task.ID), "", &turns)
			return len(turns.Turns) == 1 && slices.ContainsFunc(turns.Turns[0].FollowUps, func(w v1.Work) bool {
				return w.EndedAt != nil && w.StopReason == "end_turn" && w.Events != nil && len(w.Events.Events) > 0
			})
		})
	}
	eventually(t, 2*time.Minute, "a sandbox stayed awake after its work ended", func() bool {
		return sessionOf(t, c.session).Sandbox == "asleep" && (shell == nil || sessionOf(t, shell.session).Sandbox == "asleep")
	})
	if session := sessionOf(t, c.session); session.Background != nil {
		t.Errorf("work goes on in a session that sleeps: %+v", session.Background)
	}
}

// twoSubagents has the agent start a subagent in each of two turns, and
// returns them as the session lists them. The first runs until it is stopped,
// and the second until finishSecond, and then says the word.
func twoSubagents(t *testing.T, c *conversation, word string) []v1.Work {
	t.Helper()
	turns := []turn{
		c.run("background run until test -e never; do sleep 0.2; done"),
		c.run("background run until test -e ready; do sleep 0.2; done; echo " + word),
	}
	var work []v1.Work
	eventually(t, soon, "the subagents are not listed", func() bool {
		work = workOf(t, c.session, false).Work
		return len(work) == 2
	})
	for i, child := range work {
		if child.Kind != v1.WorkSubagent || child.State != v1.WorkRunning || child.TurnID != turns[i].ID || !child.Cancellable {
			t.Fatalf("subagent %d is listed as %+v", i+1, child)
		}
		if began := itemsOf(t, turns[i], "subagent"); len(began) != 1 || began[0]["id"] != child.SubagentID {
			t.Errorf("the turn that gave subagent %s its work has the subagents %v", child.SubagentID, began)
		}
	}
	return work
}

// stopFirst stops the first subagent alone, which every client is told.
func stopFirst(t *testing.T, c *conversation, children []v1.Work) {
	t.Helper()
	events := follow(t, "/v1/sessions/"+c.session+"/events")
	toldOf(t, events, "background", children[0].ID)
	var stopped v1.Work
	if status := request(t, "POST", "/v1/sessions/"+c.session+"/work/"+children[0].ID+"/cancel", "", &stopped); status != http.StatusOK || stopped.Cancel == nil {
		t.Fatalf("stop a subagent: status %d, %+v", status, stopped)
	}
	toldOf(t, events, "work", `"stop_reason":"cancelled"`)
	if ended := workOf(t, c.session, true).Work; len(ended) != 1 || ended[0].ID != children[0].ID || ended[0].State != v1.WorkEnded {
		t.Fatalf("after the first subagent was stopped, the session lists as ended: %+v", ended)
	}
	if left := workOf(t, c.session, false).Work; len(left) != 1 || left[0].ID != children[1].ID || left[0].State != v1.WorkRunning {
		t.Fatalf("after the first subagent was stopped, the session lists: %+v", left)
	}
}

// finishSecond lets the second subagent end, and reads what it said.
func finishSecond(t *testing.T, c *conversation, children []v1.Work, word string) {
	t.Helper()
	_, read := toldBy(t, c.session, children[1], 0)
	execute(t, c.session, false, "touch", "ready")
	eventually(t, soon, "the second subagent did not end", func() bool {
		ended := workOf(t, c.session, true).Work
		return len(ended) == 2 && ended[0].ID == children[1].ID && ended[0].StopReason == "end_turn"
	})
	if said, _ := toldBy(t, c.session, children[1], read); !strings.Contains(said, word) {
		t.Fatalf("the second subagent said %q, want %s", said, word)
	}
}

// A session whose sandbox has slept recalls its conversation when it wakes,
// from the snapshot of its sandbox, and the turn from before is not marked
// forgotten. Its sandbox may sleep again as soon as the turn has ended, to
// make room for the turns of the other tests.
func sleeps(t *testing.T, harness string) {
	c := talk(t, agentOf(t, harness))
	said := "say " + unique("before")
	c.run(said)
	eventually(t, 2*time.Minute, "the idle session's sandbox did not sleep", func() bool {
		return sessionOf(t, c.session).Sandbox == "asleep"
	})
	if recalled := c.run("recall"); !strings.Contains(recalled.said(), said) {
		t.Errorf("the session did not recall its turn before it slept: said %q", recalled.said())
	}
	var turns v1.Turns
	request(t, "GET", "/v1/sessions/"+c.session+"/turns", "", &turns)
	for _, turn := range turns.Turns {
		if turn.ForgottenAt != nil {
			t.Errorf("turn %d of the session is marked forgotten at %s", turn.Seq, turn.ForgottenAt)
		}
	}
}

// An agent uses the tools of an MCP server over HTTP, whose requests carry
// the server's headers, and of one over stdio, which the harness runs in the
// sandbox. The sandbox holds neither the provider's key nor the values of
// the headers: the egress gateway puts them into the requests.
func mcpServers(t *testing.T, harness string) {
	probe, word := unique("probe"), unique("word")
	key := "Bearer " + mockKey
	web := create(t, "/v1/mcp-servers", v1.McpServer{
		Name: "web", Transport: v1.TransportHTTP, URL: "http://" + mcpHost + "/mcp",
		Headers: []v1.Header{{Name: "authorization", Credential: *secret(key)}, {Name: "x-probe", Credential: v1.Credential{Value: probe}}},
	})
	local := create(t, "/v1/mcp-servers", v1.McpServer{
		Name: "local", Transport: v1.TransportStdio, Command: "uvx",
		Args: []string{"--no-index", "--with", probeURL, "python", "-m", "aviary_probe.mcp"},
		Env:  map[string]string{"PROBE_WORD": word},
	})
	c := talk(t, agentOf(t, harness, func(a *v1.Agent) { a.McpServers = []string{web, local} }))
	if heard := c.run(`use web headers {"names": ["x-probe"]}`); !strings.Contains(heard.said(), "x-probe: "+probe) {
		t.Errorf("the server over HTTP did not get the header: said %q", heard.said())
	}
	if heard := c.run(`use local variables {"names": ["PROBE_WORD"]}`); !strings.Contains(heard.said(), "PROBE_WORD: "+word) {
		t.Errorf("the server over stdio did not get its environment: said %q", heard.said())
	}
	environment := c.run("run env")
	seen := environment.said() + environment.tools()
	if !strings.Contains(seen, "AVIARY_LLM_BASE_URL="+mockURL) || strings.Contains(seen, mockKey) || strings.Contains(seen, probe) {
		t.Errorf("the sandbox's environment = %s, want the provider's URL and neither its key nor a header's value", seen)
	}
}

// A session turns an MCP server of its space on, and off, for its next
// turns, which its harness takes as it starts again, and its events tell the
// servers that are on.
func sessionMcpServers(t *testing.T, harness string) {
	probe := unique("probe")
	web := create(t, "/v1/mcp-servers", v1.McpServer{
		Name: "web", Transport: v1.TransportHTTP, URL: "http://" + mcpHost + "/mcp",
		Headers: []v1.Header{{Name: "authorization", Credential: *secret("Bearer " + mockKey)}, {Name: "x-probe", Credential: v1.Credential{Value: probe}}},
	})
	c := talk(t, agentOf(t, harness))
	use := `use web headers {"names": ["x-probe"]}`
	if without := c.run(use); strings.Contains(without.said(), probe) {
		t.Fatalf("the session reached the server before it turned it on: said %q", without.said())
	}
	told := follow(t, "/v1/sessions/"+c.session+"/events")
	turn := func(enabled bool) {
		t.Helper()
		if status := request(t, "PUT", "/v1/sessions/"+c.session+"/mcp-servers/"+web, fmt.Sprintf(`{"enabled": %t}`, enabled), nil); status != http.StatusOK {
			t.Fatalf("PUT of the session's server: status %d", status)
		}
	}
	turn(true)
	toldOf(t, told, "session", `"id":"`+web+`"`)
	if with := c.run(use); !strings.Contains(with.said(), "x-probe: "+probe) {
		t.Errorf("the server that the session turned on did not get its header: said %q", with.said())
	}
	turn(false)
	if off := c.run(use); strings.Contains(off.said(), "x-probe: "+probe) {
		t.Errorf("the session reached the server that it turned off: said %q", off.said())
	}
}

// A client follows a space and a session as they change, by any client: the
// space's agents and the sessions of its agents, and a session's title. A
// session also tells how much of its sandbox is in use while a turn runs.
func follows(t *testing.T) {
	space := follow(t, "/v1/spaces/default/events")
	agent := agentOf(t, harnesses[0])
	toldOf(t, space, "agent", `"id":"`+agent+`"`)
	c := talk(t, agent)
	c.run("say hello")
	toldOf(t, space, "session", `"id":"`+c.session+`"`)
	session := follow(t, "/v1/sessions/"+c.session+"/events")
	toldOf(t, session, "session", `"id":"`+c.session+`"`)
	title := unique("title")
	if status := request(t, "PUT", "/v1/sessions/"+c.session, `{"title": "`+title+`"}`, nil); status != http.StatusOK {
		t.Fatalf("PUT of the session's title: status %d", status)
	}
	toldOf(t, session, "session", title)
	toldOf(t, space, "session", title)
	c.run("run sleep 5")
	toldOf(t, session, "resources", `"memory":{"used":`)
}

// fetch is the instruction that has the agent get a URL in its sandbox and
// print the response's status, or that it failed.
const fetch = `run node -e "fetch(process.argv[1]).then(r => console.log('status', r.status), () => console.log('failed'))" `

// A sandbox reaches only the hosts that it may: the installation's, its
// agent's provider and its space's MCP servers. The egress gateway logs each
// request with the turn, session and agent that it is for.
func egress(t *testing.T) {
	agent := agentOf(t, harnesses[0])
	c := talk(t, agent)
	allowed := c.run(fetch + "http://" + mockHost + "/healthz")
	if !strings.Contains(allowed.said(), "status 200") {
		t.Errorf("fetch of an allowed host: said %q, want status 200", allowed.said())
	}
	refused := c.run(fetch + "http://example.com/")
	if said := refused.said(); !strings.Contains(said, "failed") && !strings.Contains(said, "status 403") {
		t.Errorf("fetch of a host that is not allowed: said %q, want it failed or refused", said)
	}
	var logged map[string]any
	eventually(t, soon, "the egress gateway did not log the request to "+mockHost, func() bool {
		for _, line := range egressLog(t) {
			if line["turn"] == allowed.ID && line["authority"] == mockHost && line["path"] == "/healthz" {
				logged = line
				return true
			}
		}
		return false
	})
	if logged["session"] != c.session || logged["agent"] != agent || logged["space"] != "default" {
		t.Errorf("the log of the request = %v, want the session %s, the agent %s and the space default", logged, c.session, agent)
	}
}

// The instructions that have the agent call the API from its sandbox, at the
// address of the agents that it is given, and print the response: a message
// to the agent that follows, with the placeholder that the egress gateway
// replaces with the sandbox's token; the list of agents under /v1, with it;
// and the card of the agent that follows, without it.
const (
	call = `run node -e "fetch(process.env.AVIARY_A2A_URL + '/' + process.argv[1], {method: 'POST', ` +
		`headers: {'content-type': 'application/json', 'a2a-version': '1.0', authorization: 'Bearer ' + process.env.AVIARY_A2A_TOKEN}, ` +
		`body: JSON.stringify({jsonrpc: '2.0', id: 1, method: 'SendMessage', params: {message: {messageId: 'call-' + Date.now(), role: 'ROLE_USER', parts: [{text: 'say pong'}]}}})})` +
		`.then(r => r.text().then(b => console.log('status', r.status, b)), e => console.log('failed', e.message))" `
	listAgents = `run node -e "fetch(process.env.AVIARY_A2A_URL.replace('/a2a/agents', '/v1/agents'), {headers: {authorization: 'Bearer ' + process.env.AVIARY_A2A_TOKEN}})` +
		`.then(r => console.log('status', r.status), e => console.log('failed', e.message))"`
	tokenless = `run node -e "fetch(process.env.AVIARY_A2A_URL + '/' + process.argv[1] + '/.well-known/agent-card.json')` +
		`.then(r => console.log('status', r.status), e => console.log('failed', e.message))" `
)

// An agent calls another agent over A2A from its sandbox, and the turn and
// the session that it opens name the ones from which it called. The harness
// starts again for a sender that shows surfaces, and can tell of its session
// before the turn, which must not hide the turn that calls.
func agentCalls(t *testing.T, harness string) {
	callee := agentOf(t, harnesses[0])
	c := talk(t, agentOf(t, harness, func(a *v1.Agent) { a.A2UI = true }))
	c.run("say hello")
	calling := c.end(c.tell(showing(call + callee)).ID)
	if said := calling.said(); !strings.Contains(said, "status 200") || !strings.Contains(said, "pong") {
		t.Errorf("a call of another agent: said %q, want status 200 and the other agent's answer", said)
	}
	var made v1.Calls
	if status := request(t, "GET", "/v1/sessions/"+c.session+"/calls", "", &made); status != http.StatusOK || len(made.Calls) != 1 {
		t.Fatalf("the calls that the session's agent made: status %d, %+v, want one", status, made)
	}
	if turn, opened := made.Calls[0].Turn, made.Calls[0].Session; turn.ParentTurn != calling.ID || opened.AgentID != callee ||
		opened.ParentSession != c.session || opened.RootSession != c.session {
		t.Errorf("the turn %s called %+v in %+v, want a turn of its own in a session with %s as its parent and its root", calling.ID, turn, opened, c.session)
	}
}

// The rest of the API refuses agents, a sandbox's request without the token
// is refused, and a turn calls agents only so many times.
func onlyCalls(t *testing.T) {
	agent := agentOf(t, harnesses[0])
	c := talk(t, agent)
	if said := c.run(listAgents).said(); !strings.Contains(said, "status 403") {
		t.Errorf("an agent's request under /v1: said %q, want status 403", said)
	}
	if said := c.run(tokenless + agent).said(); !strings.Contains(said, "status 401") {
		t.Errorf("a sandbox's request without the token: said %q, want status 401", said)
	}

	// Queue calls back into this session. None can release its reservation
	// before the calling turn ends, whichever Supervisor handles each POST.
	const delegate = `run node -e "(async () => {for (let id = 1; id <= 8; id++) {` +
		`const message = {messageId: 'child-' + id, contextId: process.argv[2], role: 'ROLE_USER', parts: [{text: 'say child'}]};` +
		`const reply = await fetch(process.env.AVIARY_A2A_URL + '/' + process.argv[1], {method: 'POST', ` +
		`headers: {'content-type': 'application/json', 'a2a-version': '1.0', authorization: 'Bearer ' + process.env.AVIARY_A2A_TOKEN}, ` +
		`body: JSON.stringify({jsonrpc: '2.0', id, method: 'SendMessage', params: {message, configuration: {returnImmediately: true}}})});` +
		`const body = await reply.json(); if (body.error) {console.log('refused', id, JSON.stringify(body.error)); break}}})()" `
	parent := c.run(delegate + agent + " " + c.session)
	if said := parent.said(); !strings.Contains(said, "refused 8") || !strings.Contains(said, "delegation_limit") {
		t.Fatalf("unexpected delegation result %q", said)
	}
	if next := c.run("say next"); next.Seq != parent.Seq+8 || strings.TrimSpace(next.said()) != "next" {
		t.Fatalf("unexpected turn after delegated work: %+v", next)
	}
}

// A turn that is cancelled stops, and the session takes its next message.
func cancel(t *testing.T) {
	c := talk(t, agentOf(t, harnesses[0]))
	task := c.send("drawl " + strings.Repeat("word ", 200))
	eventually(t, patience, "the turn did not begin to say something", func() bool {
		read, err := c.remote.GetTask(ctx, &a2a.GetTaskRequest{ID: task.ID})
		return err == nil && len(read.Artifacts) > 0
	})
	cancelled, err := c.remote.CancelTask(ctx, &a2a.CancelTaskRequest{ID: task.ID})
	if err != nil || cancelled.Status.State != a2a.TaskStateCanceled {
		t.Fatalf("cancel: %v, %v", cancelled, err)
	}
	if next := c.run("say next"); !strings.Contains(next.said(), "next") {
		t.Errorf("the turn after the cancelled one said %q", next.said())
	}
}

// A harness that does not hear of a cancellation is ended with what it runs,
// and only that: the session goes on with its files and its conversation.
func hung(t *testing.T, harness string) {
	c := talk(t, agentOf(t, harness))
	c.run("run echo kept > kept.txt")
	// The command stops every process of the harness but itself.
	task := c.send("run kill -STOP -1; while sleep 0.2; do echo tick >> ticks.txt; done")
	eventually(t, patience, "the command did not run", func() bool {
		output, _ := execute(t, c.session, false, "ls")
		return strings.Contains(output, "ticks.txt")
	})
	cancelled, err := c.remote.CancelTask(ctx, &a2a.CancelTaskRequest{ID: task.ID})
	if err != nil || cancelled.Status.State != a2a.TaskStateCanceled {
		t.Fatalf("cancel: %v, %v", cancelled, err)
	}
	if output, status := execute(t, c.session, false, "cat", "kept.txt"); output != "kept\n" {
		t.Errorf("the file of the turn before is %q, %s", output, status)
	}
	const quiet = `before=$(wc -l < ticks.txt); sleep 1; test "$before" = "$(wc -l < ticks.txt)" && echo quiet`
	if output, status := execute(t, c.session, false, "sh", "-c", quiet); output != "quiet\n" {
		t.Errorf("what the harness ran goes on: %q, %s", output, status)
	}
	if next := c.run("recall"); !strings.Contains(next.said(), "kept.txt") {
		t.Errorf("the next harness recalls %q", next.said())
	}
}

// Only Substrate's words tell that a sandbox crashed at its memory limit.
func outOfMemory(t *testing.T) {
	const series = `aviary_sandboxes_crashed_total{reason="out_of_memory"}`
	c := talk(t, agentOf(t, harnesses[0]))
	before := total(metrics(t, "supervisor"), series)
	failed := c.end(c.send(`run python3 -c "import time; held = b'x' * (3 << 30); time.sleep(600)"`).ID)
	if failed.State != "failed" || failed.Failure["reason"] != "out_of_memory" {
		t.Errorf("the turn ended as %s %v, want failed with out_of_memory", failed.State, failed.Failure)
	}
	if after := total(metrics(t, "supervisor"), series); after <= before {
		t.Errorf("%s = %v, and %v before the crash", series, after, before)
	}
	c.run("say again")
}

// A turn whose model refuses fails with the harness's error, and the session
// takes its next message.
func failure(t *testing.T) {
	c := talk(t, agentOf(t, harnesses[0]))
	failed := c.end(c.send("fail the model is out of order").ID)
	if failed.State != "failed" || failed.Failure["reason"] != "harness_error" {
		t.Errorf("the turn ended as %s %v, want failed with harness_error", failed.State, failed.Failure)
	}
	c.run("say again")
}

func ended(t *testing.T) {
	c := talk(t, agentOf(t, harnesses[0]))
	c.run("say hello")
	var session v1.Session
	if status := request(t, "DELETE", "/v1/sessions/"+c.session, "", &session); status != http.StatusOK || session.EndedAt == nil ||
		session.Sandbox != "" {
		t.Fatalf("end the session: status %d, %+v; want its sandbox gone", status, session)
	}
	message := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("say hello"))
	message.ContextID = c.session
	if _, err := c.remote.SendMessage(ctx, &a2a.SendMessageRequest{Message: message}); codeOf(err) != "session_ended" {
		t.Errorf("a message to an ended session: %v", err)
	}
}

// A client that follows a turn again gets what the agent has said, and what
// follows.
func resubscribes(t *testing.T) {
	c := talk(t, agentOf(t, harnesses[0]))
	words := strings.Repeat("word ", 20)
	task := c.send("drawl " + words)
	eventually(t, patience, "the turn did not begin to say something", func() bool {
		read, err := c.remote.GetTask(ctx, &a2a.GetTaskRequest{ID: task.ID})
		return err == nil && len(read.Artifacts) > 0
	})
	var said strings.Builder
	var last a2a.TaskState
	for event, err := range c.remote.SubscribeToTask(ctx, &a2a.SubscribeToTaskRequest{ID: task.ID}) {
		if err != nil {
			t.Fatal(err)
		}
		switch event := event.(type) {
		case *a2a.Task:
			for _, artifact := range event.Artifacts {
				for _, part := range artifact.Parts {
					said.WriteString(part.Text())
				}
			}
		case *a2a.TaskArtifactUpdateEvent:
			for _, part := range event.Artifact.Parts {
				said.WriteString(part.Text())
			}
		case *a2a.TaskStatusUpdateEvent:
			last = event.Status.State
		}
	}
	if last != a2a.TaskStateCompleted || strings.Join(strings.Fields(said.String()), " ") != strings.TrimSpace(words) {
		t.Errorf("following the turn again: ended as %s, said %q", last, said.String())
	}
}

// The CLI registers an agent, talks to it, runs commands in its session's
// sandbox and copies a folder out of it.
func commandLine(t *testing.T) {
	command := filepath.Join(t.TempDir(), "aviary")
	build := exec.Command("go", "build", "-o", command, "aviary/cli")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the CLI: %v: %s", err, out)
	}
	aviary := func(args ...string) string {
		t.Helper()
		run := exec.CommandContext(context.WithoutCancel(ctx), command, append([]string{"--server", apiURL}, args...)...)
		run.Env = append(os.Environ(), "AVIARY_SERVER=")
		out, err := run.Output()
		if err != nil {
			var stderr []byte
			if failed, ok := err.(*exec.ExitError); ok {
				stderr = failed.Stderr
			}
			t.Fatalf("aviary %s: %v: %s", strings.Join(args, " "), err, stderr)
		}
		return string(out)
	}
	key := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(key, []byte(mockKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	name := unique("cli")
	aviary("providers", "create", "--name", name, "--url", mockURL, "--api-key-file", key)
	agent := strings.TrimSpace(aviary("agents", "create", "--name", name, "--harness", harnesses[0], "--provider", name, "--model", "mock", "-o", "yaml"))
	if !strings.Contains(agent, "name: "+name) {
		t.Fatalf("created agent = %s", agent)
	}
	if said := aviary("chat", name, "-m", "say hello from the CLI"); strings.TrimSpace(said) != "hello from the CLI" {
		t.Errorf("chat said %q", said)
	}
	listed := aviary("sessions", "list", name, "-o", "json")
	var sessions v1.Sessions
	if err := json.Unmarshal([]byte(listed), &sessions); err != nil || len(sessions.Sessions) != 1 {
		t.Fatalf("sessions of the agent = %s, %v", listed, err)
	}
	// Continuing the session shows its turns first.
	if shown := aviary("chat", name, "--session", sessions.Sessions[0].ID); strings.TrimSpace(shown) != "hello from the CLI" {
		t.Errorf("continuing the session showed %q", shown)
	}
	// The CLI must print the full answer once, even when the stream switches to a preview.
	session := sessions.Sessions[0].ID
	reply := strings.Repeat("한글 and text ", 640) + "end"
	if got := strings.TrimSpace(aviary("chat", name, "--session", session, "-m", "say "+reply)); got != reply {
		t.Errorf("the CLI did not reproduce the answer: got %d bytes, want %d", len(got), len(reply))
	}
	// A command runs in the session's sandbox with the CLI's input, and the
	// CLI exits with its exit code.
	if ran := aviary("shell", session, "--", "pwd"); ran != "/home/workspace\n" {
		t.Errorf("shell -- pwd printed %q", ran)
	}
	// It runs confined: the runner is out of sight, and its state read-only,
	// but the home is the agent's, where pip installs.
	if ran := aviary("shell", session, "--", "sh", "-c", "cat /proc/1/comm; (echo x > /home/.aviary/probe) 2>/dev/null || echo state read-only; mkdir -p /home/.local && echo x > /home/.local/probe && echo home"); ran != "bwrap\nstate read-only\nhome\n" {
		t.Errorf("a confined command printed %q", ran)
	}
	shell := exec.CommandContext(context.WithoutCancel(ctx), command, "--server", apiURL, "shell", session, "--", "sh", "-c", "cat; exit 3")
	shell.Env = append(os.Environ(), "AVIARY_SERVER=")
	shell.Stdin = strings.NewReader("typed")
	var exited *exec.ExitError
	if out, err := shell.Output(); string(out) != "typed" || !errors.As(err, &exited) || exited.ExitCode() != 3 {
		t.Errorf("shell -- sh = %q, %v; want typed, and the exit code 3", out, err)
	}
	// cp copies a folder out of the sandbox, without its links.
	aviary("shell", session, "--", "sh", "-c", "mkdir -p out/sub && echo one > out/a.txt && echo two > out/sub/b.txt && ln -s /etc/passwd out/link")
	copied := filepath.Join(t.TempDir(), "copied")
	aviary("cp", session+":out", copied)
	a, _ := os.ReadFile(filepath.Join(copied, "a.txt"))
	b, _ := os.ReadFile(filepath.Join(copied, "sub", "b.txt"))
	_, link := os.Lstat(filepath.Join(copied, "link"))
	if string(a) != "one\n" || string(b) != "two\n" || !os.IsNotExist(link) {
		t.Errorf("cp copied %q and %q, and the link (%v)", a, b, link)
	}
	aviary("sessions", "delete", session)
}

// A command in a terminal wakes up the sandbox of a session that sleeps, and
// has the terminal under gVisor and bubblewrap. A command reaches out through
// the runner's proxy and not around it, and the Supervisor logs its requests.
// The sandbox sleeps and wakes again once the command is over.
func terminal(t *testing.T) {
	c := talk(t, agentOf(t, harnesses[0]))
	c.run("say hello")
	asleep := func() bool { return sessionOf(t, c.session).Sandbox == "asleep" }
	eventually(t, 2*time.Minute, "the idle session's sandbox did not sleep", asleep)
	output, status := execute(t, c.session, true, "sh", "-c", "test -t 0 && test -t 1 && echo terminal")
	if !strings.HasPrefix(output, "terminal") || !strings.Contains(status, `"Success"`) {
		t.Errorf("the command printed %q and ended with %s; want a terminal", output, status)
	}
	reach := `node -e "fetch(process.argv[1]).then(r => console.log('status', r.status), () => console.log('failed'))" ` +
		"http://" + mockHost + "/healthz"
	output, status = execute(t, c.session, false, "sh", "-c", reach+"; env -u HTTP_PROXY -u http_proxy "+reach)
	if output != "status 200\nfailed\n" {
		t.Errorf("the fetches through the proxy and around it printed %q and ended with %s; want status 200, then failed", output, status)
	}
	var logged map[string]any
	eventually(t, soon, "the Supervisor did not log the command's request to "+mockHost, func() bool {
		for _, line := range supervisorLog(t) {
			if line["msg"] == "request of a command in a sandbox" && line["session"] == c.session && line["host"] == mockHost {
				logged = line
				return true
			}
		}
		return false
	})
	if logged["method"] != "GET" || logged["path"] != "/healthz" || logged["status"] != float64(200) ||
		logged["space"] != "default" || logged["sandbox"] == "" {
		t.Errorf("the log of the command's request = %v, want a GET of /healthz that the host answered with 200, in the space default", logged)
	}
	eventually(t, 2*time.Minute, "the sandbox did not sleep after the command", asleep)
	c.run("say again")
}

// execute runs the command in the session's sandbox, in a terminal if tty,
// and returns its output and the status with which it ended.
func execute(t *testing.T, session string, tty bool, command ...string) (output, status string) {
	t.Helper()
	query := url.Values{"command": command, "tty": {strconv.FormatBool(tty)}}
	conn, _, err := websocket.Dial(ctx, apiURL+"/v1/sessions/"+session+"/exec?"+query.Encode(),
		&websocket.DialOptions{Subprotocols: []string{"v5.channel.k8s.io"}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return output, status
		}
		switch data[0] {
		case 1:
			output += string(data[1:])
		case 3:
			status = string(data[1:])
		}
	}
}

// asked sends a request about the workspace of the session: at follows the
// workspace's path, and header holds a name and a value by turns. It returns
// the status, the headers and the body of the answer.
func asked(t *testing.T, method, session, at string, body io.Reader, header ...string) (int, http.Header, []byte) {
	t.Helper()
	sent, err := http.NewRequestWithContext(ctx, method, apiURL+"/v1/sessions/"+session+"/workspace"+at, body)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i+1 < len(header); i += 2 {
		sent.Header.Set(header[i], header[i+1])
	}
	response, err := http.DefaultClient.Do(sent)
	if err != nil {
		t.Fatalf("%s %s: %v", method, at, err)
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("%s %s: %v", method, at, err)
	}
	return response.StatusCode, response.Header, answer
}

// The workspace of a session's sandbox is read and changed over the API.
// What a command wrote there is listed, found, read and sent as a ZIP file,
// and a command finds what the API wrote, moved and deleted. A request
// wakes a sandbox that sleeps, and a link is followed only in the
// workspace.
func workspace(t *testing.T) {
	c := talk(t, agentOf(t, harnesses[0]))
	c.run("say hello")
	made := "mkdir -p src/util && printf 'package main' > src/main.go && printf 'package util' > src/util/strings.go && " +
		"printf '# Read me' > README.md && ln -s README.md latest && ln -s /etc/passwd elsewhere && echo made"
	if output, status := execute(t, c.session, false, "sh", "-c", made); output != "made\n" {
		t.Fatalf("the command that makes the files printed %q and ended with %s", output, status)
	}
	asleep := func() bool { return sessionOf(t, c.session).Sandbox == "asleep" }
	eventually(t, 2*time.Minute, "the idle session's sandbox did not sleep", asleep)

	// A listing wakes the sandbox: its directories first, and each kind by
	// name. A link is as what it names in the workspace, or a link.
	var listed v1.WorkspaceListing
	status, _, answer := asked(t, "GET", c.session, "", nil)
	if status != http.StatusOK || json.Unmarshal(answer, &listed) != nil {
		t.Fatalf("list the workspace of a sandbox that sleeps: %d %s", status, answer)
	}
	var names []string
	for _, entry := range listed.Entries {
		names = append(names, entry.Name+" "+entry.Type)
	}
	if want := "src directory, elsewhere symlink, latest file, README.md file"; strings.Join(names, ", ") != want {
		t.Errorf("the workspace lists %v, want %s", names, want)
	}
	if sandbox := sessionOf(t, c.session).Sandbox; sandbox != "awake" {
		t.Errorf("the sandbox whose workspace was listed is %q, want awake", sandbox)
	}
	readme := listed.Entries[len(listed.Entries)-1]
	if readme.Size == nil || *readme.Size != 9 || readme.Version == "" || time.Since(readme.ModifiedAt) > time.Hour {
		t.Errorf("the entry of README.md = %+v", readme)
	}

	var found v1.WorkspaceFound
	if status, _, answer := asked(t, "GET", c.session, "/search?query=STRINGS", nil); status != http.StatusOK ||
		json.Unmarshal(answer, &found) != nil || len(found.Entries) != 1 || found.Entries[0].Path != "src/util/strings.go" {
		t.Errorf("a search for STRINGS: %d %s", status, answer)
	}

	// A file whole, with its version, and by a range. Not one that a link
	// names outside the workspace.
	status, header, answer := asked(t, "GET", c.session, "/content?path=README.md", nil)
	if status != http.StatusOK || string(answer) != "# Read me" || header.Get("ETag") != `"`+readme.Version+`"` {
		t.Errorf("read README.md: %d %q, ETag %s, want the version %s", status, answer, header.Get("ETag"), readme.Version)
	}
	if status, header, answer := asked(t, "GET", c.session, "/content?path=src/main.go", nil, "Range", "bytes=8-"); status != http.StatusPartialContent ||
		string(answer) != "main" || header.Get("Content-Range") != "bytes 8-11/12" {
		t.Errorf("a range of src/main.go: %d %q %s", status, answer, header.Get("Content-Range"))
	}
	if status, _, answer := asked(t, "GET", c.session, "/content?path=elsewhere", nil); status != http.StatusNotFound {
		t.Errorf("read a link that leaves the workspace: %d %s", status, answer)
	}

	// A directory as a ZIP file.
	status, header, answer = asked(t, "GET", c.session, "/archive?path=src", nil)
	packed, err := zip.NewReader(bytes.NewReader(answer), int64(len(answer)))
	if status != http.StatusOK || err != nil {
		t.Fatalf("the archive of src: %d %s, %v", status, header.Get("Content-Type"), err)
	}
	contents := map[string]string{}
	for _, file := range packed.File {
		if opened, err := file.Open(); err == nil {
			content, _ := io.ReadAll(opened)
			opened.Close()
			contents[file.Name] = string(content)
		}
	}
	if contents["src/main.go"] != "package main" || contents["src/util/strings.go"] != "package util" {
		t.Errorf("the archive of src has %v", contents)
	}

	// A file is written, and replaced only as it was read. One that is
	// larger than a request to the runner at once goes through too.
	large := make([]byte, 8<<20)
	if _, err := rand.Read(large); err != nil {
		t.Fatal(err)
	}
	for at, content := range map[string][]byte{"notes/todo.md": []byte("first"), "data/large.bin": large} {
		if status, _, answer := asked(t, "PUT", c.session, "/content?path="+at, bytes.NewReader(content)); status != http.StatusCreated {
			t.Fatalf("write %s: %d %s", at, status, answer)
		}
	}
	if status, _, answer := asked(t, "GET", c.session, "/content?path=data/large.bin", nil); status != http.StatusOK || !bytes.Equal(answer, large) {
		t.Errorf("read the large file back: %d, %d bytes", status, len(answer))
	}
	if status, _, answer := asked(t, "PUT", c.session, "/content?path=README.md", strings.NewReader("# Mine"), "If-Match", `"`+readme.Version+`"`); status != http.StatusOK {
		t.Errorf("write README.md as it was read: %d %s", status, answer)
	}
	if status, _, answer := asked(t, "PUT", c.session, "/content?path=README.md", strings.NewReader("# Stale"), "If-Match", `"`+readme.Version+`"`); status != http.StatusPreconditionFailed {
		t.Errorf("write README.md with the version that it had: %d %s", status, answer)
	}

	// A directory is made, a file moves, and a directory goes with what it
	// holds.
	if status, _, answer := asked(t, "PUT", c.session, "/directory?path=drafts/old", nil); status != http.StatusCreated {
		t.Errorf("make a directory: %d %s", status, answer)
	}
	if status, _, answer := asked(t, "POST", c.session, "/move", strings.NewReader(`{"from": "notes/todo.md", "to": "drafts/todo.md"}`), "Content-Type", "application/json"); status != http.StatusOK {
		t.Errorf("move a file: %d %s", status, answer)
	}
	if status, _, answer := asked(t, "DELETE", c.session, "?path=src", nil); status != http.StatusNoContent {
		t.Errorf("delete a directory: %d %s", status, answer)
	}
	seen := "cat README.md; echo; cat drafts/todo.md; echo; ls -d src notes/todo.md drafts/old 2>/dev/null; wc -c < data/large.bin"
	if output, _ := execute(t, c.session, false, "sh", "-c", seen); output != "# Mine\nfirst\ndrafts/old\n8388608\n" {
		t.Errorf("a command finds %q in the workspace", output)
	}
	// The files of the agent's user are the command's to change.
	if output, _ := execute(t, c.session, false, "sh", "-c", "echo more >> drafts/todo.md && rm data/large.bin && echo changed"); output != "changed\n" {
		t.Errorf("a command that changes what the API wrote printed %q", output)
	}
}

// space is the resource of the Space resources.
var space = schema.GroupVersionResource{Group: "aviary.io", Version: "v1alpha1", Resource: "spaces"}

// A Space makes a space, whose agents' sessions run, sleep and wake in its
// atespace. Deleting the Space deletes its agents and ends their sessions.
func spacesFollowDeclarations(t *testing.T) {
	ctx := context.Background()
	name := unique("team")
	declared := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "aviary.io/v1alpha1", "kind": "Space",
		"metadata": map[string]any{"name": name}, "spec": map[string]any{},
	}}
	spaces := resources.Resource(space).Namespace(system)
	if _, err := spaces.Create(ctx, declared, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = spaces.Delete(context.Background(), name, metav1.DeleteOptions{}) })
	eventually(t, time.Minute, "the Space did not become ready", func() bool {
		read, err := spaces.Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return false
		}
		atespace, _, _ := unstructured.NestedString(read.Object, "status", "atespace")
		return strings.HasPrefix(atespace, name+"-")
	})

	model := create(t, "/v1/providers", v1.Provider{Space: name, Name: "mock", URL: mockURL, APIKey: secret(mockKey)})
	agent := agentOf(t, harnesses[0], func(agent *v1.Agent) { agent.Space, agent.Provider = name, model })
	c := talk(t, agent)
	said := "say " + unique("before")
	if answered := c.run(said); !strings.Contains(answered.said(), strings.TrimPrefix(said, "say ")) {
		t.Fatalf("the agent of the space said %q", answered.said())
	}
	eventually(t, 2*time.Minute, "the idle session's sandbox did not sleep", func() bool {
		return sessionOf(t, c.session).Sandbox == "asleep"
	})
	if recalled := c.run("recall"); !strings.Contains(recalled.said(), said) {
		t.Errorf("the session of the space did not recall its turn before it slept: said %q", recalled.said())
	}

	if err := spaces.Delete(ctx, name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	eventually(t, time.Minute, "the agent of the deleted space is not deleted", func() bool {
		return request(t, "GET", "/v1/agents/"+agent, "", nil) == http.StatusNotFound
	})
	if session := sessionOf(t, c.session); session.EndedAt == nil {
		t.Errorf("the session of the deleted space = %+v, want it ended", session)
	}
	var listed v1.Spaces
	request(t, "GET", "/v1/spaces", "", &listed)
	for _, listed := range listed.Spaces {
		if listed.Name == name {
			t.Errorf("the deleted space is still listed")
		}
	}
}

// A Space's secret store, OpenBao with its token in a Secret, gives the
// values of its space by their keys: a header of an MCP server that names
// one carries its value.
func secretStore(t *testing.T) {
	name, value := unique("vault"), unique("region")
	root, err := cluster.CoreV1().Secrets("openbao").Get(ctx, "openbao-root", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	token := string(root.Data["token"])
	put := cluster.CoreV1().RESTClient().Post().Namespace("openbao").Resource("services").Name("openbao:8200").
		SubResource("proxy").Suffix("v1/secret/data/e2e/"+name).SetHeader("X-Vault-Token", token).
		Body([]byte(`{"data": {"region": "` + value + `"}}`))
	if err := put.Do(ctx).Error(); err != nil {
		t.Fatalf("put the value into OpenBao: %v", err)
	}
	secrets := cluster.CoreV1().Secrets(system)
	if _, err := secrets.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name}, StringData: map[string]string{"token": token}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = secrets.Delete(context.Background(), name, metav1.DeleteOptions{}) })
	spaces := resources.Resource(space).Namespace(system)
	declared := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "aviary.io/v1alpha1", "kind": "Space", "metadata": map[string]any{"name": name},
		"spec": map[string]any{"secretProvider": map[string]any{"vault": map[string]any{
			"address": "http://openbao.openbao.svc.cluster.local:8200", "path": "e2e/" + name,
			"token": map[string]any{"secretRef": map[string]any{"name": name, "key": "token"}},
		}}},
	}}
	if _, err := spaces.Create(ctx, declared, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = spaces.Delete(context.Background(), name, metav1.DeleteOptions{}) })
	eventually(t, time.Minute, "the Space did not read its secret store", func() bool {
		read, err := spaces.Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		conditions, _, _ := unstructured.NestedSlice(read.Object, "status", "conditions")
		ready := map[string]bool{}
		for _, condition := range conditions {
			if fields, _ := condition.(map[string]any); fields["status"] == "True" {
				ready[fmt.Sprint(fields["type"])] = true
			}
		}
		return ready["Ready"] && ready["SecretProviderReady"]
	})

	web := create(t, "/v1/mcp-servers", v1.McpServer{
		Space: name, Name: "web", Transport: v1.TransportHTTP, URL: "http://" + mcpHost + "/mcp",
		Headers: []v1.Header{
			{Name: "authorization", Credential: *secret("Bearer " + mockKey)},
			{Name: "x-region", Credential: v1.Credential{Secret: &v1.Secret{Key: "region"}}},
		},
	})
	model := create(t, "/v1/providers", v1.Provider{Space: name, Name: "mock", URL: mockURL, APIKey: secret(mockKey)})
	agent := create(t, "/v1/agents", v1.Agent{Space: name, Name: "e2e vault", Harness: harnesses[0], Provider: model, Model: "mock", McpServers: []string{web}})
	c := talk(t, agent)
	if heard := c.run(`use web headers {"names": ["x-region"]}`); !strings.Contains(heard.said(), "x-region: "+value) {
		t.Errorf("the MCP server was not sent the value in the secret store: said %q", heard.said())
	}
}

// Some harnesses time out a tool call after a minute of awake time.
const awake = 65 * time.Second

// showing returns a message of the text whose sender shows the surfaces that
// agents draw.
func showing(text string, parts ...*a2a.Part) *a2a.Message {
	message := a2a.NewMessage(a2a.MessageRoleUser, append([]*a2a.Part{a2a.NewTextPart(text)}, parts...)...)
	message.Metadata = map[string]any{"a2uiRendererCapabilities": map[string]any{
		"1.0": map[string]any{"supportedCatalogIds": []any{"urn:aviary:a2ui:v1"}},
	}}
	return message
}

// pressing returns a part that reports the press of a button on the surface,
// as the A2A extension of A2UI has it.
func pressing(surface, name string, context map[string]any) *a2a.Part {
	part := a2a.NewDataPart([]any{map[string]any{"version": "1.0", "action": map[string]any{
		"name": name, "surfaceId": surface, "sourceComponentId": "button",
		"timestamp": time.Now().UTC().Format(time.RFC3339), "context": context,
	}}})
	part.MediaType = "application/a2ui+json"
	return part
}

// itemsOf returns the items of the turn of the type.
func itemsOf(t *testing.T, of turn, kind string) []map[string]any {
	t.Helper()
	var items []map[string]any
	for _, encoded := range of.Items {
		var item map[string]any
		if err := json.Unmarshal(encoded, &item); err != nil {
			t.Fatal(err)
		}
		if item["type"] == kind {
			items = append(items, item)
		}
	}
	return items
}

// waitsOn sends the message, whose agent waits on a surface, and returns
// the turn's task once the turn waits and its sandbox sleeps.
func (c *conversation) waitsOn(message *a2a.Message) *a2a.Task {
	c.t.Helper()
	asked := c.tell(message)
	eventually(c.t, patience, "the agent did not wait on its surface", func() bool {
		read, err := c.remote.GetTask(ctx, &a2a.GetTaskRequest{ID: asked.ID})
		return err == nil && read.Status.State == a2a.TaskStateInputRequired
	})
	eventually(c.t, 2*time.Minute, "the sandbox of the turn that waits did not sleep", func() bool {
		return sessionOf(c.t, c.session).Sandbox == "asleep"
	})
	return asked
}

// An agent draws surfaces with show, for a sender that shows them, and the
// task's history has them. A button of a surface that the agent did not wait
// on reports its press in the next message. A surface that the agent waits
// on has its sandbox sleep for as long as the person takes, and the answer
// wakes the sandbox and is the result of the call. A turn that is stopped
// while it waits ends.
func surfaces(t *testing.T, harness string) {
	c := talk(t, agentOf(t, harness, func(agent *v1.Agent) { agent.A2UI = true }))
	figures := `{"ui": "<a2ui>\nsurface(\"figures\")\nroot = Stat(\"Trials\", 42)\n</a2ui>"}`
	task := c.tell(showing("use aviary show " + figures))
	drew := c.end(task.ID)
	if drew.State != "completed" || !strings.Contains(drew.said(), "Shown.") {
		t.Fatalf("the turn that drew ended as %s %v, and said %q", drew.State, drew.Failure, drew.said())
	}
	if drawn := itemsOf(t, drew, "surface"); len(drawn) != 1 || drawn[0]["id"] != "figures" {
		t.Errorf("surfaces of the turn = %v, want figures", drawn)
	}
	read, err := c.remote.GetTask(ctx, &a2a.GetTaskRequest{ID: task.ID})
	if err != nil {
		t.Fatal(err)
	}
	shown := false
	for _, message := range read.History {
		for _, part := range message.Parts {
			shown = shown || part.MediaType == "application/a2ui+json" && message.Role == a2a.MessageRoleAgent
		}
	}
	if !shown {
		t.Errorf("the task's history has no surface: %+v", read.History)
	}

	pressed := showing("attached", pressing("figures", "win_back", map[string]any{"segment": "trial"}))
	pressed.ReferenceTasks = []a2a.TaskID{task.ID}
	next := c.end(c.tell(pressed).ID)
	if said := next.said(); next.State != "completed" || !strings.Contains(said, "win_back") || !strings.Contains(said, `"surfaceId":"figures"`) {
		t.Errorf("the model was told %q of the action, in a turn that ended as %s", said, next.State)
	}

	draft := `{"waits": "mail", "ui": "<a2ui>\nsurface(\"mail\")\n$/body = \"Hi Kim\"\nroot = Column([TextField(\"Body\", $/body), Button(Text(\"Send\"), action=Event(\"send_now\"))])\n</a2ui>"}`
	asked := c.waitsOn(showing("use aviary show " + draft))
	time.Sleep(awake)
	waiting, err := c.remote.GetTask(ctx, &a2a.GetTaskRequest{ID: asked.ID})
	if err != nil || waiting.Status.State != a2a.TaskStateInputRequired || waiting.Status.Message == nil {
		t.Fatalf("lost the question while asleep: %v, %v", waiting, err)
	}
	var target *a2a.Part
	for _, part := range waiting.Status.Message.Parts {
		if data, _ := part.Data().(map[string]any); data["surface"] != nil {
			target = part
			break
		}
	}
	if target == nil {
		t.Fatal("the waiting task has no surface target")
	}
	answer := a2a.NewMessageForTask(a2a.MessageRoleUser, asked, a2a.NewTextPart("Send it now"), target, pressing("mail", "send_now", map[string]any{"body": "Hi Kim"}))
	answer.Metadata = map[string]any{"a2uiRendererDataModel": map[string]any{
		"version": "1.0", "surfaces": map[string]any{"mail": map[string]any{"body": "Hi Kim"}},
	}}
	c.tell(answer)
	answered := c.end(asked.ID)
	if answered.State != "completed" {
		t.Fatalf("the turn that waited ended as %s %v", answered.State, answered.Failure)
	}
	if said := answered.said(); !strings.Contains(said, "Send it now") || !strings.Contains(said, "send_now") {
		t.Errorf("the agent got %q as the answer", said)
	}
	if answers := itemsOf(t, answered, "answer"); len(answers) != 1 || answers[0]["surface"] != "mail" || answers[0]["text"] != "Send it now" {
		t.Errorf("answers of the turn = %v", answers)
	}
	// The sandbox woke from the object storage, with a clock that is right.
	checkTimes(t, c.end(c.tell(showing("run true")).ID))

	stopped := c.waitsOn(showing("use aviary show " + draft))
	if _, err := c.remote.CancelTask(ctx, &a2a.CancelTaskRequest{ID: stopped.ID}); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if last := c.end(stopped.ID); last.State != "cancelled" {
		t.Errorf("the turn stopped while it waited ended as %s %v", last.State, last.Failure)
	}
}
