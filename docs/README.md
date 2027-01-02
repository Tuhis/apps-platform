# Design docs

One numbered doc per [`ROADMAP.md`](../ROADMAP.md) item: what was decided, what
was rejected and why, and how we know that it is done. Status is in the roadmap,
not here. How things work today is in the main [`README.md`](../README.md).

| Doc | Item |
|---|---|
| [01-roles](01-roles.md) | R1: Roles: viewer and creator |
| [02-app-access](02-app-access.md) | R2: Who can open an app |
| [03-invite-links](03-invite-links.md) | R3: Creators invite viewers |
| [04-new-console](04-new-console.md) | R4: A new console |
| [05-shared-with-you](05-shared-with-you.md) | R5: The console for viewers |
| [06-agent-feedback](06-agent-feedback.md) | R6: Agents send feedback |
| [07-resource-limits](07-resource-limits.md) | R7: Resource limits that isolate apps |
| [08-lightweight-vms](08-lightweight-vms.md) | R8: Explore lightweight VMs |
| [12-durable-secrets](12-durable-secrets.md) | R12: Secrets that survive the VM |
| [16-creator-links](16-creator-links.md) | R16: Operators invite creators |
| [17-faster-builds](17-faster-builds.md) | R17: Faster builds |
| [18-your-account](18-your-account.md) | R18: Your account |
| [19-creators-invites](19-creators-invites.md) | R19: Creators invite creators |
| [20-home-apps](20-home-apps.md) | R20: Apps on your own computer |
| [21-people-from-the-login](21-people-from-the-login.md) | R21: People as the login knows them |
| [22-share-panel](22-share-panel.md) | R22: Sharing within a click or two |
| [23-first-app](23-first-app.md) | R23: The first app |
| [24-joining-without-a-one-time-password](24-joining-without-a-one-time-password.md) | R24: Joining without a one-time password |

The first version was designed in the private repo.

## What a doc contains

| Section | What it says |
|---|---|
| Header | Scope, what it builds on, and its chunk prefix |
| Why | The problem, with evidence where there is some |
| What "done" means | A table of goals, each with what verifies it |
| Questions for the owner | `OD1`, `OD2`...: each with a recommendation, then the answer and its date |
| Decisions | `D1`, `D2`...: each with its reason |
| Considered and rejected | So that nobody proposes it again without new evidence |
| Containment | What a hostile app could try with this change, which layer in the main README stops it, and which test shows that. If nothing changes for an app, say so |
| Design | The parts, as far as the decisions don't already say it |
| Chunks | A table of steps that can each be merged alone, each with acceptance criteria |
| Out of scope | What was left out on purpose |

Leave out a section that has nothing to say, except **What "done" means**,
**Containment** and **Chunks**.

## Conventions

- **The number is the item's:** R7 is `07-short-slug.md`. Gaps are fine.
- **Chunks have a two-letter prefix** that no other doc uses, such as `DV1`,
  `DV2`. `AP` was the first version's.
- **Every merge to `main` deploys** the VM, and every release the publisher, so a
  chunk must leave the running system working without the next one.
- **Decisions are revised in place with a dated note**, not silently rewritten.
- **These docs are public.** No secrets, internal addresses, hostnames or cluster
  layout, and nothing quoted from the private repo. If a design needs a change
  there, say what this side expects of it ("the proxy removes this header") and
  design the rest there. A weakness that isn't fixed yet goes where
  [`SECURITY.md`](../SECURITY.md) says.
