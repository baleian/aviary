// What an agent of the example installation draws: surfaces of A2UI, as an
// agent's calls of show draw them, with data that looks real.
import { CATALOG } from "../a2ui/catalog.ts";
import type { AnswerItem, Item, SurfaceItem, ToolCall } from "../client/api.ts";

type Component = Record<string, unknown>;

// A surface as an agent draws it: its components, the first of them its
// root, and its data.
export function surface(
  id: string,
  components: Component[],
  dataModel?: Record<string, unknown>,
  asked = false,
): SurfaceItem {
  return {
    type: "surface",
    id,
    messages: [
      {
        version: "1.0",
        createSurface: {
          surfaceId: id,
          catalogId: CATALOG,
          components,
          ...(dataModel && { dataModel }),
        },
      },
    ],
    ...(asked && { asked: true }),
  };
}

// What a person answered on a surface.
export function answered(
  surface: string,
  text: string,
  action?: AnswerItem["action"],
): AnswerItem {
  return { type: "answer", surface, text, ...(action && { action }) };
}

const at = (path: string) => ({ "@path": path });
const say = (id: string, text: unknown, variant?: string): Component => ({
  id,
  component: "Text",
  text,
  ...(variant && { variant }),
});
const column = (id: string, children: string[]): Component => ({
  id,
  component: "Column",
  children,
});
const row = (id: string, children: string[], align?: string): Component => ({
  id,
  component: "Row",
  children,
  ...(align && { align }),
});
const button = (
  id: string,
  label: string,
  name: string,
  context: Record<string, unknown> = {},
  variant?: string,
): Component[] => [
  {
    id,
    component: "Button",
    child: `${id}Label`,
    action: { event: { name, context } },
    ...(variant && { variant }),
  },
  say(`${id}Label`, label),
];

// A query that the agent ran on the warehouse.
const query = (sql: string, rows: number): ToolCall => ({
  type: "tool_call",
  id: "",
  title: "bigquery: query",
  kind: "other",
  status: "completed",
  mcp: { server: "", tool: "query" },
  input: { sql },
  content: [{ type: "text", text: `${rows} rows` }],
});

const weeks = [
  "Sep 22",
  "Sep 29",
  "Oct 6",
  "Oct 13",
  "Oct 20",
  "Oct 27",
  "Nov 3",
  "Nov 10",
  "Nov 17",
  "Nov 24",
  "Dec 1",
  "Dec 8",
];

// A month of sign-ups: figures, how they went by week, and the plans.
export const signups: Item[] = [
  {
    type: "thought",
    text: "Sign-ups by week and plan, against last month, then conversion and churn.",
  },
  query(
    "select week, channel, count(*) from signups where week >= '2026-09-22' group by 1, 2",
    24,
  ),
  query(
    "select plan, accounts, churn, trial_share from plans_monthly where month = '2026-11'",
    5,
  ),
  {
    type: "message",
    text: "Sign-ups rose **12%** on October, almost all of it self-serve. Team churns least; Starter lost the most accounts after its price change.",
  },
  surface(
    "signups",
    [
      column("root", ["figures", "weekly", "plans"]),
      row("figures", ["total", "conversion", "churn", "mrr"]),
      {
        id: "total",
        component: "Stat",
        label: "Sign-ups",
        value: 4812,
        delta: 0.121,
        against: "vs Oct",
        trend: at("/trend"),
      },
      {
        id: "conversion",
        component: "Stat",
        label: "Paid conversion",
        value: 0.184,
        format: "percent",
        delta: 0.006,
        deltaFormat: "points",
      },
      {
        id: "churn",
        component: "Stat",
        label: "Monthly churn",
        value: 0.021,
        format: "percent",
        delta: -0.003,
        deltaFormat: "points",
        better: "down",
      },
      {
        id: "mrr",
        component: "Stat",
        label: "New MRR",
        value: 48200,
        format: "currency",
        delta: 0.08,
        against: "vs Oct",
      },
      {
        id: "weekly",
        component: "Chart",
        kind: "area",
        title: "Sign-ups by week",
        subtitle: "Last 12 weeks",
        labels: at("/weeks"),
        series: at("/byWeek"),
        marks: [{ at: 7, label: "Price change" }],
      },
      {
        id: "plans",
        component: "Table",
        columns: [
          { key: "plan", label: "Plan" },
          { key: "accounts", label: "Accounts", kind: "number" },
          { key: "trial", label: "From trial", kind: "bar" },
          { key: "churn", label: "Churn", kind: "delta", better: "down" },
          {
            key: "status",
            label: "Status",
            kind: "badge",
            tones: { Growing: "good", Steady: "info", Shrinking: "warn" },
          },
        ],
        rows: at("/plans"),
        action: { event: { name: "open_plan", context: {} } },
        actionLabel: "Open",
      },
    ],
    {
      trend: [
        3610, 3720, 3690, 3880, 4010, 3950, 4120, 4290, 4210, 4480, 4620, 4812,
      ],
      weeks,
      byWeek: [
        {
          name: "Self-serve",
          values: [
            820, 860, 845, 900, 940, 925, 980, 1010, 990, 1060, 1100, 1150,
          ],
        },
        {
          name: "Sales",
          values: [140, 152, 148, 160, 158, 171, 165, 178, 182, 176, 190, 198],
        },
      ],
      plans: [
        {
          plan: "Team",
          accounts: 1312,
          trial: 0.62,
          churn: -0.004,
          status: "Growing",
        },
        {
          plan: "Business",
          accounts: 418,
          trial: 0.31,
          churn: 0.001,
          status: "Steady",
        },
        {
          plan: "Enterprise",
          accounts: 64,
          trial: 0.08,
          churn: 0,
          status: "Steady",
        },
        {
          plan: "Starter",
          accounts: 2856,
          trial: 0.84,
          churn: 0.012,
          status: "Shrinking",
        },
        {
          plan: "Education",
          accounts: 162,
          trial: 0.45,
          churn: -0.002,
          status: "Growing",
        },
      ],
    },
  ),
  {
    type: "message",
    text: "Open a plan to see its accounts.",
  },
];

