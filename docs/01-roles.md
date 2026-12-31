# R1 — Roles: viewer and creator

**Scope**: a person has a role, viewer or creator, or none. Creators can publish
and use the MCP server, viewers can open apps, and someone without a role can do
neither. The roles are kept in [OpenFGA](https://openfga.dev), a standalone service
for relationship-based access control (ReBAC). No change to the VM or the worker.

**Builds on**: the [publisher](../README.md#the-publisher). R2, R3 and R5 in
[`ROADMAP.md`](../ROADMAP.md) build on this, and so do R9 to R11.

**Chunk prefix**: `RO`.

*Revised 2026-12-30 after the owner's answers. The first draft kept the role in the
publisher's database, let anyone who can sign in open apps, and left the proxy as it
is.*

*Revised again the same day: the owner dropped the watching period ("we're under
active development"). There was to be a mode, `watch`, that let everything through and
logged what it would have refused, for three days before `enforce`. Without the three
days nothing needed the mode, so it is gone from D12, from [moving today's
users](#moving-todays-users) and from the chunks.*

## Why

Whoever can sign in can do everything today: open every app, connect an agent and
run code here. Someone who only wants to use a friend's app shouldn't get the
rest with it.

Two roles alone don't need a service of their own. The owner wants one as the base
for what comes after: groups and sharing (R9), other services (R10) and apps (R11)
that ask it who may do what, and a proven engine instead of access rules of our own.
R1 brings it in with the smallest use there is.

## What "done" means

| Goal | Verified by |
|---|---|
| Someone without a role can't open an app, use the MCP server or see the console, though they can sign in | RO2 and RO3 tests; RO4; from then on the canary |
| A viewer can open apps, but can't use the MCP server: every method is refused, not only the tools | RO2 and RO3 tests: each request is refused for a viewer and works for a creator |
| A changed role counts from the next request, on every copy | RO2 and RO3 tests with two copies |
| If OpenFGA is away or answers nonsense, everything is refused | RO2 and RO3 tests: stopped, slow, a wrong key, an answer that isn't one |
| A refused person learns why and whom to ask, and isn't sent to sign in again | RO3 tests; RO4 with a browser, Claude Code and claude.ai |
| Nobody who opens apps today loses them by the update | RO1: every account in the login has a role, or was left out on purpose. Checked again right before RO4 |
| Only the operator can make someone a creator | RO1 test: the public handler has no route that writes a role. *Revised 2026-12-30: since [R4's `NC8`](04-new-console.md#the-operators-pages) the operator's pages do, for an operator alone: `NC8` tests* |

## Questions for the owner

| # | Question | Recommendation | Answer |
|---|---|---|---|
| OD1 | What can a viewer open until R2 is there? | Every app, as everyone who is invited can today | As recommended, 2026-12-30 |
| OD2 | What happens to the apps of a creator who becomes a viewer? | They keep running but are frozen (D9). Stopping them is a command of its own | As recommended, 2026-12-30 |
| OD3 | What is someone whose role nobody has set? | A viewer | **Nothing at all**, 2026-12-30. So every request to an app is checked from R1 on (D4) |
| OD4 | What do today's users become? | Creators, all of them | **Creators: only those who have ever created an app**, deleted ones included, 2026-12-30. The others learn of it when they try to publish |
| OD5 | A standalone ReBAC service, or tables in the publisher's database? | Tables, shaped so that a service could replace them | **A standalone service**, for the reasons under [Why](#why), and OpenFGA, 2026-12-30 |
| OD6 | What happens while it is away? | Refuse everything | As recommended, 2026-12-30. With OD3 this includes opening apps from R1 on, not only from R2: confirmed the same day |
| OD7 | Is it also the authority on who owns an app? | No: ownership stays in the publisher's database and is copied to OpenFGA when R2 needs it | As recommended, 2026-12-30, after [the comparison](#who-owns-an-app) |
| OD8 | What do people get who use apps today but never created one? | Viewer. With no role they would lose the apps they use | As recommended, 2026-12-30 |

## Decisions

| # | Decision | Why |
|---|---|---|
| D1 | **The login says who someone is, OpenFGA what they may do.** Roles are not in the login's token. | A change counts from the next request, not once a token is renewed. Later relations (R2, R9) can't live in a token anyway. |
| D2 | **OpenFGA as a server of its own, two copies, storing in a Postgres database that nothing else uses.** Its cache stays off, which is the default. | Without the cache [every answer is strongly consistent](https://openfga.dev/docs/interacting/consistency), which D1 relies on. |
| D3 | **We ask "may this person do this", never "what is their role".** The questions in R1 are `can_publish` and `can_open_apps`. | Roles can then gain groups or be split without touching the code that asks. |
| D4 | **The proxy asks a small program of ours, the *access check*, before each request to an app**, after it has checked the login. The program asks OpenFGA. | OpenFGA's [own proxy integration](https://github.com/openfga/openfga-envoy) is archived. The program turns a host and a user into a question and a refusal into a page. In R2 only its question changes. *Revised 2026-12-30: R2 [adds a second question](02-app-access.md#decisions) and keeps this one.* |
| D5 | **The access check is a separate process, not a part of the publisher**, in the same image, like `canary-probe`. | Opening apps must not depend on the publisher, its database or its uploads. It needs neither. |
| D6 | **Only our own services talk to OpenFGA**, each with a key of its own, and the network admits nobody else. Friends' apps and the VM can't reach it. | Whoever has a key can also write, so the access check could make creators although it only reads. That is one more reason to keep it small. With separate keys one can be replaced alone. [Rights per client](https://openfga.dev/docs/getting-started/setup-openfga/access-control) are experimental there and "not recommended for production use". R10 and R11 have to settle this. |
| D7 | **Fail closed.** No answer within two seconds, an error, or an answer we don't understand is a refusal, which says "try again later" and not "you may not". | OD6. The person shouldn't ask the operator for a role they have. |
| D8 | **Only `publisher admin` can make a creator**, and it changes the role of a stable ID of the login, never of a name. *Revised 2026-12-30, as the owner asked:* it took only an ID. Now it also looks one up by username, if exactly one person in the publisher's record has it. | It is reachable from inside the publisher's container only. Names can change, so a recorded one may belong to somebody else by now. *Revised 2026-12-30:* that can still happen, if a username was given to someone else and neither has visited since: the role then goes to the ID that had it before. Accepted, as only the operator makes accounts and can give usernames away, the command prints the ID that it changed, and an ID still works. *Revised 2026-12-30:* once [R4's `NC8`](04-new-console.md#the-operators-pages) is built, an operator can also give roles in the console, and make someone an operator, as the owner decided. Until then this holds as it stands. *Revised 2026-12-30, with [R3](03-invite-links.md#decisions):* an app's invite link can make viewers, but never creators, and not of someone whom the operator set to `none`. *2026-12-30: `NC8` is built. The role still goes to an ID, which stands on the page.* *Revised 2026-12-31, with [R16](16-creator-links.md):* an operator can also make a link that makes creators, for ten people at most. *Revised 2026-12-31, with [R19](19-creators-invites.md):* and so can a creator, for as many people as an operator allows them. |
| D9 | **A creator who becomes a viewer is frozen, nothing is undone.** A request under way and a queued deployment are finished. After that the author can take copies (data, source) but change nothing. | OD2. Stopping apps hurts their visitors, so it is a separate choice. There are no other backups of the data. `none` takes the copies away too, so the command warns of that. |
| D10 | **A refused agent gets a JSON-RPC error that says why**, with HTTP status 200, for every MCP method. | Measured, see [What an agent sees](#what-an-agent-sees): after a 403, Claude Code asks the person to sign in, which can't help. |
| D11 | **Apps aren't told the role.** They get the same two identity headers as today. | No app needs it, and it would tell every author who may publish. |
| D12 | **Two switches turn it on, both in RO4.** For apps, it is whether the proxy asks the access check. That check has no setting of its own and always refuses whom it should, and the proxy refuses from the first moment if it gets no answer. For the MCP server and the console, it is the publisher's setting `ACCESS`: `off` or `enforce`. *Revised 2026-12-30: there was a third value, `watch`, and a time in which the proxy let requests through without an answer.* | Until RO4 nobody is refused, whatever breaks. Each switch is also the way back. `ACCESS` went away, with `enforce` for good, in RO5 (2026-12-30): the way back is the release before. |

## Considered and rejected

| Option | Why not |
|---|---|
| Roles in the publisher's database | Was recommended: one system less, and one transaction with the audit log. The owner decided for a service (OD5) |
| A role in the login's token, checked by the proxy | Slower to take effect, and it can't express R2 or R9 |
| SpiceDB | As capable, and it has also had releases this month. More concepts to learn, and nothing we need that OpenFGA lacks |
| OpenFGA as a library inside the publisher | Other services couldn't ask it (R10), and apps would need the publisher to be up |
| The publisher answers the proxy | D5 |
| Keeping opened apps open for a while when OpenFGA is away | Access that was taken away would linger as well (OD6) |
| HTTP 403 for a refused agent | D10. With `insufficient_scope` in it, the [MCP specification](https://modelcontextprotocol.io/specification/2025-11-25/basic/authorization) even tells clients to sign in again for more rights |
| A server without tools whose instructions say why | Claude Code explained it equally well, but the owner asked that only creators can use the server at all |
| Checking the role in each tool | The next tool would forget it |

## Containment

**An app gets no new way out, and one more thing stands in the way in.** It receives
the same requests with the same headers and reaches the same addresses, so
`nixos/tests/isolation.nix` and `worker.nix` need no new case. No layer in the README
is weakened. OpenFGA and the access check run outside the VM.

| What a hostile app could try | What stops it | Shown by |
|---|---|---|
| Reach OpenFGA, to read or write roles | The layers that keep it from everything private: the VM's firewall, and the network policy outside it. It would also need a key | The isolation test's refusals of private addresses; RO1, from the VM |
| Make its visitor a creator through their browser | No route of the console writes a role (D8). *From R4's `NC8` on, one does, for the operator alone: see [its containment](04-new-console.md#containment)* | RO1 test |
| Use a visitor who is a viewer to publish | The publisher refuses them, whatever sent the request | RO3 tests |
| Let in someone without a role | The check is outside the VM and comes before the app | RO2 tests, then the canary |
| Learn who is a creator | It isn't told (D11), and the access check adds no header | The canary app reports what arrives |

**A new risk: the engine itself.** OpenFGA has published 16 security advisories in
2026, many of them about wrong answers. So the model stays free of conditions and
exclusions, its version is pinned and updated by Renovate, and our own tests run
against the real server on every update.

## Design

### The parts

```
 browser ──► proxy ── login ──► access check ──► OpenFGA ◄── publisher ◄── agent, console
               │                (may they open it?)             (may they publish?)
               └── only if allowed ──► the VM, the app
```

### The model

```
model
  schema 1.1

type user

type platform
  relations
    define creator: [user]
    define viewer: [user] or creator
    define can_publish: creator
    define can_open_apps: viewer
    define operator: [user]
    define can_operate: operator
```

*Added 2026-12-30, with [R4's `NC8`](04-new-console.md#decisions) (D17):* the last two lines.
`operator` isn't a role: who has it also is a creator or a viewer, or neither.

There is one object, `platform:apps`. Users are `user:<the login's stable ID>`. A role
is one relation, and having no role is having none.

The model is a file in this repo and part of the image. OpenFGA gives each loaded
model an ID and keeps the old ones, so:

- `publisher admin access-init` creates the store, called `apps`, if there is none, and
  loads the model unless an equal one is there. Repeating it changes nothing.
- At start, the publisher and the access check each look for the model that equals their
  own file, and always ask with its ID. A release and the one before it can run side by
  side, each with its own model.
- Without a match, or while OpenFGA is away, they keep looking. Such a copy keeps running
  but doesn't become ready until it has found its model. An update then stops, and the
  copies from before keep answering. Once ready, a copy stays so.
- The commands look for the model themselves, and say so if it is missing.
- A copy that isn't ready can't explain itself. If all of them restart while OpenFGA is
  away, people get the proxy's error, and the publisher's open addresses
  are away too. Accepted: it is safe and rare.
- `access-init` for a changed model is run in a new copy, which has the new file. Admin
  commands work in a copy that isn't ready.

Tried on 2026-12-30 with OpenFGA 1.23.1, storing in memory:

- Replacing `creator` by `viewer` in one write works, and none of 300 changes was
  followed by an old answer. The same holds with Postgres and two servers, where the one
  that is asked isn't the one that was told (`TestNoOldAnswers`).
- A check took 2 ms, and 7 ms at the 99th percentile, from the same machine.
- A second model with groups (`viewer: [user, group#member] or creator`) kept the
  roles given under the first, and a group's member became a viewer.

### Where it is checked

| Way in | No role | Viewer | Creator | Checked by |
|---|---|---|---|---|
| An app, every path | Refused | Every app until R2 (OD1) | Every app until R2 | The access check |
| `/mcp` | Every method is refused | Every method is refused | As today | One middleware of the MCP server |
| Console: `/` and `/connect` | A page that says why | The same, with what a viewer can do | As today | The publisher |
| Console: one's own app, its source and data | Refused | Allowed (a former creator's) | As today | The publisher, and ownership |
| Console: the form for a secret, setting and removing one | Refused | Refused | As today | The publisher, and ownership |
| `PUT /uploads/<id>` | Refused | Refused, also with a token from before | As today | The publisher, when the token is used, for the app's owner. A refusal doesn't use it up |
| `GET /downloads/<id>` | Refused | A link from before still works for its 10 minutes: the console gives them the same | As today | The same |
| `/.well-known/…` | Open | Open | Open | It has no login |

A console route needs a creator unless it is marked otherwise, so that a forgotten mark
refuses. The question comes before the app is looked up, so a refusal doesn't say
whether an app exists.

### How fast a change counts

| | After the command returns |
|---|---|
| Apps, the MCP server, the console, uploads | From the next request. A refused agent has to reconnect |
| Requests and deployments under way | They finish (D9) |
| A connection to an app that is open, such as a WebSocket | It lasts until it closes. R2 has to settle this for access per app. *2026-12-30: [settled there](02-app-access.md#how-soon-a-change-counts), for roles too* |

Taking everything away at once is still done in the login.

### Who owns an app

Ownership is used in two ways: as a *record* (the
limit on apps, who may reuse a name, the audit log, notifications) and as a
*permission* (who may change the app).

| | Ownership stays in the publisher's database, OpenFGA gets a copy | OpenFGA is the authority |
|---|---|---|
| Creating an app | One transaction, as today: name, limit, owner, audit. The copy follows from a queue that is retried, like notifications | Two systems. A crash in between leaves a name without an owner, or an owner without an app |
| Two people take one name at once | The database refuses the second | OpenFGA refuses only the same relation twice, not a second owner. The database would have to decide after all |
| The limit on apps | Counted in the same transaction | Read from OpenFGA first, so two calls at once could both pass |
| A copy is late or lost | The author is refused until it arrives. That is safe, and it can be rebuilt from the database at any time | Nothing to rebuild from |
| Co-authors and groups (R9) | Relations beside the copied one, with OpenFGA as their authority. *Revised 2026-12-30: recorded in the database and copied too, see below* | The same |
| Its cost | The queue, and a regular comparison | A repair in both directions |

**Decided: the database** (OD7). What must be unique, counted or recorded together
belongs in a transaction. OpenFGA is the authority on everything that exists only as
access: roles now, and in R2 who may open an app. *Revised 2026-12-30, in
[R2's design](02-app-access.md#decisions) (D2): who may open an app is recorded in the
database too, and copied like ownership. Guests are counted, recorded with the audit log
and removed with the app, so they belong in a transaction. Roles stay in OpenFGA.*

**R1 copies nothing yet.** Changing an app needs `can_publish` from OpenFGA and
ownership from the database, as today. R2 is the first to ask something that depends
on the owner.

### The operator's commands

```bash
/publisher admin users                      # name, ID, role, first visit, apps, and whether an operator
/publisher admin role <who> creator         # or viewer, or none
/publisher admin operator <who> on          # or off. Added 2026-12-30, with R4's NC8
/publisher admin access-init                # loads the model; can be repeated
/publisher admin access-start               # until RO5: a role for everyone in the record
```

- `role` prints whom it changed, or that the ID hasn't visited the publisher yet, so
  that a wrong ID is noticed. It works before a first visit. If a creator loses the
  role, it lists their running apps and says how to stop them.
- The change is written to the audit log first, then to OpenFGA: an attempt too many in
  the log does no harm, and the command says that it failed and can be repeated. That is
  how secrets are handled today.
- `access-start` skips those who have a role, and says so if that role isn't the one the
  log ends with: a removal failed halfway. It also skips those whose last change in the
  audit log is `none`, so it can't give back what the operator took away. If the log says
  that someone was given a role that OpenFGA doesn't have, a write failed halfway, and it
  writes that role again. It refuses to run once the publisher enforces, and went away in
  RO5.
- *Added 2026-12-30:* `role` also takes a username, if exactly one person in the
  publisher's record has it. Roles are still kept by ID, as a username can change or be
  given to someone else. Something shaped like the login's IDs is always taken as an ID, so
  nobody can choose a username that gets them another's role. Someone who never visited
  needs the ID, as the publisher doesn't know their name.
- `users` also lists IDs that have a role but no visit, and people without a role.
- The notification of a first sign-in to the console or the MCP server gains the ID and
  the role, ready to paste.

Inviting someone: create the account, copy its ID from the login's administration,
`admin role <id> viewer` or `creator`, send the invitation. It has to be the ID, as they
haven't visited yet. **A forgotten command means that nothing works for them.** The page
they see says to ask the operator.

### What an agent sees

Tested on 2026-12-30 with Claude Code 2.1.358 (Sonnet 5.6), asked to publish through
a stand-in server, one or two runs each:

| The server answers | Claude Code shows | What the agent told the person |
|---|---|---|
| HTTP 403 with the reason as text | "needs auth" | Sign in with `/mcp` and ask again. The reason was lost |
| JSON-RPC error with the reason | "failed" | The reason, and to ask the operator |
| A server without tools, the reason in its instructions | "connected" | The same |
| A normal start, then a JSON-RPC error for a tool call, as when the role changes in between | "connected" | The same |

With the Go SDK that the publisher uses (1.9.1), one receiving middleware can answer
all methods like that, and it sees the identity headers. claude.ai and Claude Desktop
haven't been tried: RO4.

*Added 2026-12-30, in RO4:* Claude Code 2.1.358 against the real server, signed in as
someone without a role and then as a viewer: `claude mcp list` shows "Failed to connect"
with the whole reason. After `admin role … creator` it connected without a new login.
When a creator became a viewer while connected, the next tool call was refused with the
whole reason, and after the role was back, calls worked again without reconnecting.
claude.ai is still to be looked at.

> You are signed in as anna, who can open apps here but not publish them. Ask the
> operator to make you a creator, then reconnect. Signing in again doesn't help.

The plugin's skill says today that missing tools mean a missing login. It gains this
other reason.

### What a browser sees

- **An app, without a role**: status 403 and a page of ours, "You are signed in, but
  you haven't been given access yet. Ask the person who invited you." It is plain HTML
  without scripts, and doesn't say whether the app exists. `fetch()` and other requests
  that aren't page loads get a line of text.
- **An app, while OpenFGA is away**: status 403 as well, "Access can't be checked
  right now. Try again in a few minutes." Not a 503: a proxy may take any 5xx from such a
  check for a failure and show its own error.
- **An app, while no access check is ready**: the proxy's own error, without our page.
- **The console, for a viewer**: "You can open the apps that people here share with you:
  ask them for the address. To publish your own, ask the operator to make you a
  creator."
- **A former creator** also sees the list of their apps, with "You can't change these
  any more, but you can download their data and source."

### Moving today's users

1. At the end of RO1, `admin access-start` gives a role to everyone in the publisher's
   record: creator to those who have ever created an app, viewer to the others (OD4,
   OD8). It prints both lists.
2. The record knows only those who have visited the console or connected an agent. The
   operator compares it with the login's accounts and gives the rest a role by ID. Since
   nothing watches, this is what catches somebody who was missed.
3. In RO4 the comparison is repeated. Then the access check is asked about every account,
   in production, before the proxy starts to ask it.

| After | The publisher | The access check | The proxy |
|---|---|---|---|
| RO1 | Checks nothing | Isn't there | Doesn't ask |
| RO2 | Checks nothing | Runs | Doesn't ask. The order was proven in a copy |
| RO3 | `off` | Runs | Doesn't ask |
| RO4 | `enforce` | Runs | Asks, and refuses without an answer |

People who could publish and become viewers aren't told beforehand (OD4). Their agent
and the console explain it. The canary probe's user created the canary app, so it starts
as a creator. The operator makes it a viewer, and a creator again for as long as a new
version of `canary/` is being published.

### What this side expects of the private side

- **OpenFGA**: two copies, a Postgres database of its own that is backed up like the
  publisher's, and two keys, one for the publisher and one for the access check. Only
  the publisher and the access check can connect to it. Nothing on it is public, its
  playground is off.
- **The access check**: two copies, reachable from the proxy only.
- **The proxy** asks the access check on every request to an app, **after** it has
  checked the login and set the identity headers. It sends the host and the user's ID,
  and none of the login's cookies or tokens. It waits longer than the access check
  itself does (D7), so that people see the page that says why. It refuses if there is no
  answer. A proxy may by default ask before it checks the login. Then the check sees no
  user and refuses everyone, so RO2 proves the order first.
  *Added 2026-12-30:* it also sends `Sec-Fetch-Mode`, which tells a page load, answered
  with a page, from a `fetch()`, answered with a line of text. If a visitor's own request
  has an `Authorization` header, Envoy sends that along too and can't be told not to. The
  app gets it anyway. The access check doesn't read or log it.
- **Alerts**, from RO2 on, when OpenFGA or the access check is down, or when either
  program can't ask OpenFGA, as with a wrong key: from RO4 on no app opens then.

### What it leaves ready

- **R2** changes the access check's question from the platform to one app, adds
  relations for apps, and starts the copy of ownership. Its check outside the VM exists.
  *Revised 2026-12-30: it [asks both questions](02-app-access.md#decisions), so that taking
  away a role still closes every app.*
- **R3**: accepting an invitation has to write the viewer role. That code gets a way to
  write only that, so that D8 stays true.
- **R5** gets a first page for viewers to replace, and can ask OpenFGA which apps to
  list.
- **R9** adds a group to the model without touching roles, as tried above.

## Chunks

| Chunk | What | Done when |
|---|---|---|
| **RO1** | The model, a client for OpenFGA in the publisher, the commands. On the private side: OpenFGA runs | Tests against a real OpenFGA on Postgres: each role allows exactly what the model says; a role is set, changed, removed, audited and listed, also before a first visit; no old answer after a change, with two servers; `access-start` gives the right roles, also to those who deleted all their apps, can be repeated, leaves someone alone who was set to `none`, gives everyone their role on a second run after OpenFGA failed halfway through the first, and refuses to run under `enforce`; `access-init` can be repeated, and after a changed model is loaded, the release before still works; a malformed ID or unknown role is refused; no request to the public handler changes a role. Without OpenFGA configured, everything works as before. In production: from the VM, OpenFGA can't be reached, while the publisher reaches it, and every account in the login has a role or was left out on purpose. README lists the commands |
| **RO2** | The access check. On the private side it runs, and the proxy's change is ready but not made | Tests: viewer and creator pass, no role is refused, and so are a missing, double or malformed ID; each failure of OpenFGA is a refusal within three seconds. Before production, in a throwaway copy of the proxy and login: a signed-in request arrives with its user, one without a login never gets as far, a forged ID header doesn't count, none of the login's cookies or tokens is sent, and a WebSocket is checked too. With the access check stopped, hanging, and answering with a 5xx, no request reaches the app, and ones without a login still get the login. A copy that starts while OpenFGA is away becomes ready by itself once OpenFGA is back. The page for "can't be checked" reaches the browser through the proxy. The access check counts separately what OpenFGA decided and when it couldn't ask. Then, in production, the access check answers rightly for each role, and apps work as before |
| **RO3** | The publisher's checks and `ACCESS` (`off` by default), the console's pages, the skill's text. In production it is `off`. *`ACCESS` was in RO1 until 2026-12-30, where it would have enforced nothing* | Tests: each failure of OpenFGA (stopped, slow, a wrong key, an answer that isn't one) is a refusal within three seconds; a copy that starts while OpenFGA is away becomes ready by itself once OpenFGA is back, and at once if `ACCESS` is `off`. For each row of [Where it is checked](#where-it-is-checked) that the publisher serves, all three kinds of user get what it says, with every MCP tool taken from the server's own list. A role changed through one copy counts on the other's next request. An upload token from before is refused, and works once the role is back. A queued deployment goes live after its author became a viewer. A former creator downloads data and source |
| **RO4** | The last step of [moving today's users](#moving-todays-users): `enforce`. The canary probe also asks as a second user of its own, without a role | Before: RO1 to RO3 are done, every account has its role or was left out on purpose, and the access check in production says so for each. After, or the switches go back: a new account is refused everywhere; as a viewer it opens an app, and is refused in Claude Code and claude.ai with the reason shown; as a creator it publishes; as a viewer again its app still runs. With OpenFGA stopped, apps and publishing are refused with the pages and messages above, and with the access check stopped, apps are. Both work again by themselves afterwards. An app that answers the user without a role raises `apps_canary_login_bypass`, tried once on purpose |
| **RO5** | `ACCESS` and `access-start` go away and `enforce` is what is left. README describes the roles and the access check | A publisher or access check without OpenFGA configured doesn't start. R1 is marked done |

## Out of scope

- **Access per app** (R2), **invitations** (R3), and a list of apps for viewers (R5).
- **Groups, co-authors and collections of apps** (R9), **other services** that use
  OpenFGA (R10), and **apps that ask it themselves** (R11). Each needs a design.
- **Asking for a role in the console**, or giving one there.
- **Handing an app over to another creator.** Someone who takes over can publish the
  source under a new name.
- **Telling a person that their role has changed.** The publisher can only notify the
  operator.
