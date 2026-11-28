// The surfaces that the agents of the mock draw, as A2UI messages: the same
// ones in the example data and in the turns that the mock plays. Each
// function returns the messages of one surface in the order that an agent
// streams them: the surface with its data first, then its components a few
// at a time, so that it fills in as it comes.

// The catalog of the console. It has the basic components of A2UI too.
export const CATALOG = "urn:aviary:a2ui:v1";
const BASIC = "https://a2ui.org/specification/v1_0/catalogs/basic/catalog.json";
const VERSION = "1.0";

const at = (path) => ({ "@path": path });
const call = (name, args) => ({ "@call": name, args });
const required = (path, message) => ({
  condition: call("required", { value: at(path) }),
  message,
});

// The components, with their properties.
const text = (id, value, more = {}) => ({
  id,
  component: "Text",
  text: value,
  ...more,
});
const caption = (id, value) => text(id, value, { variant: "caption" });
const row = (id, children, more = {}) => ({
  id,
  component: "Row",
  children,
  ...more,
});
const col = (id, children, more = {}) => ({
  id,
  component: "Column",
  children,
  ...more,
});
const card = (id, child) => ({ id, component: "Card", child });
const badge = (id, value, tone) => ({
  id,
  component: "Badge",
  text: value,
  tone,
});
const button = (id, label, action, variant = "default", more = {}) => [
  { id, component: "Button", child: id + "_l", variant, action, ...more },
  text(id + "_l", label),
];
const event = (name, userMessage, context = {}) => ({
  event: { name, userMessage, context },
});

// surface returns the messages that draw a surface, its components sent in
// groups of size.
function surface(
  id,
  components,
  data = {},
  { size = 4, catalog = CATALOG } = {},
) {
  const messages = [
    {
      version: VERSION,
      createSurface: { surfaceId: id, catalogId: catalog, dataModel: data },
    },
  ];
  for (let start = 0; start < components.length; start += size) {
    messages.push({
      version: VERSION,
      updateComponents: {
        surfaceId: id,
        components: components.slice(start, start + size),
      },
    });
  }
  return messages;
}

export const update = (id, path, value) => ({
  version: VERSION,
  updateDataModel: { surfaceId: id, path, value },
});

// ---- Release readiness ------------------------------------------------------

