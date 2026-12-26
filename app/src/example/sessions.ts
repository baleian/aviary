// The sessions of the example installation, and what was said in them.
// Their times are counted back from now, so that some are of today.
import {
  type ActiveSession,
  type Agent,
  type Bucket,
  type Item,
  type Person,
  type Queued,
  type Session,
  type SessionCounts,
  type SessionPeriod,
  type SessionSummary,
  titleOf,
  together,
  type ToolCall,
  type Turn,
  waits,
} from "../client/api.ts";
import { actsIn, manages } from "../shell/roles.ts";
import { ended } from "../client/turn.ts";
import { startOf } from "../surfaces/usage/period.ts";
import { forbidden, type Handler, notFound, refused } from "./answer.ts";
import {
  asks,
  attendBeside,
  backgroundOf,
  followedBy,
  furnish,
  goOn,
} from "./background.ts";
import { changed, follow, tell, timed } from "./events.ts";
import { agents, id, mcpServers, me, spaces } from "./installation.ts";
import { discount, draft, latency, rollout, signups } from "./surfaces.ts";

const now = Date.now();
const ago = (minutes: number) => new Date(now - minutes * 60_000).toISOString();

const ada: Person = { issuer: me.issuer!, subject: me.subject!, name: me.name };
const others: Person[] = ["Jiwoo Han", "Minseo Park", "ci-bot"].map(
  (name, index) => ({
    issuer: ada.issuer,
    subject: `0e7a4c12-5b9d-4f60-8a31-${String(index).padStart(12, "0")}`,
    name,
  }),
);

// A command that an agent ran, with what it printed.
const run = (command: string, printed?: string): ToolCall => ({
  type: "tool_call",
  id: "",
  title: command,
  kind: "execute",
  status: "completed",
  input: { command },
  ...(printed !== undefined && { content: [{ type: "text", text: printed }] }),
});

// A file that an agent read.
const read = (path: string): ToolCall => ({
  type: "tool_call",
  id: "",
  title: `Read ${path}`,
  kind: "read",
  status: "completed",
  locations: [{ path }],
});

// A file that an agent changed, as its harness tells: lines of the file
// before and after with the line at which they begin, or with no old text
// the whole file, written anew.
const edit = (
  path: string,
  old_text: string | null,
  new_text: string,
  line?: number,
): ToolCall => ({
  type: "tool_call",
  id: "",
  title: `Edit ${path}`,
  kind: "edit",
  status: "completed",
  locations: [line === undefined ? { path } : { path, line }],
  content: [{ type: "diff", path, old_text, new_text }],
});

// The lines of a file of the example's code around the function that
// sends, from the twelfth, with what the function does.
const sending = (does: string) =>
  [
    "",
    "// Send posts the event.",
    "func (s *Sender) Send(ctx context.Context, event Event) error {",
    does,
    "}",
    "",
    "func (s *Sender) post(ctx context.Context, event Event) error {",
  ].join("\n");

// What the file imports, from its third line, with more or without.
const importing = (...more: string[]) =>
  ["import (", '\t"context"', '\t"net/http"', ...more, ")"].join("\n");

const retrying = [
  "\tfor attempt := 0; ; attempt++ {",
  "\t\terr := s.post(ctx, event)",
  "\t\tif err == nil || !retryable(err) || attempt == maxRetries {",
  "\t\t\treturn err",
  "\t\t}",
  "\t\tif err := sleep(ctx, backoff(attempt)); err != nil {",
  "\t\t\treturn err",
  "\t\t}",
  "\t}",
].join("\n");

const senderTest = [
  "package webhooks",
  "",
  'import "testing"',
  "",
  "func TestSendRetries(t *testing.T) {",
  "\tt.Parallel()",
  "}",
  "",
].join("\n");

// The test of the file, from its fifth line, with what it tries.
const trying = (...tries: string[]) =>
  [
    "func TestSendRetries(t *testing.T) {",
    "\tt.Parallel()",
    ...tries,
    "}",
  ].join("\n");

// The events that were not delivered, a line each.
const missed = Array.from(
  { length: 37 },
  (_, nth) => `evt_${(1_207_000 + nth * 613).toString(36)}\n`,
).join("");

// A command that an agent means to run, with what the agent may say that it is
// for, and its harness's request for a person's leave to.
const asking = (
  command: string,
  call: string,
  description?: string,
): Item[] => {
  const pending = {
    ...run(command),
    id: call,
    status: "pending",
    input: { command, ...(description && { description }) },
  };
  const { type: _, ...asked } = pending;
  return [
    pending,
    {
      type: "approval",
      id: "1",
      tool_call: asked,
      options: [
        { id: "allow", name: "Allow once", kind: "allow_once" },
        { id: "always", name: "Always allow", kind: "allow_always" },
        { id: "reject", name: "Reject", kind: "reject_once" },
      ],
    },
  ];
};

// What an agent did before it answered: what it thought, and the tools
// that it called. A text is a command that it ran.
function work(thought: string, ...calls: (string | ToolCall)[]): Item[] {
  return [
    { type: "thought", text: thought },
    ...calls.map((call, index): Item => ({
      ...(typeof call === "string" ? run(call) : call),
      id: `call-${index + 1}`,
    })),
  ];
}

// A message and what the agent said and did for it, and how the turn is if
// it has not completed.
type Said = [string, Item[], Turn["state"]?, Partial<Turn>?];

// A session of a space: the name of its agent, its title, the minutes since
// its newest message, who opened it, and what was said in it. One that has
// ended tells how many minutes ago, and why if no one ended it.
type Opened = [
  string,
  string,
  number,
  Person,
  Said[],
  { ended: number; reason?: string }?,
];

const said = (message: string, answer: string): Said => [
  message,
  [{ type: "message", text: answer }],
];

