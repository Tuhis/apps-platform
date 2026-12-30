# R1 — Roles: viewer and creator

**Scope**: every user is a viewer or a creator. Only creators can publish and
use the MCP server. The publisher keeps and checks the role. No change to the
VM, the worker, the proxy or the login.

**Builds on**: the [publisher](../README.md#the-publisher). R2, R3 and R5 in
[`ROADMAP.md`](../ROADMAP.md) build on this.

**Chunk prefix**: `RO`. The questions below are open for the owner. The rest of
the doc assumes the recommendations.

## Why

Whoever can sign in can do everything today: open every app, connect an agent and
run code here. Someone who only wants to use a friend's app shouldn't get the
rest with it.

## What "done" means

| Goal | Verified by |
|---|---|
| A viewer can't use the MCP server: every method is refused, not only the tools | RO2 tests: each request is refused for a viewer and works for a creator |
| A viewer can't change anything in the console or with an upload link | RO2 tests, paired in the same way |
| A viewer opens apps exactly as before | RO3, in production |
| A changed role counts from the next request, on every copy of the publisher | RO2 test with two copies on one database |
| A refused person learns why and whom to ask, and isn't sent to sign in again | RO2 test on the answers; RO3 with Claude Code and claude.ai |
| Nobody who can publish today loses that by the update | RO1 and RO2 migration tests; the operator compares the record with the login's accounts before RO2 is merged |
| Only the operator can make someone a creator | RO1 test: the public handler has no route that writes a role |

## Questions for the owner (open)

| # | Question | Recommendation |
|---|---|---|
| OD1 | What can a viewer open until R2 is there? | **Every app, as everyone who is invited can today.** Authors are already told that on the console's connect page. Until R2, invite as viewers only people who may see every app. The alternative, a list of apps per viewer that the operator keeps in the proxy, would be R2 built twice. |
| OD2 | What happens to the apps of a creator who becomes a viewer? | **They keep running and stay theirs, but frozen** (D6). The person can still download the data and the source in the console, because there are no other backups. They can't deploy, roll back, delete, or set or remove secrets. If the apps should stop too, the operator uses `admin stop` or `admin delete`. |
| OD3 | What is someone whose role nobody has set? | **A viewer.** The cost is one command for each new creator. The other way round, a forgotten command would let someone publish. |
| OD4 | What do today's users become? | **Creators, all of them**, including those who have an account but never opened the console or connected an agent (see [Moving today's users](#moving-todays-users)). Then make viewers of those who don't need more, one by one. |

## Decisions

| # | Decision | Why |
|---|---|---|
| D1 | **The role is kept in the publisher's record, not in the login.** The login says who someone is; the publisher decides what they may do, as it does for ownership. | A change counts from the next request. A role in the login's token would count only once the token is renewed. The publisher needs no access to the login's administration, and the proxy needs no change. R2 needs the role and the apps' access lists together, and the lists belong with the apps. |
| D2 | **Two roles, and a creator can do everything a viewer can.** The operator is not a third role: they have commands, and an ordinary account. | Nothing asks for more. What the operator may open is R2's question. |
| D3 | **No recorded role means viewer.** So does any value that the code doesn't know. If the database can't be read, the request fails, as it does today. | Each of these fails towards less access. |
| D4 | **The role is read from the database for every request and never cached.** It is checked where requests come in, before the app is looked up. | The publisher already reads the user's row on each request, so it costs next to nothing. A viewer's refusal is then the same whether or not an app exists. |
| D5 | **A viewer's agent gets a JSON-RPC error that says why**, with HTTP status 200, for every MCP method. Not a 403. | Measured, see [What an agent sees](#what-an-agent-sees): after a 403, Claude Code asks the person to sign in, which can't help. |
| D6 | **Losing the role freezes, it doesn't undo.** What was accepted before the change is finished: a request under way, and a deployment that is queued. After it, the author can take copies but change nothing. Becoming a creator again gives everything back. | Stopping someone's apps hurts their visitors, so it is a separate choice with commands of its own. Cutting a deployment short would need a new way to cancel one, to save minutes. |
| D7 | **Only `publisher admin` writes roles**, and it takes the login's stable ID, not a name. | It is reachable from inside the publisher's container only. Names can change, so the record may show an old one that now belongs to somebody else. |
| D8 | **An ID can get a role before its first visit.** | The operator can then create the account, make it a creator and send the invitation in one go. |
| D9 | **Apps aren't told the role.** They get the same two identity headers as today. | No app needs it, and it would tell every author who may publish. |

## Considered and rejected

| Option | Why not |
|---|---|
| A role in the login's token, checked by the proxy | Slower to take effect, and set in another place than the access lists of R2. It would be a second layer in front of `/mcp`, but two places that must agree are easy to get wrong, and the publisher already decides everything else there |
| Both: a header with the role from the proxy | The same, and one more header that must never be forged |
| HTTP 403 for a viewer's agent | D5. With `insufficient_scope` in it, the [MCP specification](https://modelcontextprotocol.io/specification/2025-11-25/basic/authorization) even tells clients to sign in again for more rights |
| Letting a viewer's agent connect to a server without tools, whose instructions say why | Claude Code explained it equally well, but the owner asked that viewers can't use the server at all, and a client may ignore instructions |
| Checking the role in each tool | The next tool would forget it |
| New users are creators, as today | OD3 |
| Refusing viewers the console altogether | It is where R5 puts their apps, and where a former creator gets their data |

## Containment

**Nothing changes for an app.** It gets the same requests with the same headers,
runs in the same container and reaches the same addresses, so
`nixos/tests/isolation.nix` and `worker.nix` need no new case. No layer in the
README changes.

What a hostile app could try with roles themselves:

| Attempt | What stops it | Shown by |
|---|---|---|
| Make its visitor a creator, by sending their browser to the console | No route there writes a role (D7) | RO1 test |
| Use a visitor who is a viewer to publish, through their browser or agent | The publisher refuses them, whatever sent the request | RO2 tests |
| Learn who is a creator | It isn't told (D9) | The canary reports what arrives; RO3 looks at it |

If the VM is taken over, nothing about roles is in it, and the publisher asks it
nothing about them.

## Design

### Where the role is checked

| Way in | Viewer | Creator | Checked |
|---|---|---|---|
| `/mcp` | Every method is refused | As today | In one middleware of the MCP server, on every request |
| `/`, the console's first page | A page that says what a viewer can do | As today | On every request |
| `/connect` | The same explanation instead of the setup steps | As today | On every request |
| Console pages of one's own app, its source and data | Allowed (a former creator's) | As today | Ownership, as today |
| Console: the form for a secret, setting and removing one | Refused | As today | On every request |
| `PUT /uploads/<id>` | Refused, also with a token from before | As today | When the token is used, by the app's owner. The refusal doesn't use the token up |
| `GET /downloads/<id>` | A link from before the change still works for its 10 minutes | As today | Not by role: the console gives the same person the same files |
| The apps | Open all of them until R2 (OD1) | As today | Only the login, by the proxy |
| `/.well-known/…` | Open | Open | It has no login |