export function readiness(id = "release_42") {
  const checks = [
    {
      check: "Unit and integration tests",
      status: "Passed",
      time: "2m 41s",
      owner: "ci",
    },
    {
      check: "Contract tests: payments",
      status: "Passed",
      time: "48s",
      owner: "ci",
    },
    {
      check: "Coupon expiry (flaky)",
      status: "Flaky",
      time: "1m 02s",
      owner: "Bob Lee",
    },
    {
      check: "Checkout rounding #482",
      status: "Blocker",
      time: "–",
      owner: "Alice Kim",
    },
    {
      check: "Load test: checkout p95",
      status: "Passed",
      time: "6m 10s",
      owner: "ci",
    },
    {
      check: "Migrations: dry run",
      status: "Passed",
      time: "22s",
      owner: "ci",
    },
    { check: "Security scan", status: "Passed", time: "1m 55s", owner: "ci" },
    {
      check: "Docs: webhooks retries",
      status: "Pending",
      time: "–",
      owner: "Docs writer",
    },
    {
      check: "Feature flags cleaned up",
      status: "Passed",
      time: "4s",
      owner: "ci",
    },
  ];
  return surface(
    id,
    [
      col("root", ["head", "stats", "tabs", "warn", "acts"]),
      row("head", ["title", "blockers"], {
        align: "center",
        justify: "spaceBetween",
      }),
      text("title", "# Release 4.2 readiness"),
      badge("blockers", "2 blockers", "bad"),
      row("stats", ["tests", "coverage", "latency", "errors"]),
      {
        id: "tests",
        component: "Stat",
        label: "Tests passing",
        value: at("/tests/passed"),
        caption: "of 412, 3 suites",
        trend: at("/tests/trend"),
      },
      {
        id: "coverage",
        component: "Stat",
        label: "Line coverage",
        value: at("/coverage/now"),
        format: "percent",
        delta: 1.2,
        deltaFormat: "points",
        against: "vs 4.1",
        trend: at("/coverage/trend"),
      },
      {
        id: "latency",
        component: "Stat",
        label: "Checkout p95",
        value: 284,
        unit: " ms",
        delta: -0.12,
        better: "down",
        against: "vs 4.1",
        trend: [338, 331, 325, 320, 322, 309, 301, 298, 290, 288, 286, 284],
      },
      {
        id: "errors",
        component: "Stat",
        label: "Error rate, staging",
        value: 0.0031,
        format: "percent",
        decimals: 2,
        delta: 0.18,
        better: "down",
        against: "vs last week",
        trend: [21, 22, 20, 24, 23, 25, 22, 26, 28, 27, 30, 31],
      },
      {
        id: "tabs",
        component: "Tabs",
        tabs: [
          { title: "Checks", child: "checks" },
          { title: "Changes", child: "changes" },
          { title: "Risk by area", child: "risk" },
        ],
      },
      {
        id: "checks",
        component: "Table",
        columns: [
          { key: "check", label: "Check" },
          {
            key: "status",
            label: "Status",
            kind: "badge",
            tones: {
              Passed: "good",
              Flaky: "warn",
              Blocker: "bad",
              Pending: "neutral",
            },
          },
          { key: "time", label: "Took" },
          { key: "owner", label: "Owner" },
        ],
        rows: at("/checks"),
        shown: 6,
      },
      {
        id: "changes",
        component: "Timeline",
        items: [
          {
            time: "Nov 27, 16:02",
            title: "#211 Retry with backoff for webhooks",
            text: "Five attempts from 200 ms, with jitter.",
            tone: "good",
          },
          {
            time: "Nov 27, 11:40",
            title: "#207 Round prices per line",
            text: "Fixes the cent that two coupons lose, except #482.",
            tone: "warn",
          },
          {
            time: "Nov 26, 18:15",
            title: "#203 Session timeout to 45 minutes",
            tone: "good",
          },
          {
            time: "Nov 26, 09:31",
            title: "#199 Drop the v1 cart endpoints",
            text: "Removed after 30 days without traffic.",
            tone: "info",
          },
        ],
      },
      {
        id: "risk",
        component: "Chart",
        kind: "hbar",
        title: "Changed lines by area",
        subtitle: "Weighted by how often the area broke before",
        labels: [
          "Checkout",
          "Webhooks",
          "Cart",
          "Catalogue",
          "Orders",
          "Search",
        ],
        series: [{ name: "Risk", values: [86, 64, 41, 22, 18, 9] }],
      },
      {
        id: "warn",
        component: "Notice",
        tone: "warn",
        title: "Two things block the release",
        text: "**#482** still loses a cent with two stacked coupons, and the coupon expiry test failed 3 of the last 20 runs on CI.",
      },
      row("acts", ["notes", "blockers_b"]),
      ...button(
        "notes",
        "Draft the release notes",
        event("draft_notes", "Draft the release notes for 4.2"),
        "primary",
      ),
      ...button(
        "blockers_b",
        "Fix the blockers first",
        event("fix_blockers", "Fix the two blockers of 4.2 first"),
      ),
    ],
    {
      tests: {
        passed: 412,
        trend: [388, 390, 392, 398, 401, 400, 404, 406, 408, 410, 411, 412],
      },
      coverage: {
        now: 0.914,
        trend: [
          0.88, 0.884, 0.889, 0.891, 0.893, 0.897, 0.902, 0.905, 0.907, 0.91,
          0.912, 0.914,
        ],
      },
      checks,
    },
  );
}

// ---- Rollout -----------------------------------------------------------------

export function rolloutForm(id = "rollout_42") {
  return surface(
    id,
    [
      card("root", "form"),
      col("form", ["head", "env", "pair", "notify", "guard", "note", "acts"]),
      col("head", ["title", "sub"], { justify: "start" }),
      text("title", "# Roll out 4.2"),
      caption("sub", "I prepared the release. Tell me how to roll it out."),
      {
        id: "env",
        component: "ChoicePicker",
        label: "Where",
        displayStyle: "chips",
        options: [
          { label: "Staging", value: "staging" },
          { label: "Canary", value: "canary" },
          { label: "Production", value: "production" },
        ],
        value: at("/form/env"),
      },
      row("pair", ["traffic", "start"]),
      {
        id: "traffic",
        component: "Slider",
        label: "Traffic at first, %",
        min: 1,
        max: 100,
        value: at("/form/traffic"),
        weight: 1,
      },
      {
        id: "start",
        component: "DateTimeInput",
        label: "Start",
        enableDate: true,
        enableTime: true,
        value: at("/form/start"),
        weight: 1,
      },
      {
        id: "notify",
        component: "ChoicePicker",
        label: "Tell",
        variant: "multipleSelection",
        displayStyle: "chips",
        options: [
          { label: "#releases", value: "releases" },
          { label: "#on-call", value: "oncall" },
          { label: "Customer support", value: "support" },
          { label: "Status page", value: "status" },
        ],
        value: at("/form/notify"),
      },
      {
        id: "guard",
        component: "CheckBox",
        label: "Roll back by myself if errors pass 2% for 5 minutes",
        value: at("/form/guard"),
      },
      {
        id: "note",
        component: "TextField",
        label: "Note for the changelog",
        variant: "longText",
        placeholder: "What changes for integrators",
        value: at("/form/note"),
        "@checks": [required("/form/note", "Write a line for the changelog")],
      },
      row("acts", ["go", "later"]),
      ...button(
        "go",
        "Schedule the rollout",
        event(
          "schedule_rollout",
          call("formatString", {
            value: "Roll out 4.2 to ${/form/env/0} at ${/form/traffic}%",
          }),
          {
            environment: at("/form/env"),
            traffic: at("/form/traffic"),
            start: at("/form/start"),
            notify: at("/form/notify"),
            guard: at("/form/guard"),
            note: at("/form/note"),
          },
        ),
        "primary",
        {
          "@checks": [required("/form/note", "Write a line for the changelog")],
        },
      ),
      ...button("later", "Not now", event("not_now", "Not now"), "borderless"),
    ],
    {
      form: {
        env: ["canary"],
        traffic: 10,
        start: "2026-11-28T15:00",
        notify: ["releases", "oncall"],
        guard: true,
        note: "",
      },
    },
  );
}