// The draft of an email that waits for the person: who to send it to, what
// it says, and how it sounds.
export const draft: Item[] = [
  {
    type: "thought",
    text: "Kim renews on Jan 4. Mention the seats they added and the new SSO.",
  },
  query(
    "select seats, added, renews_on from accounts where name = 'Northwind'",
    1,
  ),
  surface(
    "mail",
    [
      column("root", ["title", "to", "subject", "body", "tone", "actions"]),
      say("title", "Renewal reminder · Northwind", "caption"),
      { id: "to", component: "TextField", label: "To", value: at("/to") },
      {
        id: "subject",
        component: "TextField",
        label: "Subject",
        value: at("/subject"),
      },
      {
        id: "body",
        component: "TextField",
        label: "Message",
        value: at("/body"),
        variant: "longText",
      },
      {
        id: "tone",
        component: "ChoicePicker",
        label: "Tone",
        variant: "mutuallyExclusive",
        displayStyle: "chips",
        options: [
          { label: "Friendly", value: "friendly" },
          { label: "Formal", value: "formal" },
          { label: "Brief", value: "brief" },
        ],
        value: at("/tone"),
      },
      row("actions", ["send", "shorter"]),
      ...button(
        "send",
        "Send",
        "send",
        { to: at("/to"), subject: at("/subject"), body: at("/body") },
        "primary",
      ),
      ...button("shorter", "Make it shorter", "shorten"),
    ],
    {
      to: "kim@northwind.example",
      subject: "Your Northwind plan renews on January 4",
      body: "Hi Kim,\n\nYour Team plan renews on January 4 for 48 seats, the 6 you added in October included. Single sign-on is now part of the plan, so your team can sign in with Okta from the next renewal.\n\nIf you want to change the number of seats before then, reply to this email.\n\nBest,\nAda",
      tone: ["friendly"],
    },
    true,
  ),
];

// A discount that the agent asked the person to approve, which they changed
// once and then approved.
export const discount: Item[] = [
  query(
    "select arr, seats, tenure_months from accounts where name = 'Blue Harbor'",
    1,
  ),
  surface(
    "offer",
    [
      column("root", ["head", "details", "share", "actions"]),
      say(
        "head",
        "**Blue Harbor** asks for a discount to renew for two years.",
      ),
      {
        id: "details",
        component: "KeyValue",
        columns: 3,
        items: [
          { label: "ARR", value: "$84,000" },
          { label: "Seats", value: 120 },
          { label: "Customer since", value: "Mar 2023" },
        ],
      },
      {
        id: "share",
        component: "Slider",
        label: "Discount (%)",
        min: 0,
        max: 30,
        steps: 30,
        value: at("/discount"),
      },
      row("actions", ["approve", "decline"]),
      ...button(
        "approve",
        "Approve",
        "approve",
        { discount: at("/discount") },
        "primary",
      ),
      ...button("decline", "Decline", "decline"),
    ],
    { discount: 15 },
    true,
  ),
  answered("offer", "Make it 12% if they sign this week."),
  {
    type: "thought",
    text: "12%, on the condition that they sign by Friday.",
  },
  {
    type: "tool_call",
    id: "",
    title: "crm: update_deal",
    kind: "other",
    status: "completed",
    mcp: { server: "", tool: "update_deal" },
  },
  answered("offer", "Approve", {
    name: "approve",
    context: { discount: 12 },
  }),
  {
    type: "message",
    text: "Approved 12% for two years if Blue Harbor signs by Friday. The deal in the CRM says so.",
  },
];