// What the agent means to do for the last message, and how far it is.
const pushing: Item[] = [
  {
    type: "plan",
    entries: [
      { content: "브랜치를 만들고 커밋", status: "completed" },
      { content: "원격에 푸시", status: "in_progress" },
      { content: "PR 열기", status: "pending" },
    ],
  },
  ...work(
    "브랜치를 만들고 커밋한 다음 원격에 올린다.",
    run(
      "git checkout -b retry-backoff",
      "Switched to a new branch 'retry-backoff'",
    ),
    'git commit -am "webhooks: retry with backoff"',
  ),
  ...asking("git push origin retry-backoff", "call-3"),
];

// The examples in the documents of the example's API, a file each.
const examples = [
  "orders/create",
  "orders/get",
  "orders/list",
  "orders/cancel",
  "orders/refund",
  "payments/authorize",
  "payments/capture",
  "payments/void",
  "payments/list",
  "customers/create",
  "customers/get",
  "customers/update",
  "customers/delete",
  "webhooks/subscribe",
  "webhooks/verify",
  "webhooks/replay",
  "catalog/list",
  "catalog/search",
  "catalog/get",
  "inventory/reserve",
  "inventory/release",
  "shipping/quote",
  "shipping/track",
];

// The lines of an example that make the client that it calls.
const calling = (client: string) =>
  [
    "```go",
    `client := ${client}.New(os.Getenv("SHOP_API_KEY"))`,
    "defer client.Close()",
    "```",
  ].join("\n");

// A turn that changed many files: the client of each example.
const updating: Said = [
  "API 문서의 예제 코드를 갱신해줘.",
  [
    ...work(
      "예제마다 클라이언트를 만드는 줄이 바뀐다.",
      run("grep -rl shopv1 docs/api | wc -l", String(examples.length)),
      ...examples.map((example, nth) =>
        edit(
          `docs/api/${example}.md`,
          calling("shopv1"),
          calling("shopv2"),
          8 + ((nth * 7) % 30),
        ),
      ),
    ),
    {
      type: "message",
      text: `예제 ${examples.length}개를 v2 클라이언트로 바꿨습니다.`,
    },
  ],
];

// A chart that an agent drew, as a picture in base64.
const chart = btoa(
  [
    '<svg xmlns="http://www.w3.org/2000/svg" width="640" height="320" viewBox="0 0 320 160">',
    '<rect width="320" height="160" fill="#fff"/>',
    '<rect x="60" y="20" width="70" height="120" fill="#9aa3b4"/>',
    '<rect x="190" y="112" width="70" height="28" fill="#2e90fa"/>',
    '<text x="95" y="154" font-size="10" text-anchor="middle">before 420ms</text>',
    '<text x="225" y="154" font-size="10" text-anchor="middle">after 95ms</text>',
    "</svg>",
  ].join(""),
);

// What an agent said with a picture: the picture that its tool drew, and
// where the numbers are from.
const charted: Item[] = [
  ...work("캐시를 켜기 전과 후의 지연을 모아 그림으로 그린다.", {
    type: "tool_call",
    id: "",
    title: "render_chart",
    kind: "other",
    status: "completed",
    mcp: { server: id(6, 3, 1), tool: "render_chart" },
    content: [{ type: "image", data: chart, mimeType: "image/svg+xml" }],
  }),
  { type: "message", text: "p95 fell from 420ms to 95ms." },
  {
    type: "message",
    content: [
      { type: "image", data: chart, mimeType: "image/svg+xml" },
      {
        type: "resource_link",
        uri: "https://grafana.example.com/d/latency",
        name: "latency dashboard",
      },
    ],
  },
];

const webhooks: Said[] = [
  [
    "어젯밤 결제 웹훅이 일부 누락됐어. 원인을 찾아줘.",
    [
      ...work(
        "로그에서 실패한 요청을 시간대별로 모으고, 발송 코드가 실패를 어떻게 다루는지 본다.\n\n수신 쪽 장애인지 우리 쪽 문제인지부터 가른다.",
        run("grep -c ' 5[0-9][0-9] ' logs/webhook-1207.log", "37"),
        run(
          "awk '{print $2}' logs/webhook-1207.log | sort | uniq -c",
          "     21 23:41\n      9 23:47\n      7 23:52",
        ),
        "cat webhooks/sender.go",
        run(
          "git log --oneline -5 webhooks/",
          "3f1c2aa webhooks: sign the payload\n9b07d14 webhooks: add the sender",
        ),
        edit("missed-events.txt", null, missed),
      ),
      {
        type: "message",
        text: [
          "어젯밤 23:41부터 23:58 사이에 결제 웹훅 **37건**이 전달되지 않았습니다. 수신 서버가 잠깐 503을 돌려줬는데, `webhooks/sender.go`가 실패하면 재시도 없이 바로 포기해서 누락으로 이어졌습니다.",
          "| 시각 | 수신 서버의 응답 | 건수 |\n| --- | --- | --- |\n| 23:41 – 23:47 | 503 Service Unavailable | 21 |\n| 23:47 – 23:52 | connection reset | 9 |\n| 23:52 – 23:58 | 503 Service Unavailable | 7 |",
          "- `Send`는 첫 실패에서 오류를 돌려주고 끝납니다. 재시도나 백오프가 없습니다.\n- 같은 시간대에 성공한 요청은 평균 180ms 안에 끝났고, 타임아웃(10초)에 걸린 요청은 없습니다.\n- 누락된 37건의 이벤트 ID는 `missed-events.txt`에 적어 두었습니다.",
          "재시도를 넣으면 이번처럼 짧은 장애는 넘어갑니다. 고칠까요?",
        ].join("\n\n"),
      },
    ],
  ],
  [
    "응, 지수 백오프로 최대 5번 재시도하게 고쳐줘. 테스트도 같이.",
    [
      ...work(
        "5xx와 연결 오류만 다시 보낸다. 4xx는 다시 보내도 같으니 뺀다.",
        read("webhooks/sender.go"),
        edit(
          "webhooks/sender.go",
          sending("\treturn s.post(ctx, event)"),
          sending(retrying),
          12,
        ),
        edit("webhooks/sender.go", importing(), importing('\t"time"'), 3),
        edit("webhooks/sender_test.go", null, senderTest),
        edit(
          "webhooks/sender_test.go",
          trying(),
          trying(
            "\tsender := newSender(failing(2))",
            "\tif err := sender.Send(t.Context(), Event{}); err != nil {",
            "\t\tt.Fatal(err)",
            "\t}",
          ),
          5,
        ),
        run(
          "go test ./webhooks/... -run Retry",
          "ok  \texample.com/shop/webhooks\t71.904s",
        ),
      ),
      {
        type: "message",
        text: [
          "`Send`가 5xx 응답과 연결 오류를 최대 5번 다시 보냅니다. 간격은 200ms에서 시작해 두 배씩 늘고, ±20%의 지터를 더했습니다. 4xx는 다시 보내지 않습니다.",
          "```go\nfunc backoff(attempt int) time.Duration {\n\tbase := 200 * time.Millisecond << attempt\n\tjitter := time.Duration(rand.Int63n(int64(base) / 5))\n\treturn base + jitter // 200ms, 400ms, 800ms, 1.6s, 3.2s\n}\n```",
          "테스트 14개가 모두 통과했습니다.",
        ].join("\n\n"),
      },
    ],
  ],
  ["좋아. retry-backoff 브랜치로 올리고 PR도 열어줘.", pushing, "running"],
];