// rollout shows a rollout as it goes. Its data changes as the waves pass.
export function rollout(
  id = "rollout_live",
  { environment = "canary", traffic = 10 } = {},
) {
  return surface(
    id,
    [
      card("root", "body"),
      col("body", ["head", "wave", "kv", "steps"]),
      row("head", ["title", "state"], {
        align: "center",
        justify: "spaceBetween",
      }),
      text("title", `# 4.2 on ${environment}`),
      {
        id: "state",
        component: "Badge",
        text: at("/state"),
        tone: at("/tone"),
      },
      {
        id: "wave",
        component: "Progress",
        label: at("/label"),
        value: at("/progress"),
        caption: at("/caption"),
        tone: at("/tone"),
      },
      {
        id: "kv",
        component: "KeyValue",
        columns: 3,
        items: at("/facts"),
      },
      { id: "steps", component: "Timeline", items: at("/steps") },
    ],
    {
      state: "Scheduled",
      tone: "info",
      label: `Waiting to start at ${traffic}%`,
      progress: 0,
      caption: "Starts at 15:00",
      facts: [
        { label: "Version", value: "4.2.0", mono: true },
        { label: "Traffic", value: `${traffic}%` },
        { label: "Guard", value: "Errors over 2%" },
      ],
      steps: [{ time: "14:02", title: "Scheduled by Alice Kim", tone: "info" }],
    },
  );
}

export function rolloutWaves(id, traffic = 10) {
  const waves = [
    [0.18, `Shifting ${traffic}% of traffic`, "Draining old pods"],
    [0.42, `${traffic}% of traffic on 4.2`, "Errors 0.21%, p95 279 ms"],
    [0.7, "Watching for 5 minutes", "Errors 0.19%, p95 281 ms"],
    [1, `${traffic}% healthy`, "Ready for the next wave"],
  ];
  return waves.map(([progress, label, caption], index) => [
    update(id, "/progress", progress),
    update(id, "/label", label),
    update(id, "/caption", caption),
    ...(index === 0
      ? [update(id, "/state", "Rolling out"), update(id, "/tone", "info")]
      : index === waves.length - 1
        ? [update(id, "/state", "Healthy"), update(id, "/tone", "good")]
        : []),
  ]);
}

// ---- Incident ----------------------------------------------------------------

const MINUTES = Array.from({ length: 24 }, (_, index) => {
  const minute = 22 * 60 + 50 + index * 5;
  return `${String(Math.floor(minute / 60) % 24).padStart(2, "0")}:${String(minute % 60).padStart(2, "0")}`;
});

