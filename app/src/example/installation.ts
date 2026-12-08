// An example of an installation, for development without one and for tests.
import type { Agent, McpServer, Me, Space } from "../client/api.ts";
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

export const spaces: Space[] = Object.entries(me.roles ?? {}).map(
  ([name, role]) => ({ name, created_at: "2026-12-01T09:00:00Z", role }),
);

// An agent's name, description, harness, model, MCP servers and open
// sessions.
type Registered = [string, string, string, string, string[], number];

// The agents of each space, in the order in which they were registered. One
// space has many, and one has none.
// prettier-ignore
const registered: Record<string, Registered[]> = {
  default: [
    ["assistant", "", "claude-code", "claude-sonnet-5-5", ["search"], 2],
    ["coder", "Writes and runs code", "codex", "gpt-5.2", [], 1],
    ["researcher", "자료를 찾아 요약한다", "opencode", "qwen3-coder", ["search"], 0],
  ],
  growth: [],
  payments: [
    ["ledger-auditor", "Checks the ledger against the processor's reports", "codex", "gpt-5.2", ["postgres", "stripe"], 1],
    ["refund-helper", "환불 요청을 정책에 맞춰 검토한다", "claude-code", "claude-sonnet-5-5", ["stripe", "zendesk"], 3],
    ["payments-engineer", "Works on the payment and settlement services", "codex", "gpt-5.2", ["github", "postgres", "sentry"], 4],
    ["chargeback-writer", "Drafts the evidence for a disputed charge", "claude-code", "claude-haiku-5-5", ["stripe"], 0],
    ["fraud-analyst", "", "opencode", "qwen3-coder", ["bigquery"], 0],
    ["invoice-checker", "세금계산서와 정산 금액을 대조한다", "opencode", "coder-small", ["postgres"], 0],
  ],
  platform: [
    ["reviewer", "Reviews changes before they merge", "codex", "gpt-5.2", ["github", "search"], 7],
    ["backend-engineer", "결제와 정산 서비스의 백엔드 작업을 맡는다", "codex", "gpt-5.2", ["github", "postgres", "sentry"], 6],
    ["incident-scribe", "Writes the timeline of an incident from its channel and its alerts", "claude-code", "claude-sonnet-5-5", ["slack", "pagerduty"], 4],
    ["qa-runner", "Runs the regression suite and triages what fails", "codex", "gpt-5.2", ["github", "browser"], 8],
    ["docs-writer", "API 문서와 릴리스 노트를 쓴다", "opencode", "coder-small", ["github"], 5],
    ["data-analyst", "Answers questions about the warehouse with SQL", "opencode", "qwen3-coder", ["bigquery"], 3],
    ["release-helper", "Cuts releases and writes their notes", "codex", "gpt-5.2", ["github"], 2],
    ["sql-helper", "", "opencode", "coder-small", ["postgres"], 1],
    ["cost-reporter", "월별 클라우드 비용을 요약한다", "opencode", "coder-small", ["bigquery", "slack"], 1],
    ["translator", "Translates documents between Korean and English", "claude-code", "claude-haiku-5-5", [], 0],
    ["onboarding-buddy", "Answers new engineers' questions about the codebase", "claude-code", "claude-sonnet-5-5", ["github", "search"], 0],
    ["security-auditor", "Looks for secrets and risky changes in pull requests", "codex", "gpt-5.2", ["github"], 0],
    ["api-designer", "Reviews API changes against the style guide", "claude-code", "claude-sonnet-5-5", ["github"], 0],
    ["changelog-bot", "", "opencode", "coder-small", ["github"], 0],
    ["dependency-updater", "Bumps dependencies and fixes what breaks", "codex", "gpt-5.2", ["github"], 2],
    ["flaky-test-hunter", "Finds the tests that fail without a reason, and why", "codex", "gpt-5.2", ["github", "browser"], 1],
    ["infra-planner", "Terraform 변경을 계획하고 위험을 짚는다", "claude-code", "claude-sonnet-5-5", ["github", "aws"], 0],
    ["log-investigator", "Reads logs and traces to find where a request failed", "opencode", "qwen3-coder", ["loki", "sentry"], 3],
    ["migration-writer", "Writes and rehearses database migrations", "codex", "gpt-5.2", ["postgres", "github"], 0],
    ["oncall-assistant", "온콜 인수인계 문서를 정리한다", "claude-code", "claude-haiku-5-5", ["slack", "pagerduty"], 1],
    ["perf-profiler", "Profiles slow endpoints and proposes fixes", "codex", "gpt-5.2", ["github", "grafana"], 0],
    ["pr-summarizer", "", "opencode", "coder-small", ["github"], 0],
    ["runbook-keeper", "Keeps the runbooks in step with the systems", "claude-code", "claude-sonnet-5-5", ["github", "search"], 0],
    ["schema-reviewer", "스키마 변경을 리뷰한다", "codex", "gpt-5.2", ["postgres"], 1],
    ["support-triager", "Sorts incoming tickets and drafts first replies", "claude-code", "claude-haiku-5-5", ["zendesk"], 4],
    ["test-writer", "Writes the tests that a change is missing", "codex", "gpt-5.2", ["github"], 2],
    ["ux-copy-editor", "Edits interface copy for clarity and tone", "claude-code", "claude-sonnet-5-5", [], 0],
    ["customer-data-platform-migration-coordinator", "Coordinates the migration of customer data from the old platform to the new one, one tenant at a time", "codex", "gpt-5.2", ["github", "postgres", "bigquery", "slack"], 0],
  ],
  research: [
    ["paper-reader", "Summarizes papers and what they claim", "claude-code", "claude-sonnet-5-5", ["search"], 2],
    ["experiment-runner", "실험을 돌리고 결과를 표로 정리한다", "codex", "gpt-5.2", ["github"], 5],
    ["dataset-curator", "", "opencode", "qwen3-coder", ["bigquery"], 0],
    ["eval-writer", "Writes evaluations for a model's new behavior", "codex", "gpt-5.2", ["github"], 1],
    ["citation-checker", "Checks that every claim has a source", "claude-code", "claude-haiku-5-5", ["search"], 0],
    ["notebook-cleaner", "노트북을 재현 가능한 스크립트로 바꾼다", "opencode", "coder-small", ["github"], 0],
    ["survey-analyst", "Codes survey answers and counts them", "opencode", "qwen3-coder", [], 0],
    ["plot-maker", "", "codex", "gpt-5.2", [], 0],
    ["literature-scout", "Finds what was published on a question this year", "claude-code", "claude-sonnet-5-5", ["search"], 1],
  ],
  support: [
    ["ticket-triager", "Sorts incoming tickets by product and urgency", "claude-code", "claude-haiku-5-5", ["zendesk"], 9],
    ["reply-drafter", "고객 문의에 답장 초안을 쓴다", "claude-code", "claude-sonnet-5-5", ["zendesk", "search"], 6],
    ["bug-reproducer", "Reproduces a reported bug and files it", "codex", "gpt-5.2", ["github", "browser"], 2],
    ["faq-keeper", "", "opencode", "coder-small", ["search"], 0],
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

// An ID of the API's form, with the numbers in it.
export function id(kind: number, space: number, index: number): string {
  const hex = (n: number, width: number) => n.toString(16).padStart(width, "0");
  return `0193a8b0-${hex(kind, 4)}-7000-8000-${hex(space, 4)}${hex(index, 8)}`;
}

export const agents: Agent[] = Object.entries(registered).flatMap(
  ([space, rows], spaceIndex) => {
    const servers = [...new Set(rows.flatMap((row) => row[4]))];
    return rows.map(
      ([name, description, harness, model, tools, open], index): Agent => {
        const minute = String(index).padStart(2, "0");
        return {
          id: id(1, spaceIndex, index),
          space,
          name,
          ...(description && { description }),
          harness,
          provider: id(2, spaceIndex, 0),
          model,
          ...(tools.length > 0 && {
            mcp_servers: tools.map((tool) =>
              id(3, spaceIndex, servers.indexOf(tool)),
            ),
            mcp_server_names: tools,
          }),
          ...(open > 0 && { open_sessions: open }),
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
      // One runs in the sandbox.
      ...(name === "browser"
        ? { transport: "stdio" }
        : { transport: "http", url: `https://mcp.example.com/${name}` }),
    })),
);
