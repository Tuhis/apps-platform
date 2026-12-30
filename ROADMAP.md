# Roadmap

What gets built next, in what order, why, and how far each item is. It is the
only place that tracks status.

**How this document is used.** An item gets a row in the table and a short
section below, in the shape shown there. When it is picked up, it gets a design
doc, `docs/NN-short-slug.md` with the item's own number, and the row links to
it. The rest goes in that doc: [`docs/README.md`](docs/README.md) says what one
contains. The order is a proposal, but change it on purpose.

**This file is public.** A weakness that isn't fixed yet doesn't go here: report
it as [`SECURITY.md`](SECURITY.md) says. Work on the private side (manifests,
network, login) is planned in the private repo. Mention it here only as "needs a
change on the private side".

| # | Item | Status |
|---|---|---|
| R0 | The first version: the VM, the worker, the publisher, the canary and the plugin | ✅ done 2026-12-30. Described in [`README.md`](README.md); designed before `docs/` existed, in the private repo |
| R1 | [Roles: viewer and creator](#r1--roles-viewer-and-creator) | 🔧 designed 2026-12-30: [`docs/01-roles.md`](docs/01-roles.md). Its questions for the owner are open |
| R2 | [Who can open an app](#r2--who-can-open-an-app) | 💡 proposed 2026-12-30 |
| R3 | [Creators invite viewers](#r3--creators-invite-viewers) | 💡 proposed 2026-12-30 |
| R4 | [A new console](#r4--a-new-console) | 💡 proposed 2026-12-30 |
| R5 | [The console for viewers](#r5--the-console-for-viewers) | 💡 proposed 2026-12-30 |
| R6 | [Agents send feedback](#r6--agents-send-feedback) | 🔧 designed 2026-12-30 in [docs/06](docs/06-agent-feedback.md), not started |
| R7 | [Resource limits that isolate apps](#r7--resource-limits-that-isolate-apps) | 💡 proposed 2026-12-30 |
| R8 | [Explore lightweight VMs](#r8--explore-lightweight-vms) | 💡 proposed 2026-12-30 |

Statuses: 💡 proposed, 🔧 designed or being built (say which, and what is open),
✅ done, ❌ dropped (say why). Give the date with each. Done and dropped items
keep their row, section and number.

<!--
A new item takes the next free number and this shape:

## R9 — Title

**Goal**: what will be possible that isn't now, in a sentence or two.

**Why**: what made it worth doing.

**Design**: a link to docs/09-short-slug.md and its outline, or "not designed yet".

**Order**: which items it needs, and whether the private side has to change.

**Acceptance**: a link to the doc's criteria, once there is one.

**Status**: the same as in the table, with what is left.
-->

## R1 — Roles: viewer and creator

**Goal**: every user has a role. A viewer can open the apps they have access
to. A creator can also publish apps, and only creators can use the MCP server
at all.

**Why**: today everyone who is invited can do everything: open every app and
publish their own. Someone who only wants to use a friend's app shouldn't need
the right to run code here.

**Design**: [`docs/01-roles.md`](docs/01-roles.md). The publisher keeps the role
and checks it on every request, so a change counts at once and the login stays as
it is. The operator sets it with a command. Today's users become creators, and
whoever is new is a viewer until the operator says otherwise. Until R2, a viewer
can open every app.

**Order**: The base for R2, R3 and R5. Needs no change on the private side, only
the operator's steps when it is rolled out.

**Acceptance**: [RO1 to RO3](docs/01-roles.md#chunks).

**Status**: 🔧 designed 2026-12-30, not started. The doc's questions, OD1 to OD4,
are open.

## R2 — Who can open an app

**Goal**: a creator chooses for each app whether all viewers can open it, or
only those invited to it.

**Why**: some apps are for two people, not for everyone here.

**Design**: not designed yet. The check must hold outside the VM, as the login
does, so that neither an app nor a compromised VM can skip it. To settle:

- What a new app starts as, and what today's apps become.
- Whether a creator can open other creators' invite-only apps. The operator's
  access needs an answer too.
- How soon access ends when it is taken away, open pages and connections
  included.

**Order**: Needs R1 and a change on the private side.

**Status**: 💡 proposed 2026-12-30.

## R3 — Creators invite viewers

**Goal**: a creator invites someone new to their app, and that person gets from
the invitation to the open app without the operator's help.

**Why**: the operator creates every account by hand today, so sharing an app
with someone new waits for them.

**Design**: not designed yet. To settle:

- How an invitation travels: a link that the creator passes on, or an email.
- Its limits: how long it is valid, how often it can be used, and how many a
  creator can have open.
- What the operator sees, and how they or the creator take it back.

An invitation makes viewers only, never creators.

**Order**: Needs R1 and R2, and a change on the private side.

**Status**: 💡 proposed 2026-12-30.

## R4 — A new console

**Goal**: a console that looks modern, is a pleasure to use on a phone and on a
computer, and is a good base for what comes next.

**Why**: today's is a few plain server-rendered pages, made for entering
secrets and downloading data. R2, R3 and R5 all need more from it.

**Design**: not designed yet: first the look and the main flows, then what to
build it with. What must stay: secrets are entered here so that agents never
see them, and names, logs and anything else from apps are shown as text only.

**Order**: Needs none of the others. Before R5, so that the viewers' pages
aren't built twice.

**Status**: 💡 proposed 2026-12-30.

## R5 — The console for viewers

**Goal**: a viewer signs in to the console and finds the apps they can open.

**Why**: the console lists only the apps you published, so a viewer would see
an empty page and has to be sent every address.

**Design**: not designed yet. To settle: what an app shows about itself (a
description, an icon, its author), and who writes it. An app that you can't
open isn't listed, nor is its name given away.

**Order**: Needs R1, R2 and R4.

**Status**: 💡 proposed 2026-12-30.

## R6 — Agents send feedback

**Goal**: an agent can post a short note through an MCP tool when the platform
itself gets in its way: an error, an unclear instruction, something missing.

**Why**: agents meet the platform's rough edges first, and the operator hears
of them only if a person passes it on.

**Design**: [`docs/06-agent-feedback.md`](docs/06-agent-feedback.md). A tool
`send_feedback` takes a kind, a short text and the app. The publisher adds who,
when and which version, limits it to five notes a day per person, and keeps them
in its database, where the operator reads and deletes them with admin commands.
Agents send a note without being asked, and tell the person.

- **FB1**: the tool, its limits, the notification and the admin commands.
- **FB2**: the text that tells agents when to use it, tried with a real agent.

**Order**: Needs none of the others.

**Acceptance**: the doc's [chunks](docs/06-agent-feedback.md#chunks).

**Status**: 🔧 designed 2026-12-30, not started. Nothing is open.

## R7 — Resource limits that isolate apps

**Goal**: no app can make another slow or stop it by using too much of what
they share.

**Why**: each app already has a limit on memory, CPU, processes and the size of
its data, but every app gets the same defaults, and they were guesses.

**Design**: not designed yet. First measure what apps use and how they affect
each other under load. Then settle:

- Which shared resources need a limit, or a better one.
- Whether the limits of all apps together must fit in the VM, or may exceed it.
- Whether the operator can give one app other limits, and whether its creator
  sees how close it is to them.

**Order**: Needs none of the others, but R8 could change how limits are
enforced.

**Status**: 💡 proposed 2026-12-30.

## R8 — Explore lightweight VMs

**Goal**: a written answer to whether each app should run in a lightweight VM
of its own, such as Firecracker, instead of all of them in one full VM.

**Why**: apps share one VM, its kernel and its fate: they are all down while it
restarts. A VM for each would put a hardware boundary between them.

**Design**: not designed yet. This is an investigation, and "keep what we have"
is a good result. Compare isolation, start time, memory per app, and the work
of running it, with a prototype against today's setup. Firecracker needs KVM,
so it means either nested virtualization or running outside today's VM.
Whatever replaces a layer in [`README.md`](README.md) must pass the same
isolation tests.

**Order**: Needs none of the others. Worth answering before much is built for
R7.

**Status**: 💡 proposed 2026-12-30.
