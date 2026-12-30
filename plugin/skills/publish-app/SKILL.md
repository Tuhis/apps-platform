---
name: publish-app
description: Build a small web app and publish it for friends on ioio-vibe, or change, roll back, debug or delete one that is there. Use when the person wants to publish, deploy, host or share an app they made here, or asks about one of their published apps.
---

# Publish an app on ioio-vibe

The tools come from the MCP server `ioio-vibe`. Its instructions say how to
publish and what an app must do. Follow them: they are newer than anything you
remember about it.

If the tools aren't there, or say that the login is missing, ask the person to
type `/mcp`, choose `ioio-vibe` and sign in. Only people with an invitation can.
Don't look for another way to publish.

## A new app

Start from a template, unless the person already has code or asks for something
else. Copy the folder, dotfiles included, to where the app should live, and
change it there:

| Folder in `${CLAUDE_PLUGIN_ROOT}/templates` | For |
|---|---|
| `static` | Pages without a server: games, calculators, anything that needs no shared data |
| `node` | An app with data that its users share. Express and SQLite |
| `python` | The same with Flask |

The `node` and `python` templates show how to read who is calling, and how to
keep data in `/data`. Replace their notes example, don't build beside it.

## An app that already exists

Keep its language and framework. Compare it with what the server's instructions
ask of an app, and fix what differs before you deploy. What usually does: no
Dockerfile, a server that listens on localhost or another port, data written
outside `/data`, its own login, and secrets in the source.

## Before you deploy

If Docker is available, build the image and run it once the way the server will:

```bash
docker build -t try-app . && docker run --rm --read-only --tmpfs /tmp \
  --mount type=tmpfs,dst=/data --cap-drop ALL -e PORT=8080 -p 127.0.0.1:8080:8080 try-app
```

`X-Apps-User-Id` and `X-Apps-User` are only there once it is published, so send
them yourself when you try it. This `/data` is empty at every start. Without Docker, deploy: a failed
deployment changes nothing and returns the output.