A console route needs a creator unless it is marked as open to viewers, so that a
forgotten mark refuses. In the same way, an MCP request that arrives without a user
is refused.

### How fast a change counts

| | After the command returns |
|---|---|
| The MCP server, the console, uploads | From the next request (D4), on all copies. An agent that was refused has to reconnect |
| Requests and deployments under way | They finish (D6) |
| The apps | Nothing to change until R2 |

Taking someone's access away altogether is still done in the login, not with a
role.

### The record

```sql
CREATE TABLE roles (
	user_id text PRIMARY KEY, -- the login's stable ID; may not have visited yet
	role    text NOT NULL,    -- viewer, creator
	changed bigint NOT NULL
);
```

It is a table of its own and not a column of `users`, because `users` holds those
who have visited, and a first visit notifies the operator. Giving a role in advance
(D8) must not hide that.

Each change is written to the audit log in the same transaction, as the operator's,
with the ID and the old and new role.

### The operator's commands

```bash
/publisher admin users                # name, ID, role, first visit, number of apps
/publisher admin role <id> creator    # or viewer
```

- `users` also lists IDs that have a role but haven't visited.
- `role` prints whom it changed (name, first visit, apps), or that the ID hasn't
  visited yet, so that a wrong ID is noticed. An ID that can't be one is refused.
- Making someone a viewer also prints which apps of theirs still run, and that
  `admin stop` stops them.
- The notification of a first sign-in gains the role and the ID, ready to paste.

