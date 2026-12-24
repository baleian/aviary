// An example of an installation, for development without one and for tests.
import type { Agent, McpServer, Me, Provider, Space } from "../client/api.ts";
import type { Handler } from "./answer.ts";
import { issuer } from "./provider.ts";

export const me: Me = {
  kind: "person",
  issuer,
  subject: "5d6b1f0e-8c3a-4e7b-9a21-0f4c6d8e2b13",
  name: "Ada Kim",
  admin: false,
  roles: {
    default: "member",
    growth: "member",
    payments: "editor",
    platform: "editor",
    research: "member",
    support: "member",
  },
};

// The spaces that declare a secret store: the person edits two of them.
const withStore = ["payments", "platform", "support"];

export const spaces: Space[] = Object.entries(me.roles ?? {}).map(
  ([name, role]) => ({
    name,
    created_at: "2026-12-01T09:00:00Z",
    role,
    ...(withStore.includes(name) && {
      secret_provider: {
        vault: {
          address: "https://vault.example.com",
          mount: "secret",
          path: `${name}/aviary`,
        },
      },
    }),
  }),
);

// An agent's name, description, harness, model and MCP servers.
type Registered = [string, string, string, string, string[]];

// The agents of each space, in the order in which they were registered. One
// space has many, and one has none.
// prettier-ignore
const registered: Record<string, Registered[]> = {
  default: [
    ["assistant", "", "claude-code", "claude-sonnet-5-5", ["search"]],
    ["coder", "Writes and runs code", "codex", "gpt-5.2", []],
    ["researcher", "자료를 찾아 요약한다", "opencode", "qwen3-coder", ["search"]],
  ],
  growth: [],
  payments: [
    ["ledger-auditor", "Checks the ledger against the processor's reports", "codex", "gpt-5.2", ["postgres", "stripe"]],
    ["refund-helper", "환불 요청을 정책에 맞춰 검토한다", "claude-code", "claude-sonnet-5-5", ["stripe", "zendesk"]],
    ["payments-engineer", "Works on the payment and settlement services", "codex", "gpt-5.2", ["github", "postgres", "sentry"]],
    ["chargeback-writer", "Drafts the evidence for a disputed charge", "claude-code", "claude-haiku-5-5", ["stripe"]],
    ["fraud-analyst", "", "opencode", "qwen3-coder", ["bigquery"]],
    ["invoice-checker", "세금계산서와 정산 금액을 대조한다", "opencode", "coder-small", ["postgres"]],
  ],
  platform: [
    ["reviewer", "Reviews changes before they merge", "codex", "gpt-5.2", ["github", "search"]],
    ["backend-engineer", "결제와 정산 서비스의 백엔드 작업을 맡는다", "codex", "gpt-5.2", ["github", "postgres", "sentry"]],
    ["incident-scribe", "Writes the timeline of an incident from its channel and its alerts", "claude-code", "claude-sonnet-5-5", ["slack", "pagerduty"]],
    ["qa-runner", "Runs the regression suite and triages what fails", "codex", "gpt-5.2", ["github", "browser"]],
    ["docs-writer", "API 문서와 릴리스 노트를 쓴다", "opencode", "coder-small", ["github"]],
    ["data-analyst", "Answers questions about the warehouse with SQL", "opencode", "qwen3-coder", ["bigquery"]],
    ["release-helper", "Cuts releases and writes their notes", "codex", "gpt-5.2", ["github"]],
    ["sql-helper", "", "opencode", "coder-small", ["postgres"]],
    ["cost-reporter", "월별 클라우드 비용을 요약한다", "opencode", "coder-small", ["bigquery", "slack"]],
    ["translator", "Translates documents between Korean and English", "claude-code", "claude-haiku-5-5", []],
    ["onboarding-buddy", "Answers new engineers' questions about the codebase", "claude-code", "claude-sonnet-5-5", ["github", "search"]],
    ["security-auditor", "Looks for secrets and risky changes in pull requests", "codex", "gpt-5.2", ["github"]],
    ["api-designer", "Reviews API changes against the style guide", "claude-code", "claude-sonnet-5-5", ["github"]],
    ["changelog-bot", "", "opencode", "coder-small", ["github"]],
    ["dependency-updater", "Bumps dependencies and fixes what breaks", "codex", "gpt-5.2", ["github"]],
    ["flaky-test-hunter", "Finds the tests that fail without a reason, and why", "codex", "gpt-5.2", ["github", "browser"]],
    ["infra-planner", "Terraform 변경을 계획하고 위험을 짚는다", "claude-code", "claude-sonnet-5-5", ["github", "aws"]],
    ["log-investigator", "Reads logs and traces to find where a request failed", "opencode", "qwen3-coder", ["loki", "sentry"]],
    ["migration-writer", "Writes and rehearses database migrations", "codex", "gpt-5.2", ["postgres", "github"]],
    ["oncall-assistant", "온콜 인수인계 문서를 정리한다", "claude-code", "claude-haiku-5-5", ["slack", "pagerduty"]],
    ["perf-profiler", "Profiles slow endpoints and proposes fixes", "codex", "gpt-5.2", ["github", "grafana"]],
    ["pr-summarizer", "", "opencode", "coder-small", ["github"]],
    ["runbook-keeper", "Keeps the runbooks in step with the systems", "claude-code", "claude-sonnet-5-5", ["github", "search"]],
    ["schema-reviewer", "스키마 변경을 리뷰한다", "codex", "gpt-5.2", ["postgres"]],
    ["support-triager", "Sorts incoming tickets and drafts first replies", "claude-code", "claude-haiku-5-5", ["zendesk"]],
    ["test-writer", "Writes the tests that a change is missing", "codex", "gpt-5.2", ["github"]],
    ["ux-copy-editor", "Edits interface copy for clarity and tone", "claude-code", "claude-sonnet-5-5", []],
    ["customer-data-platform-migration-coordinator", "Coordinates the migration of customer data from the old platform to the new one, one tenant at a time", "codex", "gpt-5.2", ["github", "postgres", "bigquery", "slack"]],
  ],
  research: [
    ["paper-reader", "Summarizes papers and what they claim", "claude-code", "claude-sonnet-5-5", ["search"]],
    ["experiment-runner", "실험을 돌리고 결과를 표로 정리한다", "codex", "gpt-5.2", ["github"]],
    ["dataset-curator", "", "opencode", "qwen3-coder", ["bigquery"]],
    ["eval-writer", "Writes evaluations for a model's new behavior", "codex", "gpt-5.2", ["github"]],
    ["citation-checker", "Checks that every claim has a source", "claude-code", "claude-haiku-5-5", ["search"]],
    ["notebook-cleaner", "노트북을 재현 가능한 스크립트로 바꾼다", "opencode", "coder-small", ["github"]],
    ["survey-analyst", "Codes survey answers and counts them", "opencode", "qwen3-coder", []],
    ["plot-maker", "", "codex", "gpt-5.2", []],
    ["literature-scout", "Finds what was published on a question this year", "claude-code", "claude-sonnet-5-5", ["search"]],
    ["analyst", "Answers with figures, charts and forms", "claude-code", "claude-sonnet-5-5", ["bigquery"]],
  ],
  support: [
    ["ticket-triager", "Sorts incoming tickets by product and urgency", "claude-code", "claude-haiku-5-5", ["zendesk"]],
    ["reply-drafter", "고객 문의에 답장 초안을 쓴다", "claude-code", "claude-sonnet-5-5", ["zendesk", "search"]],
    ["bug-reproducer", "Reproduces a reported bug and files it", "codex", "gpt-5.2", ["github", "browser"]],
    ["faq-keeper", "", "opencode", "coder-small", ["search"]],
  ],
};