export function incident(id = "incident") {
  const errors = [
    3, 2, 4, 3, 2, 3, 4, 3, 3, 2, 61, 184, 236, 249, 241, 252, 238, 229, 34, 8,
    5, 4, 3, 3,
  ];
  const warnings = [
    11, 12, 10, 12, 11, 13, 12, 12, 14, 11, 44, 71, 88, 92, 86, 90, 84, 80, 30,
    18, 14, 13, 12, 12,
  ];
  return surface(
    id,
    [
      col("root", ["head", "trend", "pair", "endpoints"]),
      row("head", ["title", "sev"], {
        align: "center",
        justify: "spaceBetween",
      }),
      text("title", "# Checkout errors, last two hours"),
      badge("sev", "SEV-2 · resolved", "good"),
      {
        id: "trend",
        component: "Chart",
        kind: "area",
        title: "Errors and warnings per 5 minutes",
        subtitle: "storefront-api, all regions",
        labels: MINUTES,
        series: [
          { name: "Errors", values: errors },
          { name: "Warnings", values: warnings },
        ],
        marks: [
          { at: 9, label: "Deploy 4.1.3" },
          { at: 17, label: "Rolled back" },
        ],
        height: 230,
      },
      row("pair", ["story", "heat"]),
      card("story", "story_c"),
      col("story_c", ["story_t", "moments"]),
      text("story_t", "### What happened"),
      {
        id: "moments",
        component: "Timeline",
        items: [
          {
            time: "23:38",
            title: "4.1.3 deployed",
            text: "With the change to how totals are read.",
            tone: "info",
          },
          {
            time: "23:40",
            title: "TypeError in checkout",
            text: "Cannot read 'total' of undefined.",
            tone: "bad",
          },
          {
            time: "23:52",
            title: "Alert fired",
            text: "Error rate over 2% for 10 minutes.",
            tone: "warn",
          },
          {
            time: "00:16",
            title: "Rolled back to 4.1.2",
            text: "Errors back under 0.1% within 4 minutes.",
            tone: "good",
          },
        ],
      },
      card("heat", "heat_c"),
      col("heat_c", ["heat_t", "heat_m"]),
      text("heat_t", "### Errors by hour, this week"),
      {
        id: "heat_m",
        component: "Chart",
        kind: "heatmap",
        labels: [
          "0",
          "2",
          "4",
          "6",
          "8",
          "10",
          "12",
          "14",
          "16",
          "18",
          "20",
          "22",
        ],
        rows: [
          { name: "Mon", values: [2, 1, 1, 1, 3, 6, 8, 7, 6, 5, 4, 3] },
          { name: "Tue", values: [2, 1, 1, 2, 4, 7, 9, 8, 7, 6, 4, 3] },
          { name: "Wed", values: [1, 1, 1, 1, 3, 6, 9, 9, 8, 6, 5, 4] },
          { name: "Thu", values: [2, 2, 1, 2, 4, 8, 10, 9, 7, 6, 5, 21] },
          { name: "Fri", values: [26, 3, 2, 2, 3, 6, 8, 7, 6, 5, 4, 3] },
        ],
      },
      {
        id: "endpoints",
        component: "Table",
        columns: [
          { key: "endpoint", label: "Endpoint", kind: "mono" },
          { key: "errors", label: "Errors", kind: "number" },
          { key: "share", label: "Of requests", kind: "bar" },
          { key: "p95", label: "p95", format: "duration" },
          {
            key: "change",
            label: "Errors vs day before",
            kind: "delta",
            format: "percent",
          },
        ],
        rows: [
          {
            endpoint: "POST /checkout/total",
            errors: 1408,
            share: 0.31,
            p95: 812,
            change: 2.41,
          },
          {
            endpoint: "POST /checkout/confirm",
            errors: 377,
            share: 0.09,
            p95: 640,
            change: 0.86,
          },
          {
            endpoint: "GET /cart",
            errors: 23,
            share: 0.004,
            p95: 96,
            change: 0.04,
          },
          {
            endpoint: "POST /webhooks/orders",
            errors: 11,
            share: 0.002,
            p95: 210,
            change: -0.01,
          },
        ],
      },
    ],
    {},
    { size: 5 },
  );
}

// ---- Churn -------------------------------------------------------------------

const WEEKS = [
  "Jul 6",
  "Jul 13",
  "Jul 20",
  "Jul 27",
  "Aug 3",
  "Aug 10",
  "Aug 17",
  "Aug 24",
  "Aug 31",
  "Sep 7",
  "Sep 14",
  "Sep 21",
  "Sep 28",
];

