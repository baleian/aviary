---
title: Files
description: The requests that upload a file for a message to name, and read it back.
---

A message gives an agent a small file in a part of its own, with its bytes
in `raw`. A client uploads a larger file first, and the message names it by
the URL that the upload returns. The object storage keeps uploaded files.

| Request | Does |
| --- | --- |
| `POST /v1/agents/{agent}/files` | Keeps the request's body as a file for a message to the agent to name, and returns the file with `201 Created`. The query parameter `name` is the file's name, and the `Content-Type` header its media type. |
| `GET /v1/files/{file}` | Sends the file as a download, or the part that a `Range` header names. |

```json
{
  "id": "0193a8b0-6a7c-7d11-8e2f-3b4c5d6e7f80",
  "url": "https://aviary.example.com/v1/files/0193a8b0-6a7c-7d11-8e2f-3b4c5d6e7f80",
  "name": "sales.xlsx",
  "media_type": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
  "size": 182044,
  "created_at": "2026-12-01T09:00:01Z"
}
```

An upload gives its length, or is refused with `411 length_required`, and
is at most `limits.maxFileBytes`, or is refused with
`413 file_too_large`. Who may send the agent a message uploads a file for
it.

## In a message

A part names a file by its `url`, or by the URL's path alone. The first
message that names a file takes it for its session: a message of another
session that names it, or one that names a file that another person
uploaded, is refused with `InvalidParamsError` (`file_not_found`). Before
the turn, the file is written into the sandbox, below
`/home/.attachments/<the turn's seq>/`, and the harness gets a resource link
to it, without its type. The task's history names the file by its full URL.

A file that no message names is deleted after `limits.unnamedFileSeconds`,
a day by default. A file that a message named stays as long as its session's
record.

## Reading a file

Who may read the session that named the file reads it, and before a
message names it, who uploaded it. The response is always a download, with
`Content-Disposition: attachment`, and the browser does not render it at the
API's address: a page that shows a picture or a PDF reads it and shows it
itself. A `Range` header that the file has no bytes in is refused with
`416 invalid_range`.