// A session with more turns than a page of them has.
const incidents: Said[] = Array.from({ length: 34 }, (_, index) =>
  said(
    `Summarize incident ${index + 1} of last week.`,
    `Incident ${index + 1} began with a spike of 5xx responses from the checkout service, and ended ${10 + index} minutes later when the deploy was rolled back. Nobody was paged twice.`,
  ),
);

// A turn that runs: what the agent thought and did so far, and a thought
// that it is in the middle of.
const thinking: Item[] = [
  ...work(
    "The limiter is in the gateway, so that is where the keys are read.",
    run(
      "git grep -n RateLimit gateway/",
      "gateway/limit.go:18:func RateLimit(next http.Handler) http.Handler {",
    ),
    read("gateway/limit.go"),
  ),
  {
    type: "thought",
    text: [
      "The limiter counts requests for each IP address, in a window of a minute.",
      "",
      "A shared NAT puts a whole office behind one address, so the count should be for each API key, and for each address only where a request has no key.",
      "The key is read after the limiter runs, though: either the order of the middleware changes, or the limiter reads the header itself.",
      "Reading the header in the limiter is the smaller change.",
      "The gateway's tests build their requests without keys, so they need a helper that sets one. First the limiter, then the tests.",
    ].join("\n"),
  },
];

// prettier-ignore
const opened: Record<string, Opened[]> = {
  default: [
    ["assistant", "점심 메뉴 추천", 12, ada, [said("점심 뭐 먹지?", "비 오는 날이니 칼국수 어떠세요?")]],
    ["coder", "Fizz buzz in Go", 90, ada, [said("Write fizz buzz in Go.", "```go\nfor i := 1; i <= 100; i++ {\n\tfmt.Println(i)\n}\n```")]],
  ],
  growth: [],
  payments: [
    ["refund-helper", "환불 요청 #8812 검토", 30, ada, [["환불 요청 #8812를 검토해줘.", [{ type: "thought", text: "환불 사유와 정책 3.2의 조건을 견준다.\n배송 뒤 7일 안이고 뜯지 않았으니 전액 환불 대상이다." }, { type: "message", text: "정책 3.2에 따라 전액 환불 대상입니다." }]]]],
    ["ledger-auditor", "Reconcile the ledger for November", 1500, others[0]!, [said("Reconcile the ledger for November.", "The ledger matches the processor's report but for two refunds, which I listed in `diff.csv`.")]],
    ["payments-engineer", "Count the rate limit for each API key", 4, ada, [["Count the rate limit for each API key, not for each IP address.", thinking, "running"]]],
  ],
  platform: [
    ["backend-engineer", "웹훅 발송에 재시도와 백오프 넣기", 2, ada, webhooks],
    ["reviewer", "Rotate the staging DB credentials", 3, ada, [["Rotate the staging DB credentials.", [...work("The credentials are in the secret store."), ...asking("vault kv get secret/staging/db", "call-1")], "running"]]],
    ["incident-scribe", "Summarize last week's incident reports", 5, ada, incidents],
    ["backend-engineer", "결제 모듈 타입 오류 정리", 46, ada, [said("결제 모듈의 타입 오류를 정리해줘.", "타입 오류 12건을 고쳤습니다. 모두 `Amount`를 `int64`로 다루던 곳입니다.")]],
    ["reviewer", "PR #482 리뷰: 캐시 무효화", 68, ada, [said("PR #482를 리뷰해줘.", "캐시 키에 테넌트 ID가 빠져 있습니다. 다른 테넌트의 값이 나올 수 있어요.")]],
    ["qa-runner", "Why is the checkout test flaky on CI?", 81, ada, [["Why is the checkout test flaky on CI?", [], "queued"]]],
    ["docs-writer", "Draft the December release notes", 202, ada, [said("Draft the December release notes.", "The draft is in `notes/2026-12.md`: three features, eleven fixes.")]],
    ["backend-engineer", "Add a /healthz probe to the worker", 273, ada, [
      said("Add a /healthz probe to the worker.", "Added. It answers 200 once the queue is connected."),
      said("개발 서버와 테스트 감시는 띄워 두고, 다른 서비스에도 같은 문제가 있는지 서브에이전트로 봐줘.", "둘 다 띄워 두었고, 서비스마다 서브에이전트를 보냈습니다. 끝나는 대로 알려 드리겠습니다."),
    ]],
    ["incident-scribe", "지난주 장애 타임라인 정리", 300, ada, [said("지난주 장애 타임라인을 정리해줘.", "타임라인을 `incidents/2026-w49.md`에 정리했습니다.")]],
    ["reviewer", "Review: rate limiter for the public API", 1510, others[0]!, [said("Review the rate limiter for the public API.", "The limiter counts per IP, which a shared NAT will trip. Count per API key instead.")]],
    ["backend-engineer", "Bump the payment SDK to v4", 1570, ada, [["Bump the payment SDK to v4.", [{ type: "mcp_unsupported", servers: [{ id: id(6, 3, 0), name: "issue-tracker", transport: "sse" }] }, ...work("The changelog first.", { ...run("go get example.com/payments/v4", "go: example.com/payments/v4@v4.0.0: reading https://proxy.example.com/example.com/payments/v4/@v/v4.0.0.mod: 410 Gone"), status: "failed" })], "failed"]]],
    ["docs-writer", "API 문서의 예제 코드 갱신", 1690, ada, [updating]],
    ["qa-runner", "Triage last night's checkout errors", 1790, ada, [said("Triage last night's checkout errors.", "All 41 errors are one bug: a nil address on guest checkout.")]],
    ["backend-engineer", "로그 수집 파이프라인 지연 원인 분석", 1950, ada, [
      // The sandbox was lost in the second turn: the agent remembers
      // neither that turn nor the one before it.
      [
        "로그 수집이 왜 늦는지 봐줘.",
        [{ type: "message", text: "수집기가 이벤트를 하나씩 보내고 있습니다. 배치 크기 설정을 보겠습니다." }],
        "completed",
        { forgotten_at: ago(1953) },
      ],
      ["배치 크기를 500으로 올려줘.", work("설정 파일을 고친다.", "grep -n batch config/collector.yaml"), "failed", { failure: { reason: "sandbox_lost", message: "the sandbox of the session is gone" }, forgotten_at: ago(1953) }],
      said("처음부터 다시 봐줘. 로그 수집이 늦어.", "배치 크기가 1로 설정돼 있었습니다. 500으로 올리니 지연이 사라졌습니다."),
    ]],
    ["release-helper", "Migrate cron jobs to the new scheduler", 2050, others[1]!, [["Migrate the cron jobs to the new scheduler.", [...work("Nine of the twelve are plain."), ...asking("kubectl apply -f cron/", "call-1", "Apply the new schedules")], "running"]]],
    ["reviewer", "Review: idempotency keys for webhooks", 2110, ada, [said("Review the idempotency keys for webhooks.", "Looks right. One nit: the key should outlive the retry window.")]],
    ["docs-writer", "Onboarding guide for new backend engineers", 4400, ada, [said("Write an onboarding guide for new backend engineers.", "The guide is in `docs/onboarding.md`.")]],
    ["backend-engineer", "세션 만료 버그 재현", 4500, ada, [said("세션 만료 버그를 재현해줘.", "재현했습니다. 시계가 UTC가 아닌 노드에서만 일어납니다.")]],
    ["data-analyst", "Compare p95 latency before and after the cache", 5900, ada, [["Compare p95 latency before and after the cache.", charted]]],
    ["reviewer", "Review: feature flag cleanup", 6000, others[0]!, [said("Review the feature flag cleanup.", "Two of the removed flags are still read by the mobile app.")]],
    ["backend-engineer", "Remove the legacy export endpoint", 7400, ada, [["Remove the legacy export endpoint, and its clients.", work("Its clients first.", "git grep -l export_legacy"), "cancelled"], said("Remove the legacy export endpoint.", "Removed, with its tests. Nothing called it in 90 days.")]],
    ["cost-reporter", "11월 비용 리포트 요약", 8800, ada, [said("11월 비용 리포트를 요약해줘.", "지난달보다 8% 늘었습니다. 대부분 로그 저장 비용입니다.")]],
    ["docs-writer", "Write the ADR for event log retention", 8900, ada, [said("Write the ADR for event log retention.", "ADR 0031 is drafted.")]],
    ["backend-engineer", "Fix the off-by-one in pagination", 10300, ada, [said("Fix the off-by-one in pagination.", "Fixed: the last page was dropped when it was full.")]],
    ["translator", "릴리스 노트 한국어 번역", 11700, ada, [said("릴리스 노트를 한국어로 옮겨줘.", "번역을 `notes/2026-11.ko.md`에 두었습니다.")]],
    ["sql-helper", "Explain the slow query on orders_by_day", 13100, ada, [said("Explain the slow query on orders_by_day.", "It scans the whole table: the index on `day` is not used because of the cast.")]],
    // Those that have ended: the person's own, and others', one of which no
    // one ended.
    ["backend-engineer", "Move the cron jobs off the old host", 20200, ada, [said("Move the cron jobs off the old host.", "All nine jobs run on the new host. The old crontab is empty.")], { ended: 20100 }],
    ["reviewer", "Review: retry budget for the mailer", 21500, ada, [said("Review the retry budget for the mailer.", "The budget resets per message, so a burst still retries without bound.")], { ended: 21400 }],
    ["docs-writer", "10월 릴리스 노트 초안", 30200, ada, [said("10월 릴리스 노트 초안을 써줘.", "초안을 `notes/2026-10.md`에 두었습니다.")], { ended: 30100 }],
    ["incident-scribe", "Postmortem: checkout outage", 45000, others[0]!, [said("Write the postmortem of the checkout outage.", "The postmortem is in `incidents/2026-11-02.md`.")], { ended: 44900 }],
    ["qa-runner", "Nightly regression, Nov 12", 38000, others[2]!, [said("Run the nightly regression suite.", "All 187 tests passed.")], { ended: 36500, reason: "expired" }],
    // What a client opened with the same message each day.
    ...Array.from({ length: 40 }, (_, index): Opened => ["qa-runner", "", 14400 + index * 1440, others[2]!, [said("Run the nightly regression suite.", `All ${212 + index} tests passed.`)]]),
  ],
  research: [
    ["paper-reader", "Summarize the retrieval paper", 20, ada, [said("Summarize the retrieval paper.", "It claims a 4% gain from late interaction, on two benchmarks.")]],
    ["analyst", "Sign-ups this month", 31, ada, [["How did sign-ups go this month? Show me by plan.", signups]]],
    ["analyst", "Renewal email to Northwind", 24, ada, [["Draft the renewal email to Kim at Northwind.", draft, "running", { waiting: true, surface_requests: [{ id: "mail", request: "1" }] }]]],
    ["analyst", "Blue Harbor discount", 52, ada, [["Blue Harbor wants a discount to renew. Ask me what to offer.", discount]]],
    ["analyst", "API latency this week", 97, ada, [["How did the API do this week?", latency], ["Is the release rolling out?", rollout]]],
    ["analyst", "검색 논문 두 편 비교", 40, ada, [["검색 논문 두 편을 비교해서 우리 지표에 맞는 쪽을 골라줘.", [...work("논문은 paper-reader가 더 잘 읽는다.", "node call-agent.mjs paper-reader late-interaction.pdf", "node call-agent.mjs paper-reader dense-retrieval.pdf"), { type: "message", text: "**Late interaction** 쪽이 맞습니다. 재현율이 4% 높고, 색인은 1.6배 커지지만 지금 예산 안입니다." }]]]],
    ["paper-reader", "", 39.9, ada, [said("late-interaction.pdf를 세 문장으로 요약해줘.", "질의와 문서의 토큰을 따로 비교해 재현율을 4% 올렸다. 색인은 1.6배 커진다. 지연은 거의 같다.")]],
    ["paper-reader", "", 39.8, ada, [said("dense-retrieval.pdf를 세 문장으로 요약해줘.", "문서마다 벡터 하나를 쓴다. 색인이 작고 빠르다. 드문 낱말이 든 질의에서 재현율이 떨어진다.")]],
    ["analyst", "Posters for the research day", 75, ada, [
      said("Draw four ideas for the poster of the research day.", "Four are being drawn. I'll show them as soon as they are done."),
      said("Dawn it is. Make it large enough to print on A1.", "It is being enlarged, which takes a few minutes. I'll tell you once it is done."),
      said("Which paper should we print it on?", "Matt, 170 g/m² or more: the sky has a wide gradient, which gloss would show streaks in."),
    ]],
  ],
  support: [
    ["ticket-triager", "Sort this morning's tickets", 8, ada, [said("Sort this morning's tickets.", "Sorted 64 tickets: 40 billing, 15 login, 9 other.")]],
    ["reply-drafter", "Reply to Northwind about the login loop", 34, ada, [["Reply to Northwind about their login loop. Check that it is ours first.", [{ type: "message", text: "I asked bug-reproducer to try it." }, { ...run("node call-agent.mjs bug-reproducer login-loop"), status: "in_progress" }], "running"]]],
    ["bug-reproducer", "", 33.9, ada, [["Reproduce this: after SSO on Safari, the login page loads again and again.", [{ type: "message", text: "A clean profile first." }, { ...run("npx playwright test login --browser=webkit"), status: "in_progress" }], "running"]]],
  ],
};