export function retention(id = "churn_q3") {
  const accounts = [
    { account: "Acme Corp", plan: "Team", seats: 140, health: 0.32, mrr: 4200 },
    {
      account: "Bluefin Labs",
      plan: "Pro",
      seats: 38,
      health: 0.41,
      mrr: 1140,
    },
    {
      account: "Cedar Health",
      plan: "Team",
      seats: 96,
      health: 0.47,
      mrr: 2880,
    },
    {
      account: "Delta Freight",
      plan: "Pro",
      seats: 22,
      health: 0.5,
      mrr: 660,
    },
    {
      account: "Evergreen Foods",
      plan: "Basic",
      seats: 9,
      health: 0.52,
      mrr: 81,
    },
    {
      account: "Fjord Media",
      plan: "Pro",
      seats: 17,
      health: 0.55,
      mrr: 510,
    },
    {
      account: "Granite Works",
      plan: "Team",
      seats: 64,
      health: 0.58,
      mrr: 1920,
    },
    {
      account: "Harbor Bank",
      plan: "Pro",
      seats: 31,
      health: 0.6,
      mrr: 930,
    },
    { account: "Ironleaf", plan: "Basic", seats: 6, health: 0.61, mrr: 54 },
    {
      account: "Juniper Retail",
      plan: "Pro",
      seats: 12,
      health: 0.63,
      mrr: 360,
    },
  ];
  return surface(
    id,
    [
      col("root", ["stats", "weekly", "pair", "risk", "sql"]),
      row("stats", ["rate", "lost", "saved"]),
      {
        id: "rate",
        component: "Stat",
        label: "Monthly churn",
        value: 0.024,
        format: "percent",
        delta: -0.6,
        deltaFormat: "points",
        better: "down",
        against: "vs Q2",
        trend: [3.1, 3.0, 2.9, 3.0, 2.8, 2.7, 2.7, 2.6, 2.6, 2.5, 2.5, 2.4],
      },
      {
        id: "lost",
        component: "Stat",
        label: "MRR lost",
        value: 18240,
        format: "currency",
        delta: -0.09,
        better: "down",
        against: "vs Q2",
        trend: [
          22, 21.4, 21, 20.8, 20.1, 19.9, 19.6, 19.2, 18.9, 18.7, 18.4, 18.2,
        ],
      },
      {
        id: "saved",
        component: "Stat",
        label: "Saved by offers",
        value: 31,
        delta: 0.14,
        against: "vs Q2",
        trend: [18, 19, 21, 20, 22, 24, 23, 25, 27, 28, 30, 31],
      },
      {
        id: "weekly",
        component: "Chart",
        kind: "line",
        title: "Cancellations per week, by plan",
        subtitle: "Q3 2026",
        labels: WEEKS,
        series: at("/weekly"),
        height: 210,
      },
      row("pair", ["why", "mix"]),
      {
        id: "why",
        component: "Chart",
        kind: "segments",
        title: "Why they left",
        subtitle: "412 answers to the exit survey",
        labels: [
          "Price",
          "Missing feature",
          "Switched to a rival",
          "Not using it",
          "Other",
        ],
        series: [{ name: "Answers", values: [157, 99, 70, 54, 32] }],
      },
      {
        id: "mix",
        component: "Chart",
        kind: "stacked",
        title: "Cancellations per month",
        labels: ["Jul", "Aug", "Sep"],
        series: [
          { name: "Basic", values: [162, 141, 119] },
          { name: "Pro", values: [44, 41, 38] },
          { name: "Team", values: [9, 7, 6] },
        ],
        height: 180,
      },
      {
        id: "risk",
        component: "Table",
        columns: [
          { key: "account", label: "At risk" },
          {
            key: "plan",
            label: "Plan",
            kind: "badge",
            tones: { Team: "dusk", Pro: "info", Basic: "neutral" },
          },
          { key: "seats", label: "Seats", kind: "number" },
          { key: "health", label: "Health", kind: "bar" },
          { key: "mrr", label: "MRR", format: "currency" },
        ],
        rows: accounts,
        rowKey: "account",
        selected: at("/chosen"),
        action: event(
          "win_back",
          call("formatString", {
            value: "Draft a win-back email for ${/chosen}",
          }),
          {
            account: at("/chosen"),
          },
        ),
        actionLabel: "Win back",
        shown: 5,
      },
      {
        id: "sql",
        component: "Code",
        title: "churn_by_plan.sql",
        language: "sql",
        code: "select plan,\n       date_trunc('week', cancelled_at) as week,\n       count(*) as cancelled\n  from subscriptions\n where cancelled_at >= date '2026-07-01'\n group by 1, 2\n order by 2, 1;",
      },
    ],
    {
      weekly: [
        {
          name: "Basic",
          values: [41, 40, 38, 39, 36, 35, 34, 33, 31, 30, 29, 28, 27],
        },
        {
          name: "Pro",
          values: [12, 11, 12, 10, 11, 9, 10, 9, 10, 9, 10, 9, 9],
        },
        { name: "Team", values: [3, 2, 2, 3, 2, 2, 1, 2, 2, 1, 2, 1, 2] },
      ],
      chosen: "",
    },
    { size: 4 },
  );
}

// The draft of a win-back email, which the agent waits on: winBack draws it,
// and shorter(), revised(), mailed() and unsent() change it where it is.
export const DRAFT =
  "**Subject:** Before you go: 30% off your next three months\n\nHi Jordan,\n\nI saw that Acme used checkout exports a lot less since the August pricing change. If cost is the reason, I can hold your Team plan at **30% off for three months** while we look at your seat count together.\n\nWould 20 minutes on Tuesday work?";