// The MCP servers that a space has besides those of its agents, so that a
// space has many to choose among.
const more = [
  "calendar",
  "design-files",
  "docs-search",
  "email",
  "error-tracker",
  "feature-flags",
  "metrics",
  "on-call",
  "package-registry",
  "spreadsheets",
  "status-page",
  "wiki",
];

// The agents that draw surfaces, such as charts and forms.
const drawing = new Set(["analyst", "data-analyst", "reply-drafter"]);

// What to ask of the agents for whom someone wrote it.
// prettier-ignore
const asks: Record<string, string[]> = {
  coder: ["Write a script that renames the photos in a folder by date", "이 폴더의 테스트를 돌리고 실패한 것만 고쳐줘"],
  reviewer: ["Review the open pull request", "What could break in this change?", "main에 합치기 전에 빠진 테스트가 있는지 봐줘"],
  "backend-engineer": ["결제 웹훅이 왜 두 번 처리되는지 찾아줘", "Add an index for the slowest query of last week", "정산 배치에 재시도와 백오프를 넣어줘"],
  "incident-scribe": ["Write the timeline of last night's incident", "Summarize the alerts of the last 24 hours, and say which ones belong together and which of them nobody has looked at yet"],
  "docs-writer": ["이번 달 릴리스 노트 초안을 써줘", "Which API pages are out of date?"],
  "data-analyst": ["How did sign-ups go this month?", "지난주 매출이 떨어진 요일과 이유를 찾아줘", "Compare p95 latency before and after the release"],
  analyst: ["How did sign-ups go this month? Show me by plan.", "Draft the renewal email to Northwind"],
};

