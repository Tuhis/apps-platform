# R21 — People as the login knows them

**Scope**: the publisher learns from the login, Keycloak, what the people with a role here are
called, their email addresses, and who was disabled or removed. Today it knows only what the proxy
told it when somebody last opened the console. No change to the VM, the worker or OpenFGA's model.

**Builds on**: [R2's guests](02-app-access.md) and its list of whom one can add, and
[R3's registrar](03-invite-links.md#the-registrar), which alone has credentials for the login.

**Chunk prefix**: `PL`.

*Revised 2027-01-02 after the owner's answers. The first draft set the role of disabled and removed
people to `none` for good, deleted nothing, let only checked addresses count, and listed the
accounts of some groups.*

Words used here: someone is **paused** if they keep everything they have here but can use none of
it. **Gone** means that the login says that there is no account with their ID.

## Why

An author, or their agent, can only share an app with someone who has opened the console or joined
through a link. Names are as old as that person's last visit, and email addresses aren't known at
all, so "share it with juho@example.com" can't work. And an operator who closes an account does it in
two places: the login, and the role here. The owner asked for both on 2027-01-02.

## What "done" means

| Goal | Verified by |
|---|---|
| Someone with a role can be added before their first visit, by username, name or email address | `PL2` tests |
| A change in the login is known here within ten minutes | `PL2` test, and once in production |
| Whoever is disabled in the login can use nothing here, and their apps are shut down | `PL3` tests |
| Enabling them again brings back all that they had, without anyone doing more | `PL3` tests |
| Whoever is gone is paused, the operator is told, and after 7 days they, their apps and the data are deleted | `PL4` tests |
| A broken, partial or empty answer pauses and deletes nobody | `PL3` and `PL4` tests: each such answer beside a whole one that does |
| The publisher still has no credential for the login, and the new one can change nothing there | `PL1` tests |

## Questions for the owner

| # | Question | Recommendation | Answer |
|---|---|---|---|
| OD1 | A copy that is kept up to date, or a question to the login each time? | **A copy**, and one more look when a name fits nobody | **The copy**, 2027-01-02 (D1) |
| OD2 | May the publisher's database, and so its backups, have email addresses? | **Yes**, of people with a role only | **Yes**, 2027-01-02 (D3) |
| OD3 | Does an address count that the login hasn't checked? | **No.** The login sends no email, so somebody can enter another's address and be let in instead of them | **Yes, for now**, 2027-01-02 (D7). Only checked ones, once the login can send email |
| OD4 | What happens here to someone who is **disabled** in the login? | **Their role becomes `none`**, and the operator gives it back by hand | **They are paused**, 2027-01-02: no access while it lasts, and roles and places on guest lists are kept, so that enabling them is all it takes (D5) |
| OD5 | And to someone who is **removed** there? | **The same** | **Paused, and the operator gets a notification. After 7 days they are deleted**, 2027-01-02 (D8) |
| OD6 | And to their apps? | **They stay as they are** | **Shut down while their author is paused, not removed**, 2027-01-02 (D6). Deleted with their data when the author is (D8) |

## Decisions

| # | Decision | Why |
|---|---|---|
| D1 | **The leading publisher asks about everyone each five minutes, and keeps a copy.** If a name or address fits nobody, it asks once more, at most once a minute for all, and looks again. Without an answer it goes by what it has. | The console shows people on many pages, and our rules for names ([R2](02-app-access.md)) need everyone at hand: whole words, no accents, and whether a second person fits. |
| D2 | **The registrar asks the login, by ID, about the people whom the publisher names**: everyone with a role, and everyone who is paused. It has a credential of its own for this, which can look at accounts and change none. | The publisher can't reach the login and should stay so. By ID, "disabled" and "no such account" are two clear answers. *Listing groups was the first draft:* leaving a group looked like being removed, and operators are told to take accounts [out of a group](03-invite-links.md#containment) when they become creators. |
| D3 | **The publisher keeps only people who have a role**: ID, username, full name, address, whether that is checked, and the login's last answer. | It needs nobody else, and the login may have accounts that have nothing to do with this. |
| D4 | **The copy is apart from the record of who has visited.** | A first visit is noted and notified, and that must still happen. |
| D5 | **Pausing takes someone's roles out of OpenFGA, the operator's too, and the publisher's database remembers them.** When it ends, they get those back and no others. Places on guest lists, limits and invites stay untouched. It has events of its own in the audit log, not those of a changed role. | The access check asks OpenFGA for the role at each request, so every way in closes at once without a change to the check. A changed role would end links and take invites for good. What the operator sets meanwhile changes what is remembered. The comparison with the audit log ([R2](02-app-access.md#the-copy)) has to know a pause, or it reports each one. |
| D6 | **Their apps are shut down with a mark of its own, apart from the operator's "stopped".** When the pause ends, those run again that ran before. Code, versions, data and secrets stay. | Else enabling someone would also start an app that the operator had stopped for another reason. Guests can't open the app meanwhile. |
| D7 | **Any address counts for now, also an unchecked one, and a setting makes only checked ones count.** It is switched on once the login can send email. Addresses are only for finding people: neither the console, agents nor apps are told one. If two people have one, nobody is added. | OD3. The copy has whether an address is checked from the start, so nothing but the setting changes then. |
| D8 | **Whoever is gone is paused, the operator gets a notification with the name, the apps and the date, and after 7 days all of it is deleted**: role, places on guest lists, links, apps, their data, versions and secrets, and the person's name and address. A second notification comes a day before, and one when it is done. The ID and the audit log stay, and so do the apps' names, which nobody else gets. | OD5. There are no backups, so those 7 days are the only way back. An app's name that somebody else took would inherit its bookmarks. |
| D9 | **The operator can hold a deletion, or do it at once**, on the person's page and by command. If the login knows the ID again, as after a restore, it is off and the pause ends. A new account with the old username has another ID, and gets nothing of it. | Someone may want to fetch the data, or the account was removed by mistake. |
| D10 | **Disabled counts at once. Gone counts only after three answers in a row that say so**, over ten minutes. An answer in which nobody is found counts for nothing. If more than three people would be gone within a day, none of them is paused, and the operator is asked. Deleting needs a fresh answer too: without one it waits. | "Disabled" is something that the login says. "No such account" is also what a wrong address or a login restored from an old backup says, for everyone, and here it ends in deleting. |
| D11 | **The login can give nobody more than they had here.** | Whoever controls its answers could otherwise make creators. |
| D12 | **Without its settings all is as today.** | A release must work before the private side has the credential. |

## Considered and rejected

| Option | Why not |
|---|---|
| Asking the login at each use | Fresher, and no addresses in our database. But the login's search has other rules than ours, so we would ask for everyone anyway, and each page with names would wait for it |
| The proxy sends the address to the console in a header | It is known only after a visit, says nothing of who was disabled, and the proxy must keep it from apps |
| The login tells us of each change | As far as we know it needs an extension in the login, which R3 rejected, and a full look now and then all the same |
| The publisher has the credential | D2. It handles friends' files |
| A credential that sees only some groups | D2. Who is in which group would then decide whose apps are deleted |
| A pause as a relation in OpenFGA, which the access check subtracts | R2 keeps exclusions out of the model, and the check would have to change. Taking the role out does the same |

## Containment

**Nothing changes for an app**: no new way in or out of a container, so
`nixos/tests/isolation.nix` and `worker.nix` need no new case. The access check stays as it is.

| Attempt | What stops it | Shown by |
|---|---|---|
| Take over the publisher | It can ask about any ID, and so read those accounts. It can't change one | `PL1` |
| Take over the registrar | **It can do more than today**: read every account in the login, pause anyone, and have up to three people a day deleted. Pausing can be undone. Deleting takes 7 days and is announced twice. It can also say whose address is whose, and so get itself added when somebody shares by address. The answer names the username that was added, and the author sees the guest. It can't give a role | `PL3` and `PL4` tests, except for the address: **nothing stops that** |
| Enter somebody else's address in the login | **Nothing, for now** (OD3, accepted). Only people with a role here are found. If the other person has one too, two fit and nobody is added | `PL2` test |
| Keep an app running through a pause | The worker stops it, and is told again every half a minute, as for the operator's stop | `PL3` test |
| An agent is told something through a name | Names are marked as untrusted | `PL2` test |
| The VM reaches the registrar | The layers that keep it from everything private | `PL1`, from the VM |

## Design

**The registrar** takes a third order, `POST /people`, with IDs. For each it answers with the account,
or that there is none. If the login fails for one of them, the whole answer is an error, never a
part. It logs how many there are, and no names or addresses.

**The publisher** keeps the copy in a table and replaces it in one transaction. Whom one can add is
everyone in it who has a role, and, without the settings, as today. An address fits whole, in any
case, and is never looked for in the names that people chose.

| The login says | Here |
|---|---|
| Enabled | Nothing, or a pause ends: the roles come back, then the apps start |
| Disabled | Pause: the database remembers the roles, OpenFGA loses them, then the apps stop |
| No such account, three times | The same, and the 7 days begin |
| Nothing, or something else | Nothing changes, and no deletion is done |

*Revised 2027-01-02, with `PL3`:* the publisher also asks about, and keeps, everyone who has an app but no
role (D2, D3): an author whom the operator set to `none` may be disabled too, and then their apps
have to stop. Only an answer of the last 20 minutes begins or ends a pause, so a copy that came back from a
backup does neither. Whoever joins through a link just before a pause gets the role when it ends. A
version that waits for its turn when the pause begins fails, and has to be deployed again. The operator is
notified of each pause and its end.

*Revised 2027-01-02, with `PL4`:*

- Whoever the operator was asked about (D10) waits for the answer, each of them, also when a day has passed or only
  a few are left. Else answering for one would let the others through.
- The second notification comes a day before the deletion, and the deletion waits for that day. If the publisher was away on
  day 6, everything is later. Ending a hold begins that day anew.
- "At once" (D9) doesn't wait for the login's answer: the operator has decided. It still works only for someone
  who was found to be gone.
- Taking someone off another's guest list ends that app's invite link, as it does when the author removes
  them: they may know it.
- An answer that somebody waits for (D1) doesn't count as one of the three.
- The name stays in the audit log's messages, and in notifications that were sent. The worker keeps the apps' data for 14 more
  days, as for any deleted app, where only whoever runs the VM gets at it.
- If someone who was deleted comes back with the same ID, that is a first visit: notified, and with nothing.

*Added 2027-01-02, with `PL2`:* where the login tells of somebody who was never here, pages and
operators' commands have that name, and still say that they haven't been here. Whoever shares one
address or username with another is never added by it, also if one of the two is the author who asks.

Each step can be repeated, and the leader goes on with what is unfinished.

While someone is paused, their links let nobody in, as their author can't publish, and work again
after it. Joining through a link is refused for them. The console shows them as paused to operators, with
since when and why, and on guest lists nothing changes ("as long as they have access here").

Two metrics have an alert: the age of the last whole answer, and how many people wait for the
operator's decision (D10).

**The private side** makes the credential and the settings, and lets nothing but the publisher reach
the registrar, as today. Disabling stays the way to close an account for a while or for good: a deleted one frees
its username in the login ([R3](03-invite-links.md#containment)).

**Tried on 2027-01-02**, for `PL1`, with the version of the login that is in use. A client with the
role `view-users` of `realm-management`, and with that role as its only scope, asks about an ID:

| | The login answers |
|---|---|
| An account, in any group or none | 200, with `enabled` true or false |
| No such account | 404, "User not found" |
| Any ID, without the right to look | 403 |
| Any ID, with only the right to search (`query-users`) | 403 if there is such an account, and the same 404 if there isn't |
| A realm that isn't there | 404 too, but "Realm not found." |
| Changing, disabling, signing out or deleting an account, resetting its password, making one, its groups, settings, reading clients | 403 |

So only a 404 with that text means that somebody is gone. Before it asks about people, the registrar
looks at its credential's own account, which must be there.

## Chunks

| Chunk | What | Done when |
|---|---|---|
| **PL1** | The registrar's answer about people | Tests against a real Keycloak: enabled, disabled and missing accounts are told apart. The credential can't change, make or delete an account, each beside the same request by one who may. Without the right to look, or if the login fails for one ID, the answer is an error and nobody is missing. Without the publisher's key it is refused. From the VM it can't be reached |
| **PL2** | The copy, and finding people by it | Tests: someone with a role who never visited is added by username, name and address, and gets in; their first visit is still notified. Someone without a role isn't kept. Of two people with one address nobody is added. With the setting, an unchecked address finds nobody and a checked one does. A new name counts after the next answer, and a name that fits nobody causes one more question, once a minute at most. Without an answer, people are found as before. In production, someone is added before their first visit |
| **PL3** | The pause | Tests: someone disabled is refused by an app, `/mcp`, the console and a link, while another person still gets in. Their apps are down for guests too. Enabled again, they have the same role, guest places, limits, invites and links, an app that ran runs with its data, and one that the operator had stopped stays so. So for an operator. A role that was changed meanwhile is the one they get. The comparison reports no pause. The publisher dies after each step, and the next leader finishes it. In production, once with a test account |
| **PL4** | Who is gone | Tests, with a clock that can be moved: after three answers they are paused and notified; on day 6 comes the second notification and all is still there; after day 7 everything in D8 is deleted, and another person's app isn't. Each of these deletes nothing: two answers, an empty one, an error, four people at once, no fresh answer on day 7, an operator's hold. An ID that comes back is as before. A new account with the old username gets nothing. In production, once with a test account and app |

Each can be merged alone, in this order.

## Out of scope

- **Making, changing or disabling accounts from here.**
- **Roles from the login's groups** (D11).
- **Email from the platform**, and checking addresses ourselves.
- **Ending sessions in the login.** Here each request is checked.
- **Handing a paused person's apps to somebody else**: [R9](../ROADMAP.md#r9--groups-and-co-authors).