// The sessions that an agent of the space opened with another over A2A, and
// from which session, by their places.
const callers: Record<string, Record<number, number>> = {
  research: { 6: 5, 7: 5 },
  support: { 2: 1 },
};

// How many seconds the slow commands took. All else that was called took less
// than one.
const slow: Record<string, number> = {
  "awk '{print $2}' logs/webhook-1207.log | sort | uniq -c": 8,
  "go test ./webhooks/... -run Retry": 74,
  "node call-agent.mjs paper-reader late-interaction.pdf": 24,
  "node call-agent.mjs paper-reader dense-retrieval.pdf": 26,
};

// The items with when each call began and ended, one after another since the
// time, and when the last of them had.
function timedSince(from: string, items: Item[]): [Item[], string] {
  let at = Date.parse(from);
  const after = (seconds: number) =>
    new Date((at += seconds * 1000)).toISOString();
  const told = items.map((item): Item => {
    if (item.type !== "tool_call") return item;
    const started_at = after(2);
    if (item.status !== "completed" && item.status !== "failed")
      return { ...item, started_at };
    return { ...item, started_at, ended_at: after(slow[item.title!] ?? 0.4) };
  });
  return [told, after(0)];
}

// The turns of each session, by its ID, oldest first.
export const turns = new Map<string, Turn[]>();

