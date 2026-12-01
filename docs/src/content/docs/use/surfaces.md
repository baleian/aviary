---
title: Surfaces
description: What an agent draws in the conversation, such as charts, tables and forms, and how you answer on them.
---

An agent can draw a surface in the conversation where a picture or a form
says more than text: a chart, a table, a few figures, a timeline or a form.
It draws with `show`, a tool that the runner gives the harness, in
[A2UI](https://a2ui.org), a format in which an agent describes an interface
as data, and the web UI renders the surface. An agent has `show` only in a
turn whose message came from a client that shows surfaces, as the web UI
does. A client that sends its messages over A2A says in each message
whether it shows them (see [A2A](../reference/api/a2a.md#surfaces)), and
the agent answers one that does not in text.

![An email draft that waits for an answer](../../../assets/screens/surface.png)

## What an agent can draw

- **A2UI's basic components**: text, images, icons, video, audio, rows,
  columns, lists, cards, tabs, dividers, dialogs, buttons, text fields,
  check boxes, choices, sliders, and date and time inputs.
- **Components that show data**: figures with their trends, charts (line,
  area, bar, stacked, segment and heatmap), tables, progress, timelines,
  key-value lists, code, notices and badges.

An agent cannot draw parts of the web UI itself, such as an approval
request or a person's message, so nothing it draws can pass for one. The
runner checks every message against the components and refuses a call
with one that does not fit, drawing none of it: the agent is told what is
wrong and can draw it again. A
refused call shows among the agent's steps, with what was wrong. A turn
creates at most 32 surfaces, with at most 2 MiB of messages, each at most
256 KiB. A surface belongs to the turn that draws it: a later turn draws a
new surface instead of changing it, so the conversation keeps each one as
it was. An agent may close a surface of its turn, which then stays as it is
and accepts no more input.

## A surface that waits for you

An agent may wait on a surface until you answer it: a form to fill in, a
choice to make, a draft to approve. The session then needs your input, and
the surface has a border while it waits. You answer with one of its
buttons, or in words in the box at its foot, and the surface keeps what you
changed on it either way. The agent gets your answer and continues in the
same turn. It may change the surface and wait on it again, as when you ask
it to shorten a draft, until you send the draft or stop. Meanwhile the
message box sends nothing, as while the agent works: to talk about
something else, answer the surface or stop the turn first.

What the agent does after an answer stays with the surface. While it works,
the surface says so. Once the turn has ended, a line under the surface
counts your answers, and expands to show them with what the agent did.

- **The first answer counts.** Anyone who answers after it is told that the
  surface already has an answer.
- **The sandbox sleeps meanwhile.** Soon after the agent starts to wait,
  the session's sandbox goes to sleep (see
  [Sessions and storage](../operate/storage.md#the-life-of-a-sandbox)), and
  your answer wakes it where it left off. Time spent waiting does not count
  toward `runtime.maxTurnSeconds`.
- **Stop turn** ends the turn, and the wait with it.
- A surface that waited accepts no answers once its turn has ended.

## Buttons after a turn

A surface that the agent did not wait on, such as a dashboard, keeps its
buttons once its turn has ended. A button sends the next message: the
button's text, and its action with the data that the action carries, such
as a form's values, which the agent takes as a new request. A button in a
table row says which row it is in. The surface keeps what you chose or
wrote on it.

## In the API

A client draws surfaces from a turn's events, `surface.update`,
`surface.waiting`, `surface.answered` and `surface.cancelled`, and from the
`surface` and `answer` items of a turn's record: see
[Events](../reference/api/events.md) and
[Turn records](../reference/api/turns.md#turn-records). It answers on a
surface with
[`POST /v1/turns/{id}/surfaces/{surface}/answer`](../reference/api/turns.md#answer-on-a-surface),
and sends a button's action with a
[message](../reference/api/sessions.md#send-a-message).
