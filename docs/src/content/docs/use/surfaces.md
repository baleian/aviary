---
title: Surfaces
description: What an agent draws in the conversation, such as charts, tables and forms, and how you answer on them.
---

An agent can draw a surface in the conversation where a picture or a form
says more than text: a chart, a table, a few figures, a timeline or a form.
It draws with `show`, a tool that the runner gives every harness, in
[A2UI](https://a2ui.org), a format in which an agent describes an interface
as data, and the web UI draws the surface.

![An email draft that waits for an answer](../../../assets/screens/surface.png)

## What an agent can draw

- **The basic components of A2UI**: text, images, icons, rows, columns,
  lists, cards, tabs, buttons, text fields, check boxes, choices, sliders,
  dates and times.
- **Components that show data**: figures with their trends, charts (lines,
  areas, bars, stacks, segments and heatmaps), tables, progress, timelines,
  lists of keys and values, code and notices.

An agent cannot draw the parts of the console itself, such as a request for
approval or the message of a person, so nothing that it draws passes for
one. The runner checks every message against the components and refuses one
that does not fit: the agent is told what is wrong, and draws it again. A
call that was refused shows among the agent's steps, with what was wrong. A
turn creates at most 32 surfaces, with at most 2 MiB of messages, each at
most 256 KiB. A surface belongs to the turn that draws it: a later turn
draws a new surface rather than change it, so the conversation keeps each
one as it was. An agent may close a surface of its turn, which then stays as
it was and takes nothing more.

## A surface that waits for you

An agent may wait on a surface until you answer there: a form to fill in, a
choice to make, a draft to agree on. The session then needs your input, and
the surface has a border while it waits. You answer with one of its buttons,
or in words, in the box at its foot, and the surface keeps what you changed
on it either way. The agent gets your answer and goes on in the same turn.
It may change the surface and wait on it again, as when you ask it to
shorten a draft, until you send the draft or stop. The message box sends
nothing meanwhile, as while the agent works: to talk of something else,
answer the surface or stop the turn first.

What the agent does after an answer stays with the surface. While it works,
the surface says so. Once the turn has ended, a line under the surface
counts your answers, and opens to show them with what the agent did.

- **The first answer counts.** Someone who answers after it is told that the
  surface has an answer already.
- **The sandbox sleeps meanwhile.** Ten seconds after the agent begins to
  wait, the session's sandbox goes to sleep, and your answer wakes it where
  it was. The time spent waiting does not count toward
  `runtime.maxTurnSeconds`.
- **Stop** ends the turn, and the wait with it.
- A surface that waited takes no answers once its turn has ended.

## Buttons after a turn

A surface that the agent did not wait on, such as a dashboard, keeps its
buttons once its turn has ended. A button sends the next message: the text
of the button, and its action with what the action carries, such as the
values of a form, which the agent takes up as a new request. The button of
a row of a table tells which row it is on. The surface keeps what you chose
or wrote on it.

## In the API

A client draws surfaces from the events of a turn, `surface.update`,
`surface.waiting`, `surface.answered` and `surface.cancelled`, and from the
`surface` and `answer` items of the record of a turn: see
[Events](../reference/api/events.md) and
[Turn records](../reference/api/turns.md#turn-records). It answers on a
surface with
[`POST /v1/turns/{id}/surfaces/{surface}/answer`](../reference/api/turns.md#answer-on-a-surface),
and sends the action of a button with a
[message](../reference/api/sessions.md#send-a-message).