// A session uses its agent's MCP servers, until it turns others on or some
// of those off, while it has not ended.
export function serversOf(agent: Agent): Pick<Session, "mcp_servers"> {
  return agent.mcp_servers
    ? {
        mcp_servers: agent.mcp_servers.map((server, nth) => ({
          id: server,
          name: agent.mcp_server_names![nth]!,
        })),
      }
    : {};
}

export const sessions: Session[] = Object.entries(opened).flatMap(
  ([space, rows], spaceIndex) =>
    rows.map(([agent, title, minutes, owner, saids, over], index): Session => {
      const session = id(4, spaceIndex, index);
      const by = callers[space]?.[index];
      const told = saids.map(
        ([message, items, state = "completed", more], at): Turn => {
          // The turns of a session are a few minutes apart, and the newest is
          // as old as the session's newest message.
          const began = minutes + (saids.length - 1 - at) * 4;
          const ended = state === "completed" || state === "failed";
          const started_at = ago(began - 0.05);
          const [did, until] = timedSince(started_at, items);
          return {
            id: id(5, spaceIndex, index * 100 + at),
            seq: at + 1,
            state,
            ...(items.some((item) => item.type === "approval") && {
              waiting: true,
            }),
            created_at: ago(began),
            ...(state !== "queued" && { started_at }),
            ...(ended && {
              ended_at: [ago(began - 0.4), until].sort()[1]!,
              stop_reason: "end_turn",
            }),
            // Someone else stopped a turn that was stopped.
            ...(state === "cancelled" && {
              ended_at: ago(began - 0.2),
              cancelled_by: others[0],
              execution: "granted",
            }),
            ...(state === "failed" && {
              execution: "granted",
              failure: {
                reason: "harness_error",
                message: "the model endpoint refused the request: 429",
              },
            }),
            ...(ended && {
              // Most of a conversation is read again from the model's cache.
              usage: {
                total_tokens: 421_720,
                input_tokens: 18400,
                output_tokens: 920,
                cached_read_tokens: 402_400,
              },
            }),
            ...(by !== undefined && {
              parent_turn: id(5, spaceIndex, by * 100),
              parent_session: id(4, spaceIndex, by),
            }),
            sender: owner,
            message: {
              messageId: id(6, spaceIndex, index * 100 + at),
              role: "ROLE_USER",
              parts: [{ text: message }],
            },
            items: did,
            ...more,
          };
        },
      );
      turns.set(session, told);
      const last = told.at(-1)!;
      // What its turns that have ended used, summed.
      const used = told.flatMap((turn) => turn.usage ?? []);
      const its = agents.find(
        (other) => other.space === space && other.name === agent,
      )!;
      return {
        id: session,
        agent_id: its.id,
        title: title || titleOf({ parts: [{ text: saids[0]![0] }] }),
        ...(by !== undefined && { parent_session: id(4, spaceIndex, by) }),
        ...(!over && serversOf(its)),
        created_at: told[0]!.created_at,
        active_at: last.created_at,
        owner,
        ...(over
          ? {
              ended_at: ago(over.ended),
              ...(over.reason && { end_reason: over.reason }),
            }
          : { sandbox: last.state === "running" ? "awake" : "asleep" }),
        ...(last.waiting && { waiting_turn_id: last.id }),
        last_turn: {
          id: last.id,
          seq: last.seq,
          state: last.state,
          ...(last.waiting && { waiting: true }),
          created_at: last.created_at,
          ...(last.started_at && { started_at: last.started_at }),
          ...(last.ended_at && { ended_at: last.ended_at }),
          ...(last.failure && { failure: last.failure }),
          ...(last.parent_turn && { parent_turn: last.parent_turn }),
        },
        ...(used.length > 0 && { usage: together(used) }),
      };
    }),
);

