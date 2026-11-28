// Writes the skill aviary-a2ui, which teaches agents to draw surfaces with
// show, as JSON: the text of each of its files by its path. What it says of
// A2UI is what the A2UI agent SDK writes from the catalog of agents, and what
// it says of show is aviary.md. The runner fills in its limits.
//
//   node skill.js <catalog documents> <out>
import { readFileSync, writeFileSync } from "node:fs";
import {
  Catalog,
  ComponentPruningTransformer,
  ExpressFormat,
  ExpressPromptGenerator,
  FunctionPruningTransformer,
  Skill,
  SkillGenerator,
} from "@a2ui/agent";

const [documents, out] = process.argv.slice(2);
const catalog = Catalog.fromJson(
  JSON.parse(readFileSync(documents, "utf8"))[0],
);

// The signatures of the components and the functions of a catalog, as the
// SDK writes them for A2UI Express, and its instructions.
const COMPONENTS = "## Positional Component Signatures";
const FUNCTIONS = "\n\n## Positional Function Signatures";
const INSTRUCTIONS = "## Catalog Instructions\n\n";
// written returns them for the components and the functions named, or all
// of either if it names none.
const written = (components, functions) => {
  let pruned = catalog;
  if (components)
    pruned = new ComponentPruningTransformer(components).transform(pruned);
  if (functions)
    pruned = new FunctionPruningTransformer(functions).transform(pruned);
  return new ExpressPromptGenerator([pruned]).generateCatalogInstructions(
    pruned,
  );
};

// The components that most surfaces use, whose signatures SKILL.md has.
const COMMON = ["Column", "Row", "Card", "Text", "Button", "TextField"];

const names = [...catalog.components.keys()].sort();
const files = {};
for (const name of names) {
  const text = written([name], []);
  files[`components/${name}.md`] =
    text.slice(0, text.indexOf(FUNCTIONS)).trim() + "\n";
}
const functions = written([]);
files["functions.md"] = functions
  .slice(functions.indexOf(FUNCTIONS))
  .split(`\n\n${INSTRUCTIONS}`)[0]
  .trim();
files["functions.md"] += "\n";
const instructions = written([], []);
files["guide.md"] =
  instructions
    .slice(instructions.indexOf(INSTRUCTIONS) + INSTRUCTIONS.length)
    .trim() + "\n";

const core = new SkillGenerator(
  new ExpressFormat([catalog]),
).generateCoreSkill().content;
const common = written(COMMON, []);
const aviary = readFileSync(new URL("aviary.md", import.meta.url), "utf8")
  .replace("{common}", COMMON.join(", "))
  .replace(
    "{components}",
    names.filter((name) => !COMMON.includes(name)).join(", "),
  );
files["SKILL.md"] = new Skill({
  name: "aviary-a2ui",
  description:
    "Draw charts, tables, figures and forms in the conversation with show, the tool of the MCP server aviary, in A2UI Express. Read it before you call show.",
  content: `${aviary.trim()}\n\n${core.trim()}\n\n${common.slice(0, common.indexOf(FUNCTIONS)).trim()}\n`,
}).toMarkdown();

for (const [path, text] of Object.entries(files)) {
  if (
    !text.trim() ||
    (path.startsWith("components/") && !text.includes(COMPONENTS))
  ) {
    throw new Error(`the SDK wrote nothing for ${path}`);
  }
}
writeFileSync(out, JSON.stringify(files, null, 2) + "\n");