// Which of a space's providers has the model: the first has OpenAI's, the
// second Anthropic's, and the third those that run nearby.
function providerOf(model: string): number {
  return model.startsWith("gpt-") ? 0 : model.startsWith("claude-") ? 1 : 2;
}

// IDs issued after the initial records of the example installation.
export const sequence = { registered: 100, opened: 0 };

// An ID of the API's form, with the numbers in it.
export function id(kind: number, space: number, index: number): string {
  const hex = (n: number, width: number) => n.toString(16).padStart(width, "0");
  return `0193a8b0-${hex(kind, 4)}-7000-8000-${hex(space, 4)}${hex(index, 8)}`;
}

export const agents: Agent[] = Object.entries(registered).flatMap(
  ([space, rows], spaceIndex) => {
    const servers = [...new Set(rows.flatMap((row) => row[4]))];
    return rows.map(
      ([name, description, harness, model, tools], index): Agent => {
        const minute = String(index).padStart(2, "0");
        return {
          id: id(1, spaceIndex, index),
          space,
          name,
          ...(description && { description }),
          harness,
          provider: id(2, spaceIndex, providerOf(model)),
          model,
          ...(tools.length > 0 && {
            mcp_servers: tools.map((tool) =>
              id(3, spaceIndex, servers.indexOf(tool)),
            ),
            mcp_server_names: tools,
          }),
          ...(drawing.has(name) && { a2ui: true }),
          ...(asks[name] && { examples: asks[name] }),
          created_at: `2026-12-01T09:${minute}:00Z`,
          updated_at: `2026-12-01T09:${minute}:00Z`,
        };
      },
    );
  },
);

// The MCP servers of each space: those that its agents use, in the order in
// which the agents name them, and then the others, in the space that has
// many agents.
export const mcpServers: McpServer[] = Object.entries(registered).flatMap(
  ([space, rows], spaceIndex) =>
    [
      ...new Set([
        ...rows.flatMap((row) => row[4]),
        ...(space === "platform" ? more : []),
      ]),
    ].map((name, index): McpServer => ({
      id: id(3, spaceIndex, index),
      space,
      name,
      created_at: "2026-12-01T09:00:00Z",
      updated_at: "2026-12-01T09:00:00Z",
      // One runs in the sandbox, and the others are at a gateway, which
      // takes a token for each: a key of the space's secret store where the
      // space has one.
      ...(name === "browser"
        ? { transport: "stdio", command: "npx", args: ["@example/browser"] }
        : {
            transport: "http",
            url: `https://mcp.example.com/${name}`,
            headers: [
              {
                name: "authorization",
                secret: withStore.includes(space)
                  ? { key: name }
                  : { stored: true as const },
              },
            ],
          }),
    })),
);

// The model providers of each space that has agents: OpenAI's and
// Anthropic's endpoints with their keys, one that runs nearby without a
// key, and in one space a gateway that takes the token of each turn's
// sender.
export const providers: Provider[] = Object.entries(registered).flatMap(
  ([space, rows], spaceIndex) => {
    if (rows.length === 0) return [];
    const stored = withStore.includes(space);
    const at = { created_at: "2026-12-01T09:00:00Z" };
    const listed: Omit<Provider, "id" | "space" | "updated_at">[] = [
      {
        name: "openai",
        url: "https://api.openai.com/v1",
        api_key: { secret: stored ? { key: "openai" } : { stored: true } },
        ...at,
      },
      {
        name: "anthropic",
        url: "https://api.anthropic.com/v1",
        headers: [{ name: "anthropic-version", value: "2023-06-01" }],
        api_key: { secret: { stored: true } },
        ...at,
      },
      { name: "local", url: "http://localhost:8000/v1", ...at },
      ...(space === "platform"
        ? [
            {
              name: "gateway",
              url: "https://llm-gateway.example.com/platform/v1",
              headers: [
                { name: "x-team", value: "platform" },
                { name: "x-gateway-key", secret: { key: "gateway" } },
              ],
              auth: "user_token",
              ...at,
            },
          ]
        : []),
    ];
    return listed.map((provider, index) => ({
      id: id(2, spaceIndex, index),
      space,
      ...provider,
      updated_at: provider.created_at,
    }));
  },
);

// The keys that the secret stores lack, of those that the spaces' values
// name.
export const missingKeys = ["pagerduty"];

// Answers who the caller is and the spaces that they see.
export const introduce: Handler = (url, init) => {
  if ((init?.method ?? "GET") !== "GET") return null;
  if (url.pathname === "/v1/me") return Response.json(me);
  if (url.pathname === "/v1/spaces") return Response.json({ spaces });
  return null;
};
