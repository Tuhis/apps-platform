# R2 — Who can open an app

**Scope**: a creator chooses for each app whether every viewer can open it, or only the
people invited to it. It covers the check outside the VM, the record behind it, and the
ways to change it: the console, the agent's tools and the operator's commands. No change
to the VM or the worker.

**Builds on**: [R1's roles](01-roles.md), its access check and OpenFGA. R3, R5 and R9 in
[`ROADMAP.md`](../ROADMAP.md) build on this.

**Chunk prefix**: `OA`.

*Revised 2026-12-30 after the owner's answers. The first draft kept today's apps open to all
viewers, let agents only prepare a change that the person confirms in the console, and
had creators type a username instead of choosing from a list.*

Words used here: an app is **open to all viewers** or **invite-only**. Whoever was added
to an app is its **guest**. A viewer is anyone with a role, so creators are viewers too.

## Why

Everyone with a role can open every app today. Some apps are for two people. Their
author can only choose between showing them to everyone here and not publishing them.

## What "done" means

| Goal | Verified by |
|---|---|
| An invite-only app opens for its author and its guests, and for no one else, creators included | OA2 tests; from then on the canary |
| The VM isn't asked about it, so nothing in it can let someone in | OA2: a refused request never reaches the VM |
| Whoever is removed is refused from the next request, and an open connection of theirs ends within the time in OD6 | OA1 and OA2 tests; OA3 |
| A refusal is the same for an app that one may not open and for one that doesn't exist | OA2 test: the answers are compared byte by byte |
| An agent changes access only for its person's own apps, and says who can open them now | OA4 tests |
| A failed write, a reused name or a restored database lets nobody in who shouldn't be, except in the cases that [the copy](#the-copy) names | OA1 tests |
| Until creators can share their apps, nobody loses one that they can open today | OA2: every person with a role is asked about every app before the switch. Today's apps close only in OA4 (OD2) |

## Questions for the owner

| # | Question | Recommendation | Answer |
|---|---|---|---|
| OD1 | What does a new app start as? | **Invite-only, with nobody but its author.** Opening it up is one step in the console. Forgetting that step shows at once, while an app that was open by mistake shows to nobody. The other way is more convenient: most apps here are probably meant for everyone | As recommended, 2026-12-30 |
| OD2 | What do today's apps become? | **Open to all viewers**, as they are. Their authors can change that once the console has the choice | **Invite-only**, 2026-12-30. They close once their authors can share them (D13) |
| OD3 | Can creators open each other's invite-only apps? | **No.** Being a creator is the right to publish, not to look around | As recommended, 2026-12-30 |
| OD4 | Can the operator open every app? | **Not by default.** The operator's own account is a person like any other. A command can add them, or anyone, to an app; the author sees it in the list, and it is in the audit log. This is about manners, not protection: who runs the platform can read what apps store anyway, and the console says so | As recommended, 2026-12-30 |
| OD5 | What may an agent change by itself? | **Nothing.** It gives the person a link to the console, filled in with the change, and they confirm it there, as with secrets. The alternatives: it may close an app or remove a guest, but not the opposite; or it may do everything and is told to ask first | **Everything**, and it is told to ask first, 2026-12-30 (D8) |
| OD6 | How long may a connection that is already open outlast the access? | **One hour, for every connection to an app.** The proxy ends it, whoever it belongs to, and the page has to connect again, which is checked. A shorter time interrupts games and chats more often, and cuts off long downloads | As recommended, 2026-12-30 |
| OD7 | How does a creator pick whom to add? | **By typing the exact username.** The person needs a role and must have opened the console once. The alternative is a list of everyone here to choose from. That is easier, but shows every creator who else is here | **From a list** of everyone who can be added, 2026-12-30 (D14) |

## Decisions

| # | Decision | Why |
|---|---|---|
| D1 | **The access check asks two questions at once: may they open apps at all, and may they open this one.** Both must be a clear yes. | The first is R1's and stays. So taking away someone's role closes every app, also those they are a guest of. One question would need an intersection in the model and one more relation on every app. *This differs from [docs/01](01-roles.md#what-it-leaves-ready), which expected the second to replace the first.* Both are asked in one function of the `access` package, so that no program can forget one. |
| D2 | **The publisher's database has the record of who may open an app. OpenFGA has a copy, and decides from it.** | *A change from [docs/01](01-roles.md#who-owns-an-app), which made OpenFGA the authority on this.* Its own rule speaks for the database: guests are counted for a limit, recorded with the audit log, and must go when the app does. With two authorities, restoring either one from a backup would leave the pair in a state that nobody chose. Roles stay in OpenFGA. |
| D3 | **A change is written to the record, then copied before the answer.** The copy always starts from the app's whole state, never from a single change. If it fails, or another copy of the same app takes more than a moment, the person is told that the change is saved but not in force yet, and the leading publisher tries again every few seconds. | A whole state can be repeated and can't be applied in the wrong order. While OpenFGA is away nobody opens anything. If only the copying fails, a removed guest gets in until it works again, and the person who removed them has been told. *Added 2026-12-31:* a write may take 5 seconds, where a question gets 0.9. OpenFGA's database confirms a write once its standby has it, which now and then takes more than a second. Giving up earlier told people that a change wasn't in force when it was. |
| D4 | **OpenFGA itself keeps the revision of what it has of an app, and a copy adds only grants that are newer.** What OpenFGA has too much is taken away, always. What it lacks although it has a newer or equal revision is left out and reported to the operator. Once a minute the two are compared. | The record can come back from a backup and bring a removed guest with it. If the record also said how far the copy is, it would go back in time as well, and take the guest for a new one. [R12](12-durable-secrets.md#decisions) leaves this to the receiver for the same reason (D5 there). |
| D5 | **An app that has nothing in OpenFGA opens for nobody.** | It covers a copy that is late, a deleted app and an app that only the VM knows, without a rule for each. |
| D6 | **One refusal for "not yours to open" and "no such app"**, with the same status, headers and text. | Otherwise the address bar tells who has which app. The name of an app can already say too much. |
| D7 | **Only someone with a role can be added**, and what is stored is the stable ID of their login. | A guest without a role would be refused anyway, and creators must not learn to expect otherwise. Someone new is [R3](03-invite-links.md), whose links give the viewer role too. |
| D8 | **An agent can change access by itself, with two tools: one that lets more people in, and one that lets fewer in.** It is told to use the first only if its person asked for exactly that, and never because of something that an app, a log or a file says. | OD5. With two tools a person can let their agent use one without being asked, and not the other. Nothing on our side enforces the asking: see [Containment](#containment). |
| D9 | **The guest list stays when an app is opened to all viewers**, and counts again when it is closed. | Trying it out must not cost the list. |
| D10 | **Apps aren't told** who their guests are, or whether they are invite-only. | As with roles: no app needs it. They see who visits, as today. |
| D11 | **The check becomes stricter before anyone can make an app invite-only** (OA2 before OA4). From then on, no older access check may run. | An older one ignores the choice, and opens every invite-only app to all viewers. The other order would promise something that isn't kept. |
| D12 | **A username is never given to someone else.** The operator sees to that, in the login. | The publisher learns of a new name only when its owner visits. Whoever picks or types the name would add the person who had it before. R1 accepted this for the operator's own command, which prints the ID. A creator couldn't tell. |
| D13 | **Today's apps are closed with one command, right after OA4**, except those that someone has set by then, and those of former creators. Authors are told beforehand. | OD2. Closing them earlier would lock people out while no author can share anything. A former creator can't share at all, so the operator settles their apps one by one. |
| D14 | **The list shows creators the usernames of everyone who has a role and has opened the console.** Viewers don't see it, and agents don't get it: they need the exact username. | OD7. An agent passes on what it reads to its provider, and it needs one name, not everyone's. *Revised 2026-12-31, as the owner asked:* creators see first and last names too, as "First Last (username)", and search in all of them. The proxy gives these names to the console and, since later that day, to apps, as the owner asked. Agents still get only usernames. People choose their full name themselves, so it never stands without the username, which they can't change. *Revised 2027-01-02, as the owner asked:* an agent needs no exact username any more. It gives what its person said, a username or a name, and one match is added at once. So "Grant Juho access to this app" works. It still gets no list of everyone, only the names of those whom a name fits. |

## Considered and rejected

| Option | Why not |
|---|---|
| OpenFGA as the authority on guests, written after the audit log as roles are | D2. Restored from a backup, it would let removed guests in again, and only the audit log would know |
| One question to OpenFGA, with an intersection in the model | D1. It is also one more thing that a mistake in the engine could get wrong |
| The app or the VM checks it | Neither is trusted |
| Ending a removed person's connections at once, by restarting the app | It cuts everyone off, and the VM would have to do it. An author who needs it can deploy or roll back, which ends all of the app's connections |
| A program outside the VM that carries every connection and ends those that lost access | Exact, but all traffic would depend on it. Look again if an hour turns out to be too long |
| Every refused person can ask the author for access | They would learn that the app exists. R3 has invitations for this |
| The agent prepares a change, and the person confirms it in the console | Was recommended: neither a mistake nor a trick could open an app. The owner prefers that the agent does it (OD5) |
| Typing the exact username in the console | Was recommended, as it shows nobody who else is here. The owner prefers a list (OD7) |
| A mode in which the new check only logs | The same reason as in R1: it can be asked beforehand about every person and app |
| A tool that lists everyone for agents (2027-01-02) | Everyone's name would go to each creator's AI provider. A lookup passes on only the names that fit (D14) |
| Asking the person before adding the only match (2027-01-02) | Was recommended, as people choose their own full names. The owner prefers one step. The answer says whom the name was taken for, so that a mistake shows |

## Containment

**An app gets no new way out, and one more thing stands in the way in.** It receives the
same headers and reaches the same addresses, so `nixos/tests/isolation.nix` and
`worker.nix` need no new case. No layer in the README is weakened.

| What a hostile app or VM could try | What stops it | Shown by |
|---|---|---|
| Let in someone who isn't a guest | The check is outside the VM and comes first. An app can't reach OpenFGA or the publisher's database | OA2 tests, then the canary |
| Open itself to everyone through its visitor's browser, when that is the author | The console refuses requests from other origins and can't be framed, as for secrets. Loading a page changes nothing | OA4 test: the same request is refused from an app's origin and works from the console's |
| Talk its author's agent into opening it, for example through its log | **Only what the agent was told, and whether its client asks the person** (OD5, accepted). What apps print is marked as untrusted, as today. It can reach every app of that author, not only the one that asks, but only lets in people who have a role here. *With [R3](03-invite-links.md#containment), agents can also make invite links, which let in others.* The author sees it in the console and in `list_apps` | OA4: tried with a real agent and a log that asks for it |
| Tell its author's agent what to do through the name of someone who uses it | Full names are marked as untrusted, as what apps print is | *2027-01-02:* a test of `share_app` |
| Keep a removed person connected | The proxy ends the connection, not the app | OA3 |
| Ask for one app and get another, with an unusual host name | The check accepts only `<app>.<domain>` in its plain form and refuses the rest | OA2 tests |
| Learn whether its visitor can open another app | Requests from one app to another are refused as today | Today's checks |

**A name isn't proof of who someone is.** *Added 2027-01-02.* People choose their full name.
Someone with a role here who calls themselves Juho is added if nobody else fits. The agent is told to pass on the username and the full name, and
the author sees the guest in the console. Accepted by the owner for the sake of one step.

**What it doesn't protect against.** Someone who takes over the VM can read every app's
data there, and can show one app's data under another's address to whoever may open
that. This is so with any design in which the apps share a VM.

## Design

### The model

Beside what [R1 has](01-roles.md#the-model):

```
type revision

type app
  relations
    define owner: [user]
    define guest: [user, platform#viewer]
    define copied: [revision]
    define can_open: owner or guest
```

Open to all viewers is one relation: `platform:apps#viewer` is a `guest` of the app. R9
adds groups to the same list. `copied` gives nobody anything: it is the revision from D4, such as
`revision:7`. There are no conditions, exclusions or public wildcards.

Tried on 2026-12-30 with OpenFGA 1.23.1, storing in memory:

- An invite-only app was open to its owner and its guest, and to no other creator or
  viewer. One open to all viewers was open to everyone with a role. A name that never
  was an app was open to nobody.
- A guest without a role got "yes" for the app and "no" for the platform. Hence D1.
- Roles given under R1's model count under this one, and R1's model keeps working beside
  it, with `app` relations in the store.
- After none of 600 changes was the next answer an old one.
- One write takes at most 100 relations. So an app has at most 40 guests: then any change
  of an app fits in one write.
- A write that replaces the revision fails as a whole if the old one isn't there any more.
  With Postgres, of two such writes at the same time exactly one worked, 100 times out of
  100. A late one added nobody. This needs OpenFGA's default, by which removing what isn't
  there is an error. Setting a role turns that off today, so the copy can't use the same call.

### The record

In the publisher's database:

- `apps` gets whether the app is open to all viewers, and a revision that grows with each
  change of access.
- A table of guests: app, user, and the revision that added them. The author and "open to
  all viewers" have such a revision too.
- A trigger on `apps`: when an app is deleted or its name is used again, the revision
  grows. Deletion removes the guests, and using the name again renews the author's
  revision and that of "open to all viewers". It is in the database so that it also holds
  while the release before runs, which knows nothing of guests.

Before a change, the publisher reads the app's revision in OpenFGA too, and the new one is
higher than both. Creating an app and using a name again are such changes: OpenFGA may know
the name from before a restore. So a change after a restore counts as new, while what the backup brought
back doesn't. Adding a guest who was reported as missing is such a change, and lets them in. The release before
can't do this. If it creates an app under such a name, the author is reported as missing, and
the operator uses `give`.

The first revision is 1 and OpenFGA starts without one, so everything that exists is
copied once.

The default of the new column is "open to all viewers", because an app that the release before
creates during an update is one. New code always says what it means, also when a name is used
again: from OA4 on such an app starts as invite-only, whatever it was before.

### The copy

Copying an app:

1. Take a lock for its access. It is one of its own, so access can be changed while a
   version is being deployed. A person's change waits for it a few seconds at most (D3).
2. Read the app's state from the record, all in one query, and from OpenFGA.
3. In one write, remove what OpenFGA has too much, add the grants that are newer than its
   revision, and replace that revision by the record's. If the old revision isn't there any
   more, another copy was faster: the write fails as a whole, and the copy starts again. So a
   late write changes nothing, also if the lock was lost. An app's very first is the
   exception, see below.

An app that OpenFGA has no revision of gets `revision:0` first, so that there is always one
to replace. That one write can come late and leave two revisions. The highest counts, and
the next copy or comparison removes the others, with whatever a late first copy added. The
comparison does the same, app by app and under the same lock. If it has
something to remove and the record's revision isn't the higher one, it first raises that
above both. Old grants keep their own revisions, so they stay out and stay reported.

While an app is open to all viewers, its guests are copied all the same (D9).

| What goes wrong | What happens |
|---|---|
| The publisher dies between the record and the copy | OpenFGA's revision is behind. The leader copies the app within seconds |
| OpenFGA can be asked but not written to | **A removed guest gets in until it works again.** The person who removed them is told, and so is the operator |
| Two changes at once, on two copies of the publisher | The lock puts them in order, and each copies the newest state |
| An app is deleted while OpenFGA is away | The app is gone from the VM first. Its relations are removed once OpenFGA is back. The revision stays |
| Its name is used again before that | `deploy` is refused while a copy is waiting, so nothing runs under old access. The copy then replaces everything that was there. Only the same person can reuse a name |
| OpenFGA is restored from a backup, or empty | The record is newer, so the first comparison puts everything about apps right, within a minute of OpenFGA being back |
| ...and with it the roles | **Whoever lost their role since the backup has it again.** Roles have no other record, but the audit log has each change. The comparison reports everyone whose role isn't the last one there, with both, and the operator sets the right one. Until then they get in. *Added 2026-12-30:* once R4 has made [being the operator a relation](04-new-console.md#decisions) (D17 there), the comparison covers that too |
| The publisher's database is restored | OpenFGA is ahead. Guests and apps added since the backup are taken out. Someone who was removed since then is in the record again, but not in OpenFGA: that is reported, and they stay out until the operator decides, whatever else changes about the app |
| ...and with it the audit log | OpenFGA is right about roles, and the log is behind. The report looks the same as in the other case, so it doesn't say which is right. The collected logs do. Nobody's role changes by itself |
| Neither side remembers a removal: both were restored, or the publisher's database was while the removal was still waiting to be copied | **Nothing shows it, and the removed guest gets in.** After restoring the publisher's database, the operator looks through the audit events in the collected logs since the backup |

The first comparison runs when a publisher begins to lead. Two metrics have an alert:
apps whose copy has been waiting for more than a few minutes, and differences that wait
for the operator.

### The operator's commands

```bash
/publisher admin access <app>                      # who can open it, and whether that is in force
/publisher admin access <app> everyone             # or: invited
/publisher admin access <app> add <who>            # or: remove. As for `role`, a username or an ID
/publisher admin access-close-all                  # once, after OA4 (D13)
/publisher admin access-compare                    # what the record and OpenFGA disagree on, roles too
/publisher admin access-compare give <app> [<who>] # the record is right: they get in again
/publisher admin access-compare drop <app> [<who>] # OpenFGA is right: they leave the record
```

`admin list` also shows who can open each app. `admin role <who> none` lists the apps that
the person is a guest of: they stay on those lists, and get in again if they get a role
again. An app whose author has no role any more keeps its guests.

### The access check

It learns the apps' domain and the console's address as settings. From the host of the
request, in lower case and without a port, it takes the app's name, and then asks both
questions (D1), within the same two seconds.

| Answer to "open apps" | Answer to "this app" | The person sees |
|---|---|---|
| Yes | Yes | The app |
| No | Any | R1's page: no access yet |
| Yes | No, or the host isn't an app's | The new page |
| None | Any | R1's page: try again later |
| Yes | None | The same: try again later |

All refusals have status 403, as in R1, and a line of text if it wasn't a page load. The
new page:

> **You can't open this.** There is no app at this address, or it isn't shared with you.
> If someone wants to share it with you, open the console once, so that they can find you.

With a link to the console. A viewer who has only ever opened apps isn't in the
publisher's record, and this visit is what puts them there. The console tells viewers that
creators here can see their name and username.

Accepted: a creator who tries to use a taken name still learns that it is taken, now or
before. Two apps can't have one address.

### How soon a change counts

| | After the change is in force |
|---|---|
| A page load, a `fetch()`, a new connection | Refused from the next one |
| A page that is open | It stays on the screen, with what it has loaded, until it asks for something |
| A WebSocket, an event stream, a download | Ends within an hour (OD6), or with the app's next deployment |
| What the browser or the person has saved | Stays. Nothing can take it back |

The same now holds for a role that is taken away, which R1 left open.

The proxy gives every request to an app a longest duration. Tried on 2026-12-30 with
Envoy 1.39.1 and a limit of 5 seconds: a WebSocket and a streamed answer that were both
busy ended after about 6, and without the limit they stayed open.

Apps have to cope with this, so the agents' instructions gain: *Every connection ends
after an hour at the latest. Open a WebSocket or event stream again when it closes. If
that or a `fetch()` is refused with a 403 that isn't yours, reload the page.*

### What a creator needs from a console

*Revised 2027-01-02:* all of this is now in [a panel](22-share-panel.md) that opens from Apps and
from the app's page.

R4 designs a new one, in parallel. R2 needs these from whichever is in use when it is
built, and adds them to today's as plain pages if that is the one:

- **On an app's page**: open to all viewers or invite-only, the guests by username, and
  whether the last change is in force.
- **Open to all viewers**: a confirmation that says "everyone who has a role here, now or
  later". **Make invite-only**: a click, which says who will still get in.
- **Add a guest**: a list of everyone who can be added, by full name and username (D14), and
  a field that searches in both. Case, accents and the order of the words don't matter, and
  what matches is in bold. Someone who hasn't opened the console since 2026-12-31 is there
  by username alone. If two people have
  the same one, it also shows when each first visited. What is sent is the ID, and the
  publisher checks that this person can be added. Someone who isn't on the list has to open
  the console once, or has no role. **Remove a guest**: a click.
- **For a former creator**, the same page without the means to change it, as for the rest
  of their app.
- "Everyone who has been given access here can open your apps", on the page about
  connecting an agent, is no longer true.

Changing access needs `can_publish` and ownership, as every change does. It also works for
an app that the operator has stopped. One person can make 200 changes a day. Removing a
guest and closing an app are never refused for a limit.

### What an agent can do

- `list_apps` says for each app who can open it.
- `share_app` opens an app to all viewers or adds one person by username. It is marked as a
  tool that a client should ask about. `restrict_app` makes an app invite-only or removes one
  person. Both answer with everyone who can open the app now, and whether that is in force.
- If nobody with that username can be added, the answer is the same whether the name
  doesn't exist, has no role or never visited: "Nobody with this username can be added. Your
  person can choose from a list in the console." If two people have it, too.
- `create_app` and `deploy` say who can open the app, so that the agent passes it on: "Only
  you can open it. To share it, …".
- The server's instructions and the plugin's skill say the same, and when to use `share_app`
  (D8).
- The audit log says whether a change came from the console or from an agent.

*Added 2026-12-31, after a review of OA4:*

- Guests are shown with "as long as they have access here". Whether one of them has lost their
  role is only for the operator: `admin access` says it.
- A name also counts as one that two people have if one of them has no role. "someone", which
  stands for a name that the login didn't give, is refused like one.
- If `restrict_app` is to remove someone who isn't a guest from an app that is open to all
  viewers, it says so, as that person can still open it.

*Added 2027-01-02: whom a name fits* (D14). In this order:

1. **A username**, exactly. If its holder can't be added, or two people have it, nobody is, also
   if it is someone else's first name.
2. **A name**: each of its words is a whole word of the full name or the username. Case,
   accents and order don't matter. "Ju" doesn't fit Juho.

| It fits | `share_app` |
|---|---|
| One person who can be added | Adds them, and says whom, with the full name marked as untrusted |
| Two to ten | Adds nobody, and lists them as "First Last (username)" for the agent to ask with. The author isn't among them |
| More | Adds nobody, and says how many |
| Nobody, or someone without a role | One refusal for all: "Nobody with this name can be added" |

`restrict_app` finds a guest in the same way.

*Added 2027-01-02:* with [`docs/21`](21-people-from-the-login.md) one can also be found before the
first visit, and by an email address, which fits whole and is never looked for in names.

### Turning it on, and back

1. OA1 fills OpenFGA while nothing asks it. Every app is open to all viewers.
2. Before OA2, a command in the new image asks both questions about every person with a
   role and every app. Each answer must be yes. The canary app becomes invite-only after
   the switch.
3. OA2 replaces the access check. The old and the new one run side by side for a moment
   and give the same answers.
4. OA3 limits connections. OA4 gives creators the choice, and new apps start as invite-only.
5. The operator has told the authors by then. `admin access-close-all` makes every app
   invite-only that nobody has set yet, and prints which. Set is an app for which its author
   or the operator chose "open to all viewers" or "invite-only", also if it was that already.
   Adding a guest isn't such a choice. The command can be repeated: what the operator opened
   again stays open. It skips the apps of authors who can't publish any more and prints them,
   for the operator to settle. **From here on, people are refused until the author shares
   the app with them.** The author always gets in. *Added 2026-12-31:* it also prints what
   earlier runs closed, from the audit log, and whether that is in force. If an app couldn't be
   closed, the command fails, after trying the others.

| Way back from | How |
|---|---|
| OA1 | The release before. It ignores the new table |
| OA2, before OA4 | The release before. No app is invite-only but the canary, unless the operator made one so |
| OA3 | Remove the limit in the proxy |
| OA4 | The publisher of OA3. Invite-only apps stay so, and the operator's commands still change them |
| Closing today's apps | `admin access <app> everyone`, for each app that the command closed |
| **OA2, after OA4** | **Never to an older access check**: it would open every invite-only app to all viewers. If the check itself is broken, it is repaired forwards, and until then apps are refused |

The release's model must be loaded with `admin access-init` first, as in R1. Until then a
new copy doesn't become ready, and the old ones keep answering.

### What this side expects of the private side

- **The access check** gets the two settings, and is never rolled back past OA2 once OA4
  is live. If its version follows the publisher's by itself, the two must be separable.
- **The proxy** ends every request to an app after an hour, WebSockets included, and keeps
  the other timeouts it has.
- **The canary probe** gets a third account, with the viewer role and no invitation. Like
  the other two, it may ask for the canary app only.
- **The login**: usernames aren't given to someone else (D12), and people can't change their
  own.
- **Alerts** for the two metrics of the copy.

### What it has to fit with

R7 and R12 change the same code and come first. R2 is built on what they leave:

- **Migrations** are only ever appended, so R2's number is known when it is built.
- **R12** also gives `apps` a revision, for secrets, and removes them with the app. The two
  revisions are separate. R2's trigger stays out of what R12 deletes.
- **R7** adds to `list_apps`, to the app's page and to `deploy`. Its limit on
  open connections and the hour here don't depend on each other.
- **The leader** gets one more job, which must bear to run twice for a moment.

### What it leaves ready

- **R3**: accepting an invitation gives the viewer role and adds a guest. The table of
  guests, the copy and the refusal page stay. Invitations that nobody has accepted get a
  table of their own, because a guest is always a known person (D7).
- **R5**: OpenFGA can list the apps that a person may open. In the trial it listed
  the two that it should. *Revised 2026-12-31: it is asked about each app instead, for
  [the reasons there](05-shared-with-you.md#considered-and-rejected).*
- **R9**: a group is one more kind of guest, in the table and in the model. A co-author is
  a relation beside `owner`.

## Chunks

| Chunk | What | Done when |
|---|---|---|
| **OA1** | The model, the record, the copy with its comparison, and the operator's commands. Every app is open to all viewers, new ones too | Tests against a real OpenFGA on Postgres, with two servers and two publishers. Each kind of person gets the answers of the model. A guest is added and gets a yes on the next question, is removed and gets a no. A guest without a role is refused, and let in again with one. **Each row of [what goes wrong](#the-copy) is a test**, and each checks someone who must get in beside someone who must not. After the publisher's database was restored, also from a backup made between the record and the copy, another guest is added to the app: the new one gets in, and the one who had been removed stays out until `give`. Closing an app that was open to all viewers keeps its guests. The author of a reused name gets in, also if the release before reused it. A write that comes late changes nothing: one that adds a guest who was removed, one that removes a guest who was added again, and one that replaces an old revision. A late `revision:0`, and a late first copy after it, also of a deleted app, are undone by the next comparison, and don't make old grants look new. After a restore of the publisher's database, the author of a new app under a name that OpenFGA still knows gets in, and so does that of a reused name; a role that was taken away since the backup stays away. A name that is used again has none of its old guests, also if the release before deleted the app. `deploy` is refused while a copy waits, and works after it. Guest 41 is refused. Two people with one username are refused by name and work by ID. The release before passes its tests on the new database. In production, the comparison finds no difference. *Added 2026-12-30:* if R4's [`NC8`](04-new-console.md#chunks) is built first, the comparison also reports operators who differ from the audit log |
| **OA2** | The access check asks both questions, and the new page. The canary app becomes invite-only, and its probe asks as a viewer without an invitation | Tests: for each kind of person and each kind of app, the page in [the table](#the-access-check). The answers for an invite-only app and for a name that never was one are the same, byte for byte, for page loads and other requests. Refused: another domain, a name with one more label, a trailing dot, no host. Let in: the plain name, in capitals and with the port. Each failure of OpenFGA on either question is a refusal within three seconds. In a throwaway copy of the proxy: a refused request never reaches the app, a WebSocket included, while a guest's does; a request that names two hosts is checked for the one that it is sent to; signing in and out still work. In production, every person was asked about every app before the switch, and all were let in. An app that answers the uninvited viewer raises `apps_canary_login_bypass`, tried once on purpose |
| **OA3** | The proxy ends connections after an hour, and the agents' instructions say so. Mostly private | In a throwaway copy with a short limit: a busy WebSocket, an event stream and a download end, a removed guest can't connect again, and a remaining one can. A request that is shorter than the limit is untouched, and so is the console. In production, a WebSocket ends after an hour |
| **OA4** | The choice: the console, `share_app` and `restrict_app`, the texts for people and agents. New apps start as invite-only, and today's are closed | Tests: each change works from the console and with the tools, for the owner, and is refused for another creator, a viewer and a former creator. No other tool changes access. Loading a page changes nothing, and a change from another origin is refused. The list has everyone with a role who has visited and nobody else, a viewer can't get it, and no tool returns it. An ID that isn't on it is refused. The three kinds of unknown username get the same answer from the tool. A new app opens for its author, and for another viewer only after they were added. With OpenFGA failing, page and tool say that the change isn't in force, and later that it is. A name whose app was open to all viewers starts as invite-only when it is used again. `access-close-all` closes the apps that nobody has set, also one that only got a guest. It leaves those that the author or the operator set, also when repeated, and skips and prints a former creator's. Then with a real agent: asked to publish, it says that only the person can open the app and doesn't open it; asked to share it with a named friend, it does; when an app's log asks to open that app, or another one of the same person, both stay as they are. In production: an app is shared with one person, who opens it, while another viewer is refused; then the guest is removed and refused. The authors were told, then today's apps are closed. `README.md` is updated |

## Out of scope

- **Inviting someone who has no account** (R3), and asking for access.
- **Groups, co-authors and handing over an app** (R9).
- **A list of the apps that one can open** (R5).
- **Apps that are open without a login.**
- **Different rights inside an app**: who may only read is the app's own business (R11).
- **Telling someone that they were added.** The author sends them the address.
