import type { ToolContent } from "../client/api.ts";
import type { TurnEvent } from "../client/turn.ts";

// A long turn, as harnesses tell one: what the example does when a message
// asks it to show its work. Each event comes with how many beats it takes.
type Step = [beats: number, type: string, data: TurnEvent["data"]];

let made = 0;

// Words that are told a few at a time, after a while of nothing.
function told(type: "message.delta" | "thought.delta", text: string): Step[] {
  return (text.match(/\S+\s*/g) ?? []).map((piece, index) => [
    index === 0 ? 8 : 1,
    type,
    { text: piece, ...(index === 0 && { begins: true }) },
  ]);
}

const thinks = (text: string) => told("thought.delta", text);
const says = (text: string) => told("message.delta", text);

function calls(
  kind: string,
  title: string,
  more: object,
  content: ToolContent[],
  { beats = 8, status = "completed" } = {},
): Step[] {
  const id = `work-${made++}`;
  return [
    [3, "tool.call", { id, title, kind, status: "in_progress", ...more }],
    [beats, "tool.update", { id, status, content }],
  ];
}

const text = (text: string): ToolContent => ({ type: "text", text });
const read = (path: string) =>
  calls("read", `Read ${path}`, { locations: [{ path }] }, [
    text(`package session\n\n// ${path}\n`),
  ]);
const search = (query: string, found: string) =>
  calls("search", `Search ${query}`, { input: { query } }, [text(found)]);
const runs = (command: string, printed: string, how?: object) =>
  calls("execute", command, { input: { command } }, [text(printed)], how);
const edits = (path: string, old_text: string, new_text: string) =>
  calls("edit", `Edit ${path}`, { locations: [{ path, line: 12 }] }, [
    { type: "diff", path, old_text, new_text },
  ]);

// Work that the agent gives to a subagent, which is called by its ID, and that
// it gets back.
const gives = (id: string): Step => [3, "subagent.started", { id }];
const gets = (id: string): Step => [8, "subagent.ended", { id }];

const goals = [
  "만료 시간이 정해지는 곳 찾기",
  "30분으로 바꾸고 설정으로 빼기",
  "테스트 고치고 돌리기",
];
const plan = (done: number): Step => [
  2,
  "plan.update",
  {
    entries: goals.map((content, index) => ({
      content,
      status:
        index < done ? "completed" : index === done ? "in_progress" : "pending",
    })),
  },
];

export const work = (): Step[] => [
  [1, "turn.started", {}],
  ...thinks(
    "세션 만료를 다루는 코드가 어디에 있는지 먼저 찾아야 한다. 상수로 박혀 있을 수도 있고, 설정에서 읽을 수도 있다. 토큰의 만료와 쿠키의 만료가 따로 정해져 있을 가능성도 있으니 둘 다 확인하고, 테스트가 시간을 어떻게 다루는지도 본다.",
  ),
  plan(0),
  ...search("ExpiresIn", "internal/session/token.go:14\nconfig/auth.yaml:3"),
  ...read("internal/session/token.go"),
  ...read("internal/session/cookie.go"),
  ...read("internal/session/store.go"),
  ...read("config/auth.yaml"),
  ...search("time.Hour", "internal/session/cookie.go:9"),
  ...says(
    "만료 시간이 두 곳에 따로 있습니다. 토큰은 `token.go`에 24시간으로, 쿠키는 `cookie.go`에 1시간으로 박혀 있어서 쿠키가 먼저 사라집니다. 둘 다 같은 설정을 읽게 바꾸겠습니다.",
  ),
  plan(1),
  gives("Find who else reads the cookie"),
  gives("Check how the app signs in again"),
  ...edits(
    "internal/session/token.go",
    "const expiresIn = 24 * time.Hour\n\nfunc New(user string) Token {\n",
    "// New signs a token that lasts as long as the session does.\nfunc New(user string, lasts time.Duration) Token {\n",
  ),
  ...edits(
    "internal/session/cookie.go",
    "\tMaxAge: int(time.Hour.Seconds()),\n",
    "\tMaxAge: int(lasts.Seconds()),\n",
  ),
  gets("Check how the app signs in again"),
  ...edits("config/auth.yaml", "session:\n", "session:\n  expires_in: 30m\n"),
  plan(2),
  ...thinks("이제 테스트를 돌려 본다."),
  ...runs(
    "go test ./internal/session/...",
    "--- FAIL: TestExpires (0.00s)\n    token_test.go:31: expires in 30m0s, want 24h0m0s\nFAIL",
    { beats: 30, status: "failed" },
  ),
  ...read("internal/session/token_test.go"),
  ...edits(
    "internal/session/token_test.go",
    "\twant := 24 * time.Hour\n",
    "\twant := 30 * time.Minute\n",
  ),
  gets("Find who else reads the cookie"),
  ...runs("go test ./internal/session/...", "ok  \tinternal/session\t7.412s", {
    beats: 170,
  }),
  plan(3),
  ...says(
    "로그인 만료 시간을 30분으로 바꿨습니다.\n\n- 토큰과 쿠키가 이제 `config/auth.yaml`의 `session.expires_in` 하나를 읽습니다.\n- 24시간을 기대하던 테스트를 새 값에 맞췄고, 모두 통과했습니다.\n\n이미 로그인한 사람의 토큰은 **예전 만료 시간 그대로** 남습니다. 바로 끊어야 한다면 서명 키를 바꾸면 됩니다.",
  ),
];