export const SHORT =
  "**Subject:** 30% off your next three months\n\nHi Jordan,\n\nIf cost is why Acme uses exports less since August, I can hold your Team plan at **30% off for three months**.\n\n20 minutes on Tuesday?";

export function winBack(id, account = "Acme Corp") {
  return surface(
    id,
    [
      card("root", "body"),
      col("body", ["head", "kv", "mail", "acts"]),
      row("head", ["title", "tone"], {
        align: "center",
        justify: "spaceBetween",
      }),
      text("title", `# Win-back email for ${account}`),
      { id: "tone", component: "Badge", text: at("/state"), tone: at("/tone") },
      {
        id: "kv",
        component: "KeyValue",
        columns: 3,
        items: [
          { label: "To", value: "Jordan Reyes, Head of Ops" },
          { label: "Offer", value: "3 months at 30% off" },
          { label: "Seats at risk", value: "140" },
        ],
      },
      text("mail", at("/mail")),
      row("acts", ["send", "edit", "drop"]),
      ...button(
        "send",
        "Send it from my address",
        event("send_email", `Send the win-back email to ${account}`),
        "primary",
      ),
      ...button(
        "edit",
        "Make it shorter",
        event("shorter", "Make the email shorter"),
      ),
      ...button(
        "drop",
        "Don't send",
        event("dont_send", "Don't send it"),
        "borderless",
      ),
    ],
    { mail: DRAFT, state: "Draft", tone: "dusk" },
  );
}

export const revised = (id, mail) => [update(id, "/mail", mail)];

// done replaces the buttons of the draft with what became of it.
function done(id, state, tone, notice) {
  return [
    update(id, "/state", state),
    update(id, "/tone", tone),
    {
      version: VERSION,
      updateComponents: {
        surfaceId: id,
        components: [{ id: "acts", component: "Notice", ...notice }],
      },
    },
  ];
}

export const mailed = (id, account) =>
  done(id, "Sent", "good", {
    tone: "good",
    title: `Sent to ${account}`,
    text: "From your address, with the offer code **STAY30**. I will tell you when Jordan answers.",
  });

export const unsent = (id) =>
  done(id, "Not sent", "neutral", {
    tone: "info",
    text: "Not sent. The draft stays here.",
  });

// ---- A showcase of what can be drawn ---------------------------------------------

export function gallery(id = "gallery") {
  return surface(
    id,
    [
      col("root", ["intro", "tabs"]),
      text(
        "intro",
        "# What I can draw here\nEverything below is A2UI: the components of the console's catalog and the basic catalog, bound to data that I can change while you look.",
      ),
      {
        id: "tabs",
        component: "Tabs",
        tabs: [
          { title: "Figures", child: "figs" },
          { title: "Charts", child: "charts" },
          { title: "Inputs", child: "inputs" },
          { title: "Content", child: "content" },
        ],
      },
      row("figs", ["f1", "f2", "f3", "f4"]),
      {
        id: "f1",
        component: "Stat",
        label: "Requests",
        value: 128400,
        delta: 0.08,
        against: "vs last week",
        trend: [9, 10, 10, 11, 10, 12, 12, 13, 12, 13, 14, 14],
      },
      {
        id: "f2",
        component: "Stat",
        label: "p99",
        value: 412,
        unit: " ms",
        delta: -0.05,
        better: "down",
        against: "vs last week",
        trend: [460, 452, 450, 448, 441, 437, 430, 428, 425, 420, 415, 412],
      },
      {
        id: "f3",
        component: "Stat",
        label: "Spend",
        value: 2318,
        format: "currency",
        delta: 0.02,
        better: "down",
        against: "vs budget",
        trend: [1, 2, 2, 3, 3, 4, 4, 5, 6, 6, 7, 8],
      },
      {
        id: "f4",
        component: "Stat",
        label: "Uptime",
        value: 0.9996,
        format: "percent",
        decimals: 2,
        caption: "30 days",
      },
      col("charts", ["c1", "c2"]),
      {
        id: "c1",
        component: "Chart",
        kind: "bar",
        title: "Deploys per day",
        labels: ["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"],
        series: [
          { name: "Storefront", values: [6, 9, 7, 11, 5, 1, 0] },
          { name: "Payments", values: [2, 3, 4, 2, 3, 0, 0] },
        ],
        height: 190,
      },
      {
        id: "c2",
        component: "Chart",
        kind: "segments",
        title: "Where the time of a turn goes",
        labels: ["Model", "Tools", "Waiting for people", "Start"],
        series: [{ name: "Seconds", values: [41, 23, 12, 4] }],
        unit: " s",
      },
      card("inputs", "in_c"),
      col("in_c", ["in1", "in2", "in3", "in4"]),
      {
        id: "in1",
        component: "TextField",
        label: "Name",
        value: at("/name"),
        placeholder: "release-helper",
      },
      {
        id: "in2",
        component: "ChoicePicker",
        label: "Tone",
        displayStyle: "chips",
        options: [
          { label: "Brief", value: "brief" },
          { label: "Friendly", value: "friendly" },
          { label: "Formal", value: "formal" },
        ],
        value: at("/tone"),
      },
      {
        id: "in3",
        component: "Slider",
        label: "Creativity",
        min: 0,
        max: 10,
        value: at("/heat"),
      },
      {
        id: "in4",
        component: "CheckBox",
        label: "Ask before running commands",
        value: at("/asks"),
      },
      col("content", ["note", "code", "list"]),
      {
        id: "note",
        component: "Notice",
        tone: "good",
        title: "Bound to data",
        text: "The fields on the Inputs tab write to the data of this surface, and the agent reads it when you press a button.",
      },
      {
        id: "code",
        component: "Code",
        title: "surface.jsonl",
        language: "json",
        code: '{"version":"1.0","updateDataModel":{"surfaceId":"gallery","path":"/heat","value":7}}',
      },
      {
        id: "list",
        component: "List",
        direction: "horizontal",
        children: { componentId: "tile", path: "/tiles" },
      },
      card("tile", "tile_c"),
      col("tile_c", ["tile_t", "tile_v"]),
      caption("tile_t", at("name")),
      text("tile_v", at("value")),
    ],
    {
      name: "",
      tone: ["friendly"],
      heat: 4,
      asks: true,
      tiles: [
        { name: "Sessions today", value: "**184**" },
        { name: "Turns", value: "**1,942**" },
        { name: "Approvals", value: "**63**" },
        { name: "Sandboxes awake", value: "**12**" },
      ],
    },
    { size: 6 },
  );
}

