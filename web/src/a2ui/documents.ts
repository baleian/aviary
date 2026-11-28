import { basicCatalog } from "@a2ui/web_core/catalogs/basic/v1";
import { AGENT, AGENT_CATALOGS, BASIC_ID } from "./catalogs.ts";

// What the catalog of agents tells them of the components that show data,
// after what the basic catalog of A2UI tells of its own. Its examples are
// A2UI messages, which a prompt may show in another form.
const DATA = `## Showing data

Show data with the components that are made for it rather than in text: Stat for a figure and how it changed, Chart for values along labels, Table for records, KeyValue for the details of one record, Timeline for what happened and when, Progress for how far something has come, Code for code, and Notice for a note that stands out. Their descriptions give the shapes of their values.

Put the values in the data model and bind the components to them, so that a later updateDataModel changes what they show. Lay out a dashboard as a Column: its figures in a Row, then its charts, then its tables.

Example 3: A dashboard of figures, a chart and a table
\`\`\`json
[
  {
    "version": "1.0",
    "createSurface": {
      "surfaceId": "main",
      "catalogId": "${AGENT}",
      "components": [
        {"id": "root", "component": "Column", "children": ["figures", "signups", "plans"]},
        {"id": "figures", "component": "Row", "children": ["revenue", "trials"]},
        {
          "id": "revenue",
          "component": "Stat",
          "label": "Monthly revenue",
          "value": {"@path": "/revenue"},
          "format": "currency",
          "delta": 0.08,
          "against": "vs last month",
          "trend": {"@path": "/trend"}
        },
        {"id": "trials", "component": "Stat", "label": "Trials", "value": 412, "delta": -0.05, "better": "up"},
        {
          "id": "signups",
          "component": "Chart",
          "kind": "line",
          "title": "Sign-ups by week",
          "labels": {"@path": "/weeks"},
          "series": {"@path": "/signups"}
        },
        {
          "id": "plans",
          "component": "Table",
          "columns": [
            {"key": "plan", "label": "Plan"},
            {"key": "accounts", "label": "Accounts", "kind": "number"},
            {"key": "churn", "label": "Churn", "kind": "number", "format": "percent"}
          ],
          "rows": {"@path": "/plans"}
        }
      ],
      "dataModel": {
        "revenue": 48200,
        "trend": [41000, 43500, 44800, 48200],
        "weeks": ["W1", "W2", "W3", "W4"],
        "signups": [
          {"name": "Self-serve", "values": [120, 132, 128, 151]},
          {"name": "Sales", "values": [18, 22, 19, 25]}
        ],
        "plans": [
          {"plan": "Team", "accounts": 312, "churn": 0.021},
          {"plan": "Business", "accounts": 88, "churn": 0.009}
        ]
      }
    }
  }
]
\`\`\``;

// documents returns the catalogs that agents draw with as A2UI catalog
// documents. That of agents has the instructions of the basic catalog, with
// whose components agents draw too, and those of the components that show
// data. The console itself draws without them.
export function documents() {
  const instructions = `${(basicCatalog.instructions ?? "").replaceAll(BASIC_ID, AGENT)}\n\n${DATA}`;
  return AGENT_CATALOGS.map((catalog) =>
    (catalog.id === AGENT
      ? catalog.copyWith({ instructions })
      : catalog
    ).toJson(),
  );
}