Inviting a creator: create the account, copy its ID from the login's
administration, `admin role <id> creator`, send the invitation. For a viewer, leave
out the command.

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
`initialize`, `server/discover`, `tools/list` and `tools/call` like that, and it
sees the identity headers. claude.ai and Claude Desktop haven't been tried: RO3.

The text, with the name that the login gave:

> You are signed in as anna, who can open apps here but not publish them. Ask the
> operator to make you a creator, then reconnect. Signing in again doesn't help.

The plugin's skill says today that missing tools mean a missing login. It gains the
other reason.

### What a browser sees

- **`/` and `/connect`**: "You can open the apps that people here share with you: ask
  them for the address. To publish your own, ask the operator to make you a
  creator." The link **Connect your agent** is gone from the header.
- **A former creator** also sees the list of their apps, with "You can't change these
  any more, but you can download their data and source." The secrets' links and
  buttons are gone.
- **Anything else** answers 403 with the same explanation, on the console's error
  page.

### Moving today's users

1. **RO1 brings the table and the commands, and nothing is refused yet.** A person
   without a role is still treated as a creator, and `admin users` shows them as
   such.
2. Before RO2 is merged, the operator compares `admin users` with the login's accounts. Who has an account
   but never visited the publisher isn't in the record, so it can't know about them:
   they get `admin role <id> creator`.
3. **RO2 starts to refuse.** Its migration makes a creator of everyone in `users` who
   has no role yet, and keeps the roles that were set. From then on, no role means
   viewer (D3).

Both migrations only add, so the release before keeps working beside the new one.
While RO2 rolls out, and after a rollback to RO1, nobody is refused. Nobody is
invited as a viewer before RO2 is in place everywhere.

`publisher import` brings users from before roles, so it makes them creators too.

The canary probe's user only opens its own app. The operator makes it a viewer after
RO2, and a creator again for the moment that a new canary is published.

### What this side expects of the private side

No change for R1 to work, only what already holds: both identity headers come from
a checked login, a client's own copies are removed, and an ID never passes to
another person. The operator's notes there on inviting people gain the command
above.

### What it leaves ready

- **R2** finds the role beside the apps' owners, so the publisher can answer "may this
  person open this app". The proxy will have to ask it, and R2 must settle what
  happens to running apps while the publisher is away: today they don't need it.
  R2 also has to find people who have only ever opened apps: they are in neither
  table.
- **R3** has nothing to write for a new viewer (D3), so accepting an invitation needs
  no code that can write a role. That keeps D7 true.
- **R5** gets a first page of its own for viewers to replace, on a route that is
  already open to them.

## Chunks

| Chunk | What | Done when |
|---|---|---|
| **RO1** | The table, `admin users`, `admin role`, the role and ID in the first sign-in's notification. Nothing is refused | Tests: a role is set, changed, audited and listed, also for an ID that hasn't visited, whose first visit still notifies. A malformed ID and an unknown role are refused. No request to the public handler, signed in or not, changes a role. The release before works on the migrated database. README lists the commands |
| **RO2** | The migration, the checks, the console's pages for viewers, the skill's text | Before the merge, every account in the login is in `admin users`. Tests: for each row of [Where the role is checked](#where-the-role-is-checked) that the publisher serves, a viewer gets what it says, and the same request from a creator succeeds. Every MCP method and tool is covered by going through the server's own list. A role changed on one copy counts on the other's next request. An upload token from before is refused, and works again after the role is given back. A queued deployment goes live after its author became a viewer. A former creator downloads data and source. Everyone in `users` without a role is a creator after the migration, a viewer set before it stays one, and a new user is a viewer. README describes the roles |
| **RO3** | Roll-out by the operator, then R1 is marked done. No code | An existing creator publishes. A new test account opens an app, gets the viewer's page, and is refused in Claude Code and claude.ai with the reason shown. After `admin role`, the same account publishes. Made a viewer again, it is refused, and its app still runs. The canary's metrics stay good with its user as a viewer, and its app reports no new header |

## Out of scope

- **Access per app** (R2), **invitations** (R3), and a list of apps for viewers (R5).
- **Asking for the creator role in the console**, or giving it there. A message to
  the operator does it for a small group.
- **Handing an app over to another creator.** Someone who takes over can publish the
  source under a new name.
- **Telling a person that their role has changed.** The publisher can only notify the
  operator.