// ---- A form that the basic catalog alone draws ---------------------------------

const BUCKET = [
  required("/form/bucket", "Name a bucket"),
  {
    condition: call("regex", {
      value: at("/form/bucket"),
      pattern: "^s3://[a-z0-9.-]+(/.*)?$",
    }),
    message: "Write it as s3://bucket/path",
  },
];

export function exportForm(id = "export") {
  return surface(
    id,
    [
      card("root", "form"),
      col("form", ["title", "what", "when", "pair", "where", "acts"]),
      text(
        "title",
        "# Nightly export\nI need a few things before I set it up.",
      ),
      {
        id: "what",
        component: "ChoicePicker",
        label: "Tables",
        variant: "multipleSelection",
        options: [
          { label: "analytics.orders", value: "orders" },
          { label: "analytics.order_lines", value: "order_lines" },
          { label: "analytics.sessions", value: "sessions" },
        ],
        value: at("/form/tables"),
      },
      {
        id: "when",
        component: "DateTimeInput",
        label: "Run every night at",
        enableDate: false,
        enableTime: true,
        value: at("/form/time"),
      },
      row("pair", ["format", "keep"]),
      {
        id: "format",
        component: "ChoicePicker",
        label: "Format",
        options: [
          { label: "Parquet", value: "parquet" },
          { label: "CSV", value: "csv" },
        ],
        value: at("/form/format"),
        weight: 1,
      },
      {
        id: "keep",
        component: "Slider",
        label: "Keep, days",
        min: 1,
        max: 90,
        value: at("/form/keep"),
        weight: 1,
      },
      {
        id: "where",
        component: "TextField",
        label: "Bucket",
        value: at("/form/bucket"),
        placeholder: "s3://",
        "@checks": BUCKET,
      },
      row("acts", ["go"]),
      ...button(
        "go",
        "Set it up",
        event(
          "set_up_export",
          call("formatString", {
            value: "Export to ${/form/bucket} every night at ${/form/time}",
          }),
          {
            tables: at("/form/tables"),
            time: at("/form/time"),
            format: at("/form/format"),
            keep: at("/form/keep"),
            bucket: at("/form/bucket"),
          },
        ),
        "primary",
        { "@checks": BUCKET },
      ),
    ],
    {
      form: {
        tables: ["orders", "order_lines"],
        time: "02:00",
        format: ["parquet"],
        keep: 30,
        bucket: "",
      },
    },
    { catalog: BASIC, size: 5 },
  );
}

