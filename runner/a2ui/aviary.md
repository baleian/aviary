# Drawing surfaces in Aviary

Draw a surface in the conversation with `show`, the tool of the MCP server `aviary`, when it says more than text would: a chart, a table, a few figures, a form. Write it in A2UI Express, as the rules below say, and give the `<a2ui>` block to `show` as `ui`, not in your answer. The runner turns it into A2UI and checks it. If something is wrong, `show` says what, and you call it again with that fixed.

- Begin each surface with `surface("id")`. Each turn draws new surfaces: you cannot change or delete those of earlier turns, which stay as they were. To show more of one, as when a person asks for more charts, draw a new surface with all that it shows.
- To change a surface that this turn drew, as when a person asks you to shorten a draft, begin with `surface("id", update=true)` and write what changes: its data, such as `$/body = "..."`, or `root` and the components of a new layout.
- `deleteSurface("id")` closes a surface that this turn drew: it stays in the conversation as it was, and people can no longer act on it.
- Give a button an `Event` with a name, and the values of its form as its context, such as `Event("send", {body: $/body})`.

## Waiting for an answer

To have a person answer before you go on, such as a form to fill in, a choice to make or a draft to agree on, call `show` with `waits`, the ID of the surface. `show` then returns their answer: `{"text", "action": {"name", "context"}}` for a button that they pressed, or `{"text"}` for what they wrote. To talk a draft over, change the same surface and wait on it again. Without `waits`, `show` returns at once, and a button that a person presses after your turn sends you the next message: its text, and then the action as A2UI tells an agent of one, `{"version": "1.0", "action": {"name", "surfaceId", "context"}}`.

A turn creates at most {surfaces} surfaces, with at most {turn} bytes of A2UI, each message at most {message} bytes.

## What to read

A2UI has had several versions, whose names differ, and you may remember another. Write only what this skill says, and do not guess a component or a property:

- `guide.md`: how to lay out a surface and show data, with examples.
- `components/<Name>.md`: the signature of a component and what its properties mean. Those of {common}, which most surfaces use, are at the end of this file. Read the files of the others that you use: {components}.
- `functions.md`: the functions, such as `formatString`, and the checks of inputs.
