---
title: Projects and members
description: What a project holds, who its members are and what their roles allow.
---

A project holds a team's model providers, MCP servers, secret stores and
agents, and the members who may use them. Administrators create projects:
in the web UI with **New project**, which asks for a slug and, optionally, a
name.

A project's slug is 1 to 63 lowercase letters, digits and hyphens. It
begins with a letter, does not end with a hyphen, is unique in the
installation and cannot be changed. The name is only for display.

## Permissions

A role is a named set of permissions, the same in every project.
Administrators create projects, manage their members and change the
permissions of the roles. Everything else needs a permission in the
project:

| Permission | Allows |
| --- | --- |
| `project.view` | Viewing the project and its members, agents, model providers, MCP servers and secret stores, without their secrets. Every member has it. |
| `agents.manage` | Creating and changing agents in the project, and listing the models of its providers. Deleting an agent also needs `sessions.control_all`, since it ends every member's sessions. |
| `connections.manage` | Registering and replacing the project's model providers, MCP servers and secret stores, deleting its MCP servers, refreshing their tools, and listing the models of an endpoint or the tools of a server before it is registered. |
| `sessions.run` | Creating sessions and, in one's own sessions, reading the conversation and the workspace, sending messages, uploading files, turning MCP servers on or off, stopping the turns that one sent and answering their approval requests and surfaces, changing the title and ending the session. |
| `sessions.view_all` | Reading other members' sessions. |
| `sessions.control_all` | Stopping other members' turns, answering their approval requests and surfaces, and changing the titles of their sessions and ending them. Includes `sessions.view_all`. |

## Members

A member is a user, by username, or a group of the identity provider, which
includes everyone that the provider puts in it. A member has either a role
or its own set of permissions, shown as `"role": "custom"` with the
permissions. A member with a role gets whatever the role allows at the
time. A member with its own permissions keeps them as they were given.

A username can be made a member before any user has it: the first user who
then sends a request with that username becomes the member. From then on
the membership belongs to that user, not to the username: if the provider
later gives the username to someone else, the member is still the original
user, and the other person is not a member.

In the web UI, **Members** lists the project's members with what each may
do, and an administrator adds a person or a group there.

![The members of a project](../../../assets/screens/members.png)

## Sessions of other members

A session belongs to the caller who created it. Apart from administrators,
only that caller can send it messages, upload files to it and turn its MCP
servers on or off. Reading other members' sessions needs
`sessions.view_all`; stopping their turns, answering their requests,
changing their titles and ending them needs `sessions.control_all`.

## Roles

There are exactly five roles. An administrator can change a role's
permissions in **Roles** under **Administration** in the web UI, or with
`PUT /v1/roles/{name}`, and the change applies to everyone with the role
from then on. The defaults are:

| Role | Permissions |
| --- | --- |
| `owner` | All of them. |
| `editor` | `project.view`, `agents.manage`, `connections.manage`, `sessions.run` |
| `user` | `project.view`, `sessions.run` |
| `viewer` | `project.view` |
| `auditor` | `project.view`, `sessions.view_all` |
