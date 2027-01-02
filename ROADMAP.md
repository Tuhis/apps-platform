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
| R1 | [Roles: viewer and creator](#r1--roles-viewer-and-creator) | ✅ done 2026-12-30, from [docs/01](docs/01-roles.md). Left: a look at how claude.ai shows a refusal |
| R2 | [Who can open an app](#r2--who-can-open-an-app) | ✅ done 2026-12-31, from [`docs/02`](docs/02-app-access.md). Agents find people by name since 2027-01-02 |
| R3 | [Creators invite viewers](#r3--creators-invite-viewers) | ✅ done 2026-12-31, from [`docs/03`](docs/03-invite-links.md) |
| R4 | [A new console](#r4--a-new-console) | ✅ done 2026-12-31: [`docs/04-new-console.md`](docs/04-new-console.md) |
| R5 | [The console for viewers](#r5--the-console-for-viewers) | ✅ done 2026-12-31, from [`docs/05`](docs/05-shared-with-you.md) |
| R6 | [Agents send feedback](#r6--agents-send-feedback) | ✅ done 2026-12-30, from [docs/06](docs/06-agent-feedback.md). To do after a month of use: read the notes, and judge the text |
| R7 | [Resource limits that isolate apps](#r7--resource-limits-that-isolate-apps) | ✅ done 2026-12-31: [`docs/07-resource-limits.md`](docs/07-resource-limits.md) |
| R8 | [Explore lightweight VMs](#r8--explore-lightweight-vms) | ✅ done 2026-12-30: keep what we have, gVisor in one VM. Compared on paper and in a first look, without the prototypes: [docs/08](docs/08-lightweight-vms.md) |
| R9 | [Groups and co-authors](#r9--groups-and-co-authors) | 💡 proposed 2026-12-30 |
| R10 | [Other services use the access service](#r10--other-services-use-the-access-service) | 💡 proposed 2026-12-30 |
| R11 | [Apps ask who may do what](#r11--apps-ask-who-may-do-what) | 💡 proposed 2026-12-30 |
| R12 | [Secrets that survive the VM](#r12--secrets-that-survive-the-vm) | ✅ done 2027-01-01, from [`docs/12`](docs/12-durable-secrets.md), without the drill. Left: the worker's plaintext code, and replacing the key once |
| R13 | [Apps say what they are](#r13--apps-say-what-they-are) | 💡 proposed 2026-12-31 |
| R14 | [Hear of shared apps, and leave them](#r14--hear-of-shared-apps-and-leave-them) | 💡 proposed 2026-12-31 |
| R15 | [Ask for access](#r15--ask-for-access) | 💡 proposed 2026-12-31 |
| R16 | [Operators invite creators](#r16--operators-invite-creators) | 🔧 built 2026-12-31, from [`docs/16`](docs/16-creator-links.md). Left: trying it in production |
| R17 | [Faster builds](#r17--faster-builds) | ✅ done 2026-12-31: [`docs/17-faster-builds.md`](docs/17-faster-builds.md) |
| R18 | [Your account](#r18--your-account) | ✅ done 2026-12-31, from [`docs/18`](docs/18-your-account.md) |
| R19 | [Creators invite creators](#r19--creators-invite-creators) | 🔧 built 2026-12-31, from [`docs/19`](docs/19-creators-invites.md). Left: trying it in production |
| R20 | [Apps on your own computer](#r20--apps-on-your-own-computer) | 🔧 being built, from [`docs/20`](docs/20-home-apps.md): `HC1` to `HC5` are built 2027-01-02, which nobody notices yet. Left: the relay has to be deployed, a real Raspberry Pi 5 tried (M1), and `HC6` |
| R21 | [People as the login knows them](#r21--people-as-the-login-knows-them) | ✅ done 2027-01-02, from [`docs/21`](docs/21-people-from-the-login.md) |
| R22 | [Sharing within a click or two](#r22--sharing-within-a-click-or-two) | ✅ done 2027-01-02, from [`docs/22`](docs/22-share-panel.md) |
| R23 | [The first app](#r23--the-first-app) | 🔧 built 2027-01-02, from [`docs/23`](docs/23-first-app.md). Left: following each agent's steps by hand, and someone new |
| R24 | [Joining without a one-time password](#r24--joining-without-a-one-time-password) | 🔧 `VF1` to `VF3` built 2027-01-02, behind a setting, from [`docs/24`](docs/24-joining-without-a-one-time-password.md). Left: the private side, then the checks in production, then `VF4` |

Statuses: 💡 proposed, 🔧 designed or being built (say which, and what is open),
✅ done, ❌ dropped (say why). Give the date with each. Done and dropped items
keep their row, section and number.

<!--
A new item takes the next free number and this shape:

## R25 — Title

**Goal**: what will be possible that isn't now, in a sentence or two.

**Why**: what made it worth doing.

**Design**: a link to docs/25-short-slug.md and its outline, or "not designed yet".

**Order**: which items it needs, and whether the private side has to change.

**Acceptance**: a link to the doc's criteria, once there is one.

**Status**: the same as in the table, with what is left.
-->

## R1 — Roles: viewer and creator

**Goal**: a person is a viewer, a creator, or nothing yet. A viewer can open the
apps they have access to. A creator can also publish apps, and only creators can
use the MCP server at all.

**Why**: before, everyone who was invited could do everything: open every app and
publish their own. Someone who only wants to use a friend's app shouldn't need
the right to run code here.

**Design**: [`docs/01-roles.md`](docs/01-roles.md). Roles are kept in OpenFGA, a
standalone access service, and checked on every request, so a change counts at
once. The operator sets them with a command. Whoever has no role can't open
anything, so the proxy asks before each request to an app. Until R2, a viewer can
open every app. Those who have ever created an app become creators.

**Order**: The base for R2, R3, R5 and R9 to R11. Needs a change on the private
side: OpenFGA, and the proxy's question.

**Acceptance**: [RO1 to RO5](docs/01-roles.md#chunks).

**Status**: ✅ done 2026-12-30, from RO1 to RO5. In production a new account was refused
everywhere, opened an app as a viewer, published as a creator, and as a viewer again its
app still ran. Claude Code showed the reasons. With OpenFGA or the access check stopped,
nobody got in, and both recovered within 10 seconds. The canary found the app that
answered someone without a role, and its alert fired. Left of RO4's checks: how claude.ai
shows a refusal, which needs a person at its screen.

## R2 — Who can open an app

**Goal**: a creator chooses for each app whether all viewers can open it, or
only those invited to it.

**Why**: some apps are for two people, not for everyone here.

**Design**: [`docs/02-app-access.md`](docs/02-app-access.md). The access check
outside the VM also asks whether this person may open this app. The publisher's
database records who may, and OpenFGA gets a copy. A creator changes it in the
console or through their agent. New apps start as invite-only, and today's become so
once their authors can share them. Whoever loses access is refused
from the next request, and the proxy ends connections that are still open.

**Order**: Needs R1 and a change on the private side. Built after R7 and R12's
changes to the publisher.

**Acceptance**: [OA1 to OA4](docs/02-app-access.md#chunks).

**Status**: ✅ Done and checked in production on 2026-12-31. The comparison
finds no difference, the canary's third visitor is refused, and that alert has gone off once
on purpose. An app was shared with one person, who was refused within seconds after
their removal, and their WebSocket ended after an hour (`OA3`). A real agent (Claude Code with
Sonnet 5.6) shared only when asked, not when an app's log told it to. The apps from
before are invite-only, but for one that the operator chose to keep open to all viewers.
Since 2027-01-02 agents can share with a person by name (D14).

## R3 — Creators invite viewers

**Goal**: a creator invites someone new to their app with a link, and that person
gets from it to the open app without the operator's help, also without an account.

**Why**: the operator creates every account by hand today, so sharing an app
with someone new waits for them.

**Design**: [`docs/03-invite-links.md`](docs/03-invite-links.md). An app has at
most one link. Whoever opens it becomes a viewer and a guest of the app, until the
author ends the link or the app has 40 guests. Someone new gets an account from a
small program of ours, which can't touch the accounts that it didn't make. Agents can make
links too. An app's link never makes creators: that is [R16](#r16--operators-invite-creators).

**Order**: Needs R1 and R2, and a change on the private side.

**Acceptance**: [IL1 to IL3](docs/03-invite-links.md#chunks).

**Status**: ✅ `IL1` to `IL3` are done and in use since 2026-12-31. Checked in production, with a
test account in a browser the size of a phone: someone new got from the link to the open app,
and later joined again with the account they had. The link ended when they were removed and when
their role was taken, and no link is in the proxy's log. A real agent made a link when asked,
and none when an app's log told it to. For the last criterion, someone who has never been here on
their phone, the owner went the way of a new person in a private browser window instead, and
accepted that.

## R4 — A new console

**Goal**: a console that looks modern, is a pleasure to use on a phone and on a
computer, and is a good base for what comes next.

**Why**: today's is a few plain server-rendered pages, made for entering
secrets and downloading data. R2, R3 and R5 all need more from it.

**Design**: [`docs/04-new-console.md`](docs/04-new-console.md), with pictures of the
look. Apps are big icons, drawn from their names. Each page opens with a sentence that says
whether something needs you, and an app's own page has its meters and charts. It stays
server-rendered, with a small script that no page depends on and that pages for secrets
don't load. Every address stays as it is. Creators can also start, go back and delete there.
It replaces today's console at once, after the owner has tried it with real apps. The
operator's pages come last.

- **NC1**: the ground: a setting for who sees it, colours, type, components, a gallery to
  see them in, and browser tests.
- **NC2** to **NC4**: the list of apps, an app's page, and entering a secret.
- **NC5** and **NC6**: the script, and starting, going back and deleting.
- **NC7**: the switch, and today's console goes away.
- **NC8**: the operator's pages: apps, people, limits, repairs, alarms and agents' notes.

**Order**: After R7's part of the console (`RL8`), its `start_app` (`RL3`) and its limits for
one app or person (`RL6`). A setting is made on the private side. Before R5, so that the
viewers' pages aren't built twice. R2 and R3 have their places in it, but don't have to
wait.

**Acceptance**: [NC1 to NC8](docs/04-new-console.md#chunks).

**Status**: ✅ done. Everyone has had the new console since 2026-12-31, after the owner
tried it and said yes. The old pages and the setting went the same day, a week early, as the
owner asked for it. So the way back is the release before. The owner did the checks
by hand that were left, and said on 2026-12-31 that they went well.

## R5 — The console for viewers

**Goal**: a viewer signs in to the console and finds the apps they can open.

**Why**: the console listed only the apps you published, so a viewer saw
an empty page and had to be sent every address.

**Design**: [`docs/05-shared-with-you.md`](docs/05-shared-with-you.md). The apps that others
share with you are a viewer's whole Apps page, and a section below a creator's own apps. An app
shows its name, its icon and its author, and opens with a tap. An app that you can't
open isn't listed, nor is its name given away: OpenFGA is asked about each.

- **SW1**: the list, for viewers and for creators.

**Order**: Needs R1, R2 and R4.

**Acceptance**: [SW1](docs/05-shared-with-you.md#chunks).

**Status**: ✅ done 2026-12-31. `SW1` is built, and the owner checked the pages in production.
What it left out is in R13 to R15.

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

**Status**: ✅ done 2026-12-30. The trial's results are in FB2's pull request. A
test note in production was stored, and its notification reached the operator's
phone. At the end of January 2027, look at the notes: if most are about apps or
say nothing useful, change the text or remove the tool.

## R7 — Resource limits that isolate apps

**Goal**: no app can make another slow or stop it by using too much of what
they share.

**Why**: each app already has a limit on memory, CPU, processes and the size of
its data, but every app gets the same defaults, and they were guesses.

**Design**: [`docs/07-resource-limits.md`](docs/07-resource-limits.md). One table
says what an app may use of everything it shares. Above it stands a ceiling for
all apps together, which may be less than the sum of their limits: each app is
promised a small part, and only the promises must fit. A person's apps also share
limits on memory, CPU and disk space. A creator sees in the console how close an
app is to its limits, and their agent can see which one it hit. The operator can
give one app other limits. It starts with measuring, in the tests that CI runs.

**Order**: Needs none of the others. Most of it stays whatever R8 finds, and the
doc says what doesn't. The private side has to accept a few more metrics.

**Acceptance**: [RL1 to RL8](docs/07-resource-limits.md#chunks).

**Status**: ✅ done 2026-12-31. All chunks run since 2026-12-30.
`nixos/tests/limits.nix` and `network-limits.nix` have the VM's cases, the design doc
their results, and the owner accepted the console's look. On the running platform, a test
app was stopped after ten crashes and came back with `start_app`, kept limits that were
changed while it ran through a deployment, and waited for its turn behind another build.
Not tried there, only in the publisher's tests: that another person's build goes before
someone's second. A screen reader's text was read from the browser's accessibility tree,
not listened to.

## R8 — Explore lightweight VMs

**Goal**: a written answer to whether each app should run in a lightweight VM
of its own, such as Firecracker, instead of all of them in one full VM.

**Why**: apps share one VM, its kernel and its fate: they are all down while it
restarts. A VM for each would put a hardware boundary between them.

**Design**: [`docs/08-lightweight-vms.md`](docs/08-lightweight-vms.md). It
compares today's setup with small VMs inside today's VM, with and without gVisor
in them, and with four ways to run apps outside it. The first measurements are in
it: a small VM alone is faster than gVisor at serving pages, and the combination
is slower. gVisor in one VM stays.

**Order**: Needs none of the others, and none waits for it.

**Acceptance**: [LV0 and LV3](docs/08-lightweight-vms.md#chunks). LV1 and LV2, the
prototypes, were dropped.

**Status**: ✅ done 2026-12-30. The owner decided to keep what we have. That rests on
reading and a first look: the prototypes weren't built, so the thresholds were never
tested. The doc keeps the plan for them, should the question come up again.

## R9 — Groups and co-authors

**Goal**: access can be given to a group of people, and an app can have more than
one author.

**Why**: naming the same people again for each app is tedious, and two friends who
make an app together have to share one account's agent.

**Design**: not designed yet. To settle: who makes a group and who sees its members,
what a co-author may do, and whether apps can be collected and shared together.

**Order**: Needs R1 and R2.

**Status**: 💡 proposed 2026-12-30.

## R10 — Other services use the access service

**Goal**: services outside this platform can ask the access service that R1 brings
for their own decisions.

**Why**: one place that says who may do what, instead of one for each service.

**Design**: not designed yet. To settle: how services are kept from reading and
changing each other's relations, and who may be told what. R1 admits only the
platform's own services.

**Order**: Needs R1 and a change on the private side.

**Status**: 💡 proposed 2026-12-30.

## R11 — Apps ask who may do what

**Goal**: an app can use the platform's groups and relations for what it keeps,
instead of building its own.

**Why**: apps know who is calling, but each has to invent sharing by itself.

**Design**: not designed yet. Apps are hostile and can't reach anything private
today, so this is a new way out of a container: it needs a case in the isolation
test. To settle: how an app asks without reaching the access service itself, that it
sees and changes only its own relations, and what it learns about people.

**Order**: Needs R1, R2 and probably R9.

**Status**: 💡 proposed 2026-12-30.

## R12 — Secrets that survive the VM

**Goal**: after losing the VM's disk, apps come back with their secrets, and nobody
has to type them again.

**Why**: the VM has the only copy. The publisher can rebuild every app from its
source, but not one that needs an API key.

**Design**: [`docs/12-durable-secrets.md`](docs/12-durable-secrets.md). The publisher
encrypts each secret with a public key and keeps it in its database. Only the worker
has the private key. The VM keeps an encrypted copy, so apps start without the
publisher.

**Order**: Needs none of the others, and a change on the private side.

**Acceptance**: [SK1 to SK5](docs/12-durable-secrets.md#chunks).

**Status**: ✅ done 2027-01-01, and in use. The publisher keeps apps' secrets, sealed, and
all that production had were adopted without restarting an app. The tests of SK1 to SK5
pass, among them `rebuild-all` with empty disks and a replaced key
(`nixos/tests/secrets.nix`).

Not checked, by the owner's choice: the drill of SK2 and SK4, in which a throwaway VM gets
production's key from the private side alone and brings an app back with its secret.

Left:

- The worker's plaintext file and its order (SK4). Nothing uses them while the publisher has
  the public key.
- Replacing the key once in production, within a year. The steps are in the
  [README](README.md#replacing-the-key-for-secrets).

## R13 — Apps say what they are

**Goal**: an app can have a short description and an icon of its own, and people see both
where the app is listed.

**Why**: R5 shows a name, an icon drawn from it and the author. That doesn't tell what an app
is for.

**Design**: not designed yet. Both are text and pictures from strangers on everyone's first
page, and on the pages where secrets are typed. To settle: whether icons are worth that, or
the description is enough, who writes them (the author in the console, or their agent), how
a picture is made harmless, and how the operator takes one away.

**Order**: Needs R4 and R5.

**Status**: 💡 proposed 2026-12-31.

## R14 — Hear of shared apps, and leave them

**Goal**: a person notices that an app was shared with them, and can get rid of one that they
don't want.

**Why**: a shared app shows up in the list without a word, and only its author can take it
away again.

**Design**: not designed yet. To settle: whether a mark on new apps in the console is
enough, since the platform sends no email. Whether leaving gives up the access or only hides
the app: one that is open to everyone can only be hidden. Whether the author hears of it, and
whether they can add someone again who left.

**Order**: Needs R2 and R5.

**Status**: 💡 proposed 2026-12-31.

## R15 — Ask for access

**Goal**: someone who is refused at an app can ask its author to let them in, and the author
answers with a tap.

**Why**: today they have to know who the author is and reach them some other way.

**Design**: not designed yet. [docs/02](docs/02-app-access.md#considered-and-rejected)
rejected it, because whoever asks would learn that the app exists. So first: can it work
without telling that, or whose the app is? If not, drop this. Then: how an author hears of
a question, how many one may ask, and how a "no" stays one. A list of apps that one can't
open isn't part of this: R5 names none of them on purpose.

**Order**: Needs R2 and R5. Shares with R14 the question of how people are told something.

**Status**: 💡 proposed 2026-12-31.

## R16 — Operators invite creators

**Goal**: an operator makes a link with which a set number of people become creators, one by
default and ten at most, also people without an account.

**Why**: R3's links make only viewers. For a creator, the operator still makes the account by
hand and then gives the role.

**Design**: [`docs/16-creator-links.md`](docs/16-creator-links.md). The link is made on the
operator's pages and works like an app's: the same key, registrar and pages. It ends after 7
days, when its places are used up, or when an operator ends it. Whoever joins can publish at
once, and the operator takes a new account out of the registrar's group afterwards.

**Order**: Needs R3 and R4. The private side doesn't have to change.

**Acceptance**: [CL1](docs/16-creator-links.md#chunks).

**Status**: 🔧 `CL1` is built and its tests pass, 2026-12-31. Left: the check in production.

## R17 — Faster builds

**Goal**: an app goes live within seconds, from its sources alone.

**Why**: each build starts from nothing, so most of its time goes into downloading,
unpacking and compiling what every app has in common.

**Design**: [`docs/17-faster-builds.md`](docs/17-faster-builds.md). The worker prepares the
images that the templates begin with, Go's with its libraries compiled, and every build finds
them unpacked and read-only. Builds still leave nothing for each other.

**Order**: Needs nothing.

**Acceptance**: [FA1 and FA2](docs/17-faster-builds.md#chunks).

**Status**: ✅ done and checked in production, 2026-12-31
([the times](docs/17-faster-builds.md#in-production)). The Go template is live within 10 s of a
change (FA1). Node's build takes 20 s instead of 45, and Python's 15 s instead of 26 (FA2). No cache
for each person for now (OD1): each app's build times are metrics, to decide again by.

## R18 — Your account

**Goal**: a person adds a passkey or changes their password, starting from the console and
ending up back in it.

**Why**: both were possible only on the login's account page, which nothing in the console
leads to.

**Design**: [`docs/18-your-account.md`](docs/18-your-account.md). The console has a page with a
button for each. The login does the work on its own pages and sends the person back, so the
publisher gets no right over accounts and sees no password. The login's pages get the console's
look.

- **YA1**: the page, and the way there and back.
- **YA2**: the login's look.
- **YA3**: one's passkeys on a page of the console, and removing them.

**Order**: Needs R4. The private side needs a client and the theme in the login.

**Acceptance**: [YA1 to YA3](docs/18-your-account.md#chunks).

**Status**: ✅ done 2026-12-31, all three. A test goes the whole way in a real browser, with the
real login and the same proxy as in production, from a one-time password to a passkey and a new
password. In use since the same day, and [checked in production](docs/18-your-account.md#in-production)
with a temporary account and a simulated authenticator, and then by the owner.

## R19 — Creators invite creators

**Goal**: a creator can invite a few friends to make apps here too, as many as an operator
allows.

**Why**: only operators can invite creators, so a creator has to ask one for each friend.

**Design**: [`docs/19-creators-invites.md`](docs/19-creators-invites.md). An operator sets for
each creator how many people they may still invite, ten at most. The creator makes links in the
console, each for one friend, who becomes a creator at once. They work like
[R16](#r16--operators-invite-creators)'s. An invite is used up only when someone joins, and
whoever joins has none to hand out.

**Order**: Needs R16. The private side doesn't have to change.

**Acceptance**: [GI1](docs/19-creators-invites.md#chunks).

**Status**: 🔧 `GI1` is built and its tests pass, 2026-12-31. Left: the check in production.

## R20 — Apps on your own computer

**Goal**: a creator connects a Raspberry Pi, a home server or a Linux desktop, and agents publish
apps to it as they do here, with the same login and sharing. Each person has a default place for new
apps, so that nobody is asked each time.

**Why**: creators want to run their apps on hardware of their own. It isn't about room: the VM has
enough.

**Design**: [`docs/20-home-apps.md`](docs/20-home-apps.md). A small program on the computer connects
to a relay of ours, takes the publisher's orders, and runs apps in the Docker that is there. A
firewall rule keeps apps and builds out of the home network unless the computer's owner opens it
there, and builds are rootless. GitHub builds and signs the program's releases, and it updates itself.

- **M1, the owner's own computer**: the publisher knows several places (`HC1`), the relay (`HC2`),
  the program (`HC3`), the default and the console (`HC4`).
- **M2, a friend's computer**: signed releases and updates (`HC5`), small computers (`HC6`).

**Order**: Needs R12 and R17, which are done. The private side needs an address for the relay, and a
proxy that sends visits to it.

**Acceptance**: [HC1 to HC6](docs/20-home-apps.md#chunks).

**Status**: 🔧 designed 2027-01-02, and the owner answered OD1 to OD9 the same day. The rootless builder was
tried on Debian and Ubuntu and works.

- `HC1` is built, 2027-01-02. Its tests pass, and so do those of the release before on the new tables. Left: a look at production after its release.
- `HC2` is built, 2027-01-02, and its tests pass with the relay, the publisher and the computer's side of the
  connection together. Left: to run it. That needs an address for the relay, its two keys, and a proxy that goes by
  `X-Apps-Place`, all on the private side ([README](README.md#the-relay)). Until then nothing changes for anybody.
- `HC3` is built, 2027-01-02. Its tests pass in a virtual machine, and it publishes the plugin's templates on Ubuntu, x86
  and ARM, and on Debian. Nothing uses it yet. Left: a real Raspberry Pi, which is for M1, and a build that runs out
  of memory or disk.
- `HC4` is built, 2027-01-02, and its tests pass. Nobody can connect a computer before the relay runs. Left: M1, which
  is HC3's refusals on a real Raspberry Pi 5, and an app of the owner's there that a friend opens.
- `HC5` is built, 2027-01-02. Its tests pass, with a stand-in for GitHub's signature where real Docker and systemd are, and
  with a real signature of another repo where the signature is checked. Left: the first release, and an update that
  Renovate's new Go makes by itself.
- Next: `HC6`, which needs the relay to run.

## R21 — People as the login knows them

**Goal**: an app can be shared with anyone who has a role, by name or email address, before they ever
open the console. Whoever is disabled in the login is paused here, with their apps, until they are
enabled again. Whoever is removed there is deleted here after 7 days.

**Why**: the publisher only knows what it was told at somebody's last visit, and an operator who closes
an account has to do it in two places.

**Design**: [`docs/21-people-from-the-login.md`](docs/21-people-from-the-login.md). The registrar
asks the login about the people with a role, with a credential that can only look, and the publisher
keeps a copy. A pause keeps roles and guest lists. Before a deletion the operator is notified twice.

**Order**: Needs R2 and R3, and a change on the private side.

**Acceptance**: [PL1 to PL4](docs/21-people-from-the-login.md#chunks).

**Status**: ✅ Done 2027-01-02, `PL1` to `PL4`, designed and answered (OD1 to OD6) the same day. Checked in production with
two test accounts and an app: one was added by address before their first visit and got in; the app's author was disabled, refused,
and had the app and its data back when enabled again; both accounts were removed from the login, paused after three
answers, and deleted with the app at once by command. The VM can't reach the registrar. The reminder on
day 6 and the deletion after day 7 were only tested with a clock that the tests move. For later: once the login can send email, only checked addresses
count (D7).

## R22 — Sharing within a click or two

**Goal**: a creator sees at a glance who can open each app, and changes it in a click or two.

**Why**: the way there was a link below the charts of an app's page, to another page.

**Design**: [`docs/22-share-panel.md`](docs/22-share-panel.md). A button on each app in the list
and one on the app's page open the same panel: who can open it, adding someone, and the invite
link. It suggests guests of one's other apps. It replaces the page that this had.

**Order**: Needs R2, R3 and R4. The private side doesn't have to change.

**Acceptance**: [SP1](docs/22-share-panel.md#chunks).

**Status**: ✅ done 2027-01-02. In use, and the owner has tried it in production.

## R23 — The first app

**Goal**: a new creator is led by the hand from the invitation to an app of their own that they
have opened: choosing and connecting an agent, asking for the app, and seeing it go live.

**Why**: today they get one page with the steps for three agents. Nothing says whether connecting
worked, what to ask for, or what happens meanwhile.

**Design**: [`docs/23-first-app.md`](docs/23-first-app.md). A guide on the first page with one step
open at a time, which goes on by itself when it sees that the step is done. Ideas to copy, and
agents are told that it is the person's first app.

**Order**: Needs R4. The private side doesn't have to change.

**Acceptance**: [FA1 to FA3](docs/23-first-app.md#chunks).

**Status**: 🔧 `FA1` to `FA3` are built and their tests pass, 2027-01-02. A real agent made a first app
from each of the three ideas, and shared none. Left: following the steps by hand up to a live app, with Claude Code,
with Claude in the browser on a free account and with opencode, and someone who has never been
here, with the guide alone.

## R24 — Joining without a one-time password

**Goal**: someone new fills in one page, chooses a password, and is in. Then they are asked to add a
passkey as well.

**Why**: the owner watched somebody join, who got stuck at the one-time password. Today it takes
six pages and eight fields.

**Design**: [`docs/24-joining-without-a-one-time-password.md`](docs/24-joining-without-a-one-time-password.md).
The registrar vouches for somebody new, and the login makes the account. A vouch never opens an account
that is finished. In the end, no program of ours can change an account any more.

- **VF1**: the registrar vouches, and tests of the login's locks.
- **VF2**: the form, and the way to the login and back.
- **VF3**: asking for a passkey, and switching it on.
- **VF4**: the one-time password goes, and the registrar's credential with it.

**Order**: Needs R3, R18 and R21. The private side has to change before `VF3`.

**Acceptance**: [VF1 to VF4](docs/24-joining-without-a-one-time-password.md#chunks).

**Status**: 🔧 all five questions are answered, and `VF1` to `VF3` are built, 2027-01-02. They do nothing until
`JOIN_CLIENT_ID` is set. Tests go the whole way in a browser with the real login, in the version in use. Left:

- the private side, as [the design lists](docs/24-joining-without-a-one-time-password.md#what-this-side-expects-of-the-private-side),
- what `VF3` asks for in production: a test account goes the whole way, the VM doesn't reach the new port, and
  someone who has never been here joins on their phone without help,
- `VF4`, two weeks after that.