for (const session of sessions) {
  const all = turns.get(session.id)!;
  furnish(session, all);
  asks(
    session,
    all.find((turn) => turn.id === session.waiting_turn_id),
  );
  timed(session, session.active_at);
}

// Attends to the requests about sessions: lists them, reads one with its
// turns or follows its events, gives one a title, ends it, deletes
// what is kept of one that has ended, and turns the MCP servers of its next
// turns on and off.
export const attend: Handler = (url, init) => {
  const { pathname, searchParams } = url;
  const method = init?.method ?? "GET";
  const listed = /^\/v1\/spaces\/([^/]+)\/sessions(\/stats|\/recent)?$/.exec(
    pathname,
  );
  if (method === "GET" && listed) {
    const space = decodeURIComponent(listed[1]!);
    if (!spaces.some((other) => other.name === space)) {
      return notFound(`no space named "${space}" that you may use`);
    }
    // The sessions of the space's agents: of those that the request names,
    // if it names any.
    const asked = searchParams.getAll("agent");
    const selected = agents.filter(
      (agent) =>
        agent.space === space && (!asked.length || asked.includes(agent.id)),
    );
    const ids = new Set(selected.map(({ id }) => id));
    const scoped = sessions.filter((s) => ids.has(s.agent_id));
    const named = searchParams.getAll("id");
    if (named.length) {
      return Response.json({
        sessions: scoped
          .filter((s) => named.includes(s.id))
          .sort((a, b) => b.id.localeCompare(a.id)),
      });
    }
    if (listed[2]) {
      const rows = matching(scoped, searchParams);
      if (listed[2] === "/recent") {
        const limit = Number(searchParams.get("limit") ?? 20);
        return Response.json({
          sessions: selected.flatMap(({ id }) =>
            rows
              .filter((s) => s.agent_id === id)
              .sort(newest)
              .slice(0, limit)
              .map(summary),
          ),
        });
      }
      const observed_at = new Date().toISOString();
      const since = searchParams.get("since");
      const until = searchParams.get("until") ?? observed_at;
      const told = (rows: Session[]) => ({
        ...counts(rows),
        ...(since && { period: periodOf(rows, since, until) }),
      });
      const bucket = searchParams.get("bucket") as Bucket | null;
      return Response.json({
        observed_at,
        ...(since && { since, until }),
        total: told(rows),
        ...(since &&
          bucket && { buckets: divided(rows, since, until, bucket) }),
        agents: selected.map(({ id }) => ({
          agent_id: id,
          ...told(rows.filter((s) => s.agent_id === id)),
        })),
      });
    }
    return paged(scoped, searchParams);
  }
  const of = /^\/v1\/agents\/([^/]+)\/sessions$/.exec(pathname);
  if (method === "GET" && of) {
    return paged(
      sessions.filter((session) => session.agent_id === of[1]),
      searchParams,
    );
  }
  const asked =
    /^\/v1\/sessions\/([^/]+)(?:\/(calls|turns|events|record|mcp-servers)(?:\/([^/]+))?)?$/.exec(
      pathname,
    );
  if (!asked) {
    const of = pathname.startsWith("/v1/sessions/") && pathname.split("/")[3];
    const session = sessions.find((other) => other.id === of);
    const told = session && (turns.get(session.id) ?? []);
    if (told && method === "GET" && pathname.endsWith("/queue")) {
      const turn = told.find((other) => other.id === pathname.split("/")[5]);
      return turn
        ? Response.json(queuedOf(told, turn))
        : notFound("no such turn");
    }
    return told ? attendBeside(session, told, url, init) : null;
  }
  const [, named, part, server] = asked;
  const session = sessions.find((other) => other.id === named);
  if (!session) return notFound("no such session");
  if (method === "GET" && !part) return Response.json(session);
  if (method === "GET" && part === "calls") {
    const before = searchParams.get("before") ?? "g";
    const made = sessions
      .flatMap((other) =>
        (turns.get(other.id) ?? []).map((turn) => ({ turn, session: other })),
      )
      .filter(
        ({ turn }) => turn.parent_session === session.id && turn.id < before,
      )
      .sort((a, b) => (a.turn.id < b.turn.id ? 1 : -1))
      .slice(0, Number(searchParams.get("limit") ?? 20));
    return Response.json({ calls: made });
  }
  if (method === "GET" && part === "turns") {
    // Newest first, and a page of them before the one that the request
    // names.
    const id = searchParams.get("turn");
    if (id) {
      const turn = turns.get(session.id)?.find((entry) => entry.id === id);
      return turn ? Response.json({ turns: [turn] }) : notFound("no such turn");
    }
    const before = Number(searchParams.get("before") ?? Infinity);
    const page = (turns.get(session.id) ?? [])
      .filter((turn) => turn.seq < before)
      .toReversed()
      .slice(0, Number(searchParams.get("limit") ?? 20));
    return Response.json({ turns: page });
  }
  if (method === "GET" && part === "events") {
    goOn(session, init?.signal);
    return follow(session, backgroundOf(session), init?.signal);
  }
  if (method === "PUT" && !part) {
    if (!actsIn(me, session)) return forbidden();
    const { title } = JSON.parse(String(init?.body)) as { title: string };
    if (!title.trim())
      return refused(400, "invalid_request", "title must not be blank");
    session.title = title;
    changed(session);
    return Response.json(session);
  }
  if (method === "DELETE" && !part) {
    if (!manages(me, session)) return forbidden();
    if (
      (turns.get(session.id) ?? []).some(
        (turn) => !ended(turn) && turn.execution !== "quarantined",
      )
    ) {
      return refused(409, "session_busy", "a turn of the session runs");
    }
    if (!session.ended_at) {
      session.ended_at = new Date().toISOString();
    }
    delete session.sandbox;
    changed(session);
    return Response.json(session);
  }
  if (method === "DELETE" && part === "record") {
    if (!manages(me, session)) return forbidden();
    if (!session.ended_at) {
      return refused(409, "session_not_ended", "the session has not ended");
    }
    sessions.splice(sessions.indexOf(session), 1);
    turns.delete(session.id);
    const agent = agents.find((other) => other.id === session.agent_id);
    if (agent) {
      tell(agent.space, "deleted", { kind: "session", id: session.id });
    }
    return new Response(null, { status: 204 });
  }
  if (part === "mcp-servers" && (method === "PUT" || method === "DELETE")) {
    return serve(session, method, server, init);
  }
  return null;
};