const regions = ["Seoul", "Tokyo", "Frankfurt", "Virginia", "São Paulo"];
const hours = ["00", "03", "06", "09", "12", "15", "18", "21"];

// How the API did this week: latency by region, errors by kind, where time
// goes, and when traffic comes.
export const latency: Item[] = [
  query("select region, p50, p95, p99 from latency_weekly", 15),
  {
    type: "message",
    text: "São Paulo is the slow one: its p99 is **2.4×** Seoul's, and most of its time goes to the database.",
  },
  surface("latency", [
    column("root", ["byRegion", "pair", "time", "traffic"]),
    {
      id: "byRegion",
      component: "Chart",
      kind: "bar",
      title: "Latency by region",
      subtitle: "This week, in milliseconds",
      labels: regions,
      series: [
        { name: "p50", values: [42, 48, 55, 61, 96] },
        { name: "p95", values: [120, 131, 150, 162, 264] },
        { name: "p99", values: [210, 238, 260, 291, 508] },
      ],
      unit: " ms",
    },
    row("pair", ["errors", "ranked"]),
    {
      id: "errors",
      component: "Chart",
      kind: "stacked",
      title: "Errors by day",
      labels: ["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"],
      series: [
        { name: "Timeouts", values: [12, 9, 14, 30, 11, 6, 5] },
        { name: "5xx", values: [8, 7, 6, 12, 9, 4, 3] },
        { name: "Rate limited", values: [3, 4, 2, 9, 5, 2, 1] },
      ],
      height: 180,
    },
    {
      id: "ranked",
      component: "Chart",
      kind: "hbar",
      title: "Slowest endpoints, p95",
      labels: [
        "POST /checkout",
        "GET /orders",
        "GET /search",
        "POST /refunds",
        "GET /invoices",
      ],
      series: [{ name: "p95", values: [612, 408, 377, 290, 164] }],
      unit: " ms",
    },
    {
      id: "time",
      component: "Chart",
      kind: "segments",
      title: "Where a checkout's time goes",
      labels: ["Database", "Payment provider", "Application", "Network"],
      series: [{ name: "Time", values: [248, 196, 102, 66] }],
      unit: " ms",
    },
    {
      id: "traffic",
      component: "Chart",
      kind: "heatmap",
      title: "Requests by hour, UTC",
      labels: hours,
      rows: regions.map((name, region) => ({
        name,
        values: hours.map(
          (_, hour) =>
            Math.round(
              (40 + 60 * Math.sin(((hour + region * 2) / 8) * Math.PI) ** 2) *
                (1 + region * 0.15),
            ) * 100,
        ),
      })),
    },
  ]),
];

// How a release rolls out: where it is, what happened, and what to watch.
export const rollout: Item[] = [
  {
    type: "tool_call",
    id: "",
    title: "kubectl rollout status deploy/api",
    kind: "execute",
    status: "completed",
    input: { command: "kubectl rollout status deploy/api" },
  },
  surface("rollout", [
    column("root", ["warning", "progress", "split", "code"]),
    {
      id: "warning",
      component: "Notice",
      tone: "warn",
      title: "The canary's error rate is above its budget",
      text: "0.42% of requests to **v2.14.0** fail, against a budget of 0.25%. Most are timeouts from the new retry path.",
    },
    {
      id: "progress",
      component: "Progress",
      label: "Rollout of v2.14.0",
      value: 0.35,
      caption: "35 of 100 pods, paused at the canary step",
      tone: "warn",
    },
    row("split", ["events", "facts"]),
    {
      id: "events",
      component: "Timeline",
      items: [
        { title: "Release cut", time: "09:12", tone: "good" },
        { title: "Canary at 10%", time: "09:40", text: "Error rate 0.08%" },
        { title: "Canary at 35%", time: "10:05" },
        {
          title: "Error budget exceeded",
          time: "10:21",
          text: "Rollout paused by the policy",
          tone: "bad",
        },
      ],
    },
    {
      id: "facts",
      component: "KeyValue",
      columns: 1,
      items: [
        { label: "Version", value: "v2.14.0", mono: true },
        { label: "Owner", value: "Payments platform" },
        { label: "Change", value: "#4821", mono: true },
        { label: "Started", value: "Today, 09:12" },
      ],
    },
    {
      id: "code",
      component: "Code",
      title: "Roll back",
      language: "bash",
      code: "kubectl rollout undo deploy/api --to-revision=41\nkubectl rollout status deploy/api",
    },
  ]),
  {
    type: "message",
    text: "I paused the rollout. Roll back, or keep the canary for an hour to see whether the timeouts settle?",
  },
];