export function exportPlan(id, values = {}) {
  const tables = [].concat(values.tables ?? ["orders"]);
  return surface(
    id,
    [
      card("root", "body"),
      col("body", ["title", "kv", "first"]),
      text("title", "# Export is set up"),
      {
        id: "kv",
        component: "KeyValue",
        columns: 2,
        items: [
          {
            label: "Tables",
            value: tables.map((name) => "analytics." + name).join(", "),
            mono: true,
          },
          { label: "Every night at", value: String(values.time ?? "02:00") },
          { label: "To", value: String(values.bucket ?? ""), mono: true },
          { label: "Kept for", value: `${values.keep ?? 30} days` },
        ],
      },
      {
        id: "first",
        component: "Progress",
        label: "First run, now",
        value: at("/done"),
        caption: at("/what"),
      },
    ],
    { done: 0, what: "Starting" },
  );
}

// ---- A dashboard drawn for a question ---------------------------------------------

const DAYS = ["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"];
export const FUNNEL = {
  now: [3.1, 3.3, 3.2, 3.6, 3.9, 4.4, 4.1],
  before: [2.9, 3.0, 3.1, 3.0, 3.4, 3.8, 3.6],
};

// funnel draws the checkout of the week. Its line of this week fills in as
// the agent reads the days: begun says how many it has at first.
export function funnel(id, begun = 1) {
  return surface(
    id,
    [
      col("root", ["head", "stats", "days", "drop"]),
      row("head", ["title", "live"], {
        align: "center",
        justify: "spaceBetween",
      }),
      text("title", "# Checkout this week"),
      { id: "live", component: "Badge", text: at("/state"), tone: at("/tone") },
      row("stats", ["visits", "carts", "conv", "rev"]),
      {
        id: "visits",
        component: "Stat",
        label: "Sessions",
        value: 182400,
        delta: 0.06,
        against: "vs last week",
        trend: [21, 22, 24, 23, 25, 27, 26, 28, 27, 29, 30, 31],
      },
      {
        id: "carts",
        component: "Stat",
        label: "Added to cart",
        value: 0.214,
        format: "percent",
        delta: 0.9,
        deltaFormat: "points",
        against: "vs last week",
        trend: [
          19, 19.4, 19.8, 20, 20.3, 20.1, 20.6, 20.8, 21, 21.1, 21.3, 21.4,
        ],
      },
      {
        id: "conv",
        component: "Stat",
        label: "Converted",
        value: at("/conversion"),
        format: "percent",
        delta: at("/lift"),
        deltaFormat: "points",
        against: "vs last week",
        trend: at("/now"),
      },
      {
        id: "rev",
        component: "Stat",
        label: "Revenue",
        value: 412800,
        format: "currency",
        delta: 0.11,
        against: "vs last week",
        trend: [30, 31, 33, 32, 35, 36, 38, 37, 39, 40, 41, 41.3],
      },
      {
        id: "days",
        component: "Chart",
        kind: "line",
        title: "Conversion by day",
        subtitle: "Sessions that ended in an order, %",
        labels: DAYS,
        series: at("/series"),
        unit: "%",
        fit: true,
        height: 200,
      },
      {
        id: "drop",
        component: "Chart",
        kind: "hbar",
        title: "Where carts are left",
        labels: [
          "Shipping costs shown",
          "Account required",
          "Payment failed",
          "Coupon rejected",
          "Slow page",
        ],
        series: [{ name: "Carts", values: [4210, 2930, 1310, 960, 540] }],
      },
    ],
    funnelData(begun, "Reading the week", "info"),
    { size: 4 },
  );
}

export function funnelData(days, state = "Up to date", tone = "good") {
  const now = FUNNEL.now.slice(0, days);
  const last = now.at(-1);
  return {
    state,
    tone,
    conversion: last / 100,
    lift: Number((last - FUNNEL.before[days - 1]).toFixed(1)),
    now,
    series: [
      { name: "This week", values: now },
      { name: "Last week", values: FUNNEL.before },
    ],
  };
}

export function releaseNotes(id) {
  return surface(id, [
    card("root", "body"),
    col("body", ["head", "notes", "acts"]),
    row("head", ["title", "ver"], { align: "center", justify: "spaceBetween" }),
    text("title", "# Release notes"),
    badge("ver", "4.2.0", "info"),
    {
      id: "notes",
      component: "Code",
      title: "CHANGELOG.md",
      language: "markdown",
      code: "## 4.2.0\n\n### Added\n- Webhooks retry five times with backoff and jitter (#211).\n\n### Changed\n- Prices are rounded per line, so stacked coupons no longer lose a cent (#207, #482).\n- Checkout sessions expire after 45 minutes instead of 30 (#203).\n\n### Removed\n- The v1 cart endpoints (#199).",
    },
    row("acts", ["pr", "post"]),
    ...button(
      "pr",
      "Open a pull request",
      event("open_pr", "Open a pull request with the release notes"),
      "primary",
    ),
    ...button(
      "post",
      "Post to #releases",
      event("post_notes", "Post the release notes to #releases"),
    ),
  ]);
}