// What a turn waits for: an earlier one, or else its sender's sessions, as if
// those that are at work were as many as may be.
function queuedOf(told: Turn[], turn: Turn): Queued {
  if (turn.state !== "queued") return {};
  if (told.some((other) => other.seq < turn.seq && !ended(other)))
    return { waits_for: "turn" };
  const at = (session: Session): ActiveSession["at"] => [
    ...(session.background ? (["background"] as const) : []),
    ...(session.last_turn?.state === "running" ? (["turn"] as const) : []),
  ];
  const holding = sessions.filter(
    (other) =>
      other.owner?.subject === turn.sender?.subject && at(other).length > 0,
  );
  return {
    waits_for: "sender",
    limit: holding.length,
    sessions: holding.map((other) => ({
      id: other.id,
      agent_id: other.agent_id,
      space: agents.find((agent) => agent.id === other.agent_id)!.space,
      title: other.title,
      at: at(other),
    })),
  };
}

// Turns an MCP server of the agent's space on or off for the session's
// next turns, or gives it its agent's again.
function serve(
  session: Session,
  method: string,
  server: string | undefined,
  init?: RequestInit,
): Response {
  const agent = agents.find((other) => other.id === session.agent_id);
  if (!agent) return notFound("no such session");
  if (
    !actsIn(me, session) ||
    (!me.admin && me.roles?.[agent.space] !== "editor")
  )
    return forbidden();
  if (session.ended_at) {
    return refused(409, "session_ended", "the session has ended");
  }
  const named = (ids: string[]) =>
    mcpServers
      .filter((server) => ids.includes(server.id))
      .map(({ id, name }) => ({ id, name }));
  if (method === "DELETE" && !server) {
    // The agent's again.
    session.mcp_servers = named(agent.mcp_servers ?? []);
  } else if (method === "PUT" && server) {
    const found = mcpServers.find(
      (other) => other.id === server && other.space === agent.space,
    );
    if (!found) return notFound("no such MCP server in the agent's space");
    const { enabled } = JSON.parse(String(init?.body)) as {
      enabled: boolean;
    };
    const on = (session.mcp_servers ?? []).map((other) => other.id);
    session.mcp_servers = named(
      enabled ? [...on, found.id] : on.filter((id) => id !== found.id),
    );
  } else {
    return notFound("no such resource");
  }
  if (session.mcp_servers.length === 0) delete session.mcp_servers;
  changed(session);
  return Response.json(session);
}

function needsResponse(s: Session) {
  return waits(s) && !s.ended_at && actsIn(me, s);
}

function summary(s: Session): SessionSummary {
  const state = s.last_turn?.state;
  return {
    id: s.id,
    agent_id: s.agent_id,
    title: s.title,
    active_at: s.active_at,
    status: s.ended_at
      ? "ended"
      : waits(s)
        ? "waiting"
        : state === "running" || state === "queued" || state === "failed"
          ? state
          : s.background
            ? "background"
            : "idle",
    needs_response: !!needsResponse(s),
  };
}

function counts(rows: Session[]): SessionCounts {
  const counts: SessionCounts = {
    open: 0,
    waiting: 0,
    needs_response: 0,
    running: 0,
    queued: 0,
    failed: 0,
    background: 0,
    idle: 0,
  };
  for (const s of rows) {
    if (!counts.last_active_at || s.active_at > counts.last_active_at)
      counts.last_active_at = s.active_at;
    const { status, needs_response } = summary(s);
    if (status !== "ended" && status !== "unknown") {
      counts.open++;
      counts[status]++;
      if (needs_response) counts.needs_response++;
    }
  }
  return counts;
}

// What was asked in the sessions in some time, and what that took, with the
// follow-ups that began in it.
function periodOf(
  rows: Session[],
  since: string,
  until: string,
): SessionPeriod {
  const inside = (at: string) => at >= since && at < until;
  const received = rows.flatMap((s) =>
    (turns.get(s.id) ?? []).filter((turn) => inside(turn.created_at)),
  );
  const told = received.filter(
    (turn) => turn.ended_at && turn.usage?.total_tokens !== undefined,
  );
  const followed = rows.flatMap((s) =>
    followedBy(s.id).filter((work) => inside(work.started_at) && work.usage),
  );
  const used = [...told, ...followed].map(({ usage }) => usage);
  return {
    requests: received.length,
    distinct_sessions: rows.filter((s) =>
      (turns.get(s.id) ?? []).some((turn) => inside(turn.created_at)),
    ).length,
    ended_sessions: rows.filter((s) => s.ended_at && inside(s.ended_at)).length,
    failed_requests: received.filter((turn) => turn.state === "failed").length,
    waiting_requests: received.filter((turn) => turn.waiting && !turn.ended_at)
      .length,
    reported_requests: told.length,
    ...(used.length > 0 && { usage: together(used) }),
  };
}

// The same by the parts of the time.
function divided(
  rows: Session[],
  since: string,
  until: string,
  bucket: Bucket,
) {
  const starts = [since];
  let next = startOf(new Date(since), bucket, 1);
  while (next.toISOString() < until) {
    starts.push(next.toISOString());
    next = startOf(next, bucket, 1);
  }
  return starts.map((start, nth) => {
    const { requests, distinct_sessions, failed_requests, usage } = periodOf(
      rows,
      start,
      starts[nth + 1] ?? until,
    );
    return { start, requests, distinct_sessions, failed_requests, usage };
  });
}

function newest(a: Session, b: Session) {
  return b.active_at.localeCompare(a.active_at) || b.id.localeCompare(a.id);
}

// Apply the same filters to the list and the count before pagination.
function matching(of: Session[], asked: URLSearchParams): Session[] {
  const text = asked.get("q")?.trim().toLowerCase();
  const statuses = asked.getAll("status");
  return of
    .filter((session) => {
      const mine =
        session.owner?.issuer === me.issuer &&
        session.owner?.subject === me.subject;
      if (asked.get("mine") === "true" && !mine) return false;
      if (asked.get("needs_response") === "true" && !needsResponse(session))
        return false;
      if (statuses.length && !statuses.includes(summary(session).status))
        return false;
      if (!text) return true;
      const agent = agents.find((other) => other.id === session.agent_id);
      return (
        session.id.toLowerCase().endsWith(text) ||
        [session.title, session.owner?.name, agent?.name].some((field) =>
          field?.toLowerCase().includes(text),
        )
      );
    })
    .filter(
      (session) =>
        (!asked.has("ended") ||
          (asked.get("ended") === "true") === !!session.ended_at) &&
        (!asked.has("called") ||
          (asked.get("called") === "true") === !!session.parent_session),
    );
}

// A page in the order that is asked for, after the last session of the page
// before.
function paged(of: Session[], asked: URLSearchParams): Response {
  const order = asked.get("order");
  if (
    order === "waiting" &&
    asked.get("needs_response") !== "true" &&
    asked.getAll("status").join() !== "waiting"
  )
    return refused(400, "invalid_request", "order=waiting lists what waits");
  // The sessions are in the order of their cursors: a time or a number, and
  // the ID.
  type Cursor = [string | number, string];
  const cursor = (session: Session): Cursor => {
    const { id, active_at, waiting_since = active_at, usage } = session;
    if (order === "tokens")
      return [
        (usage?.total_tokens ?? 0) - (usage?.cached_read_tokens ?? 0),
        id,
      ];
    return [order === "waiting" ? waiting_since : active_at, id];
  };
  const rises = order === "waiting" || order === "inactive";
  const after = ([a, x]: Cursor, [b, y]: Cursor) =>
    a === b ? (rises ? x > y : x < y) : rises ? a > b : a < b;
  const [value, id] = asked.get("before")?.split(",") ?? [];
  const last: Cursor | undefined = id
    ? [order === "tokens" ? Number(value) : value!, id]
    : undefined;
  const page = matching(of, asked)
    .toSorted((a, b) => (after(cursor(a), cursor(b)) ? 1 : -1))
    .filter((session) => !last || after(cursor(session), last))
    .slice(0, Number(asked.get("limit") ?? 20));
  return Response.json({ sessions: page });
}
