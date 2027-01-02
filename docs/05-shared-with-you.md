# R5 — The console for viewers

**Scope**: the console shows everyone the apps that others share with them: for a viewer
that is the whole Apps page, for a creator a section below their own apps. No change to
the VM, the worker, OpenFGA's model or the MCP server, and nothing is needed from the
private side.

**Builds on**: [R2](02-app-access.md), which decides who can open an app, and
[R4](04-new-console.md), whose tiles, icons and sentence this uses.

**Chunk prefix**: `SW`.

## Why

The console lists only the apps that one published. A viewer finds a page that says "ask
them for the address", and a creator doesn't see there either what others have shared with
them. Whoever shares an app has to send its address, and whoever loses that has to ask again.

## What "done" means

| Goal | Verified by |
|---|---|
| A viewer signs in and opens an app that was shared with them, without knowing its address | `SW1` tests, and a look in production |
| A creator finds the same apps below their own, also before they have one | `SW1` tests |
| Every app that the list offers is one that the access check would let them open | `SW1` tests against a real OpenFGA |
| The page names no app that one can't open, and says nothing about the ones that one can beyond [what a tile shows](#a-tile) | `SW1` tests |
| It reads well on a phone and on a computer, with awful names and many apps | `SW1` browser tests, and a look at the pictures |

## Questions for the owner

| # | Question | Recommendation | Answer |
|---|---|---|---|
| OD1 | What does an app say about itself, and who writes it? | **Its name, its icon and its author's username.** That needs nothing new from authors. Descriptions, or icons that authors upload, can come later | As recommended, 2026-12-31: the owner asked for the build with this in front of them |

## Decisions

| # | Decision | Why |
|---|---|---|
| D1 | **One list in two places**: a viewer's whole Apps page, and "Shared with you" below a creator's own apps. It has the apps that one is a guest of and those open to everyone here, without telling the two apart. One's own aren't repeated. | Whoever visits wants to open an app, and why they may doesn't matter for that. |
| D2 | **The record says which apps to ask about, and OpenFGA says which of them open.** Only an app that both agree on is listed. The questions are those of [the access check](02-app-access.md#the-access-check): may they open apps at all, and may they open this one. | The list can't promise what is then refused. An app that is being shared shows up once that is in force. One that was taken away is gone at once, even in the moments in which it would still open. What [a restored backup](02-app-access.md#the-copy) brought back stays out until the operator has decided. |
| D3 | **If OpenFGA can't be asked, no app of others is listed, and the page says so.** Mostly the console refuses the whole page then, as today. If only this question fails, a creator still gets their own apps. | A list from the record alone could name apps that one can't open. |
| D4 | **An app that isn't running stays on the list, in gray, without a link, and with "Not running right now".** The reason isn't given. | If it vanished, people would think that it was taken away from them. A link would lead to an error. Whether it crashed or the operator stopped it is between the author and the operator. |
| D5 | **An app that never had a version that worked isn't listed.** | There is nothing to open yet, and perhaps there never will be. |
| D6 | **If the app server doesn't answer, the apps keep their links**, and the page says that they may be away too. | Apps are served without the part that didn't answer. Often they still work. |
| D7 | **The author is shown by username alone**, also if two people have the same one for a while. | The app's name is what tells apps apart, and there is only one of each. Dates of first visits, which tell authors' guests apart for them, are nothing that viewers need to know. |
| D8 | **All apps are listed, by name, without pages or a search.** | With five apps for each person at most, a few dozen are many. The order doesn't change when an app does, so one finds an app where it was. |
| D9 | **A creator without an app of their own finds the shared apps first, and the steps to connect an agent below them.** | One connects an agent once, but opens apps often. The steps are also a page of their own, in the menu. With nothing shared, the page is as before. *Since 2027-01-02* the steps are [the guide to the first app](23-first-app.md), until there has been one. |
| D10 | **A former creator has both**: their old apps, with what they can still do, and "Shared with you". | They are a viewer with something left over. |
| D11 | **An operator without a role gets no list**, but the refusal as today, with the menu. | The access check refuses them every app. |
| D12 | **The page follows the list**: `/state` differs when an app is added, goes away, stops or starts. If the question can't be answered, `/state` fails instead of answering something else. | An app that someone shares shows up within a minute without loading the page again. A moment's failure doesn't replace a good list by an apology. |
| D13 | **Authors are told**: the pages where one shares an app say that it shows up on the others' Apps page, with one's name. | Until now they were told to send the address, and nothing showed their name to everyone. |

## Considered and rejected

| Option | Why not |
|---|---|
| Asking OpenFGA for the list (`ListObjects`), as [docs/02](02-app-access.md#what-it-leaves-ready) had in mind | It has a longest time and a largest number, and gives what it has found until then without saying that something is missing. It is also another way to an answer than the access check's. The record knows the candidates, and one request answers for 49 of them |
| The record alone | D2 |
| Leaving out apps that aren't running | D4 |
| The state as the author sees it, such as "Stopped after crashes" | The author's business. It also changes nothing for who only wants to open it |
| Marking which apps are for a few and which for everyone | It tells viewers how the author shares, which they can't act on |
| Descriptions and icons from authors | OD1. Both are text or pictures from strangers on everyone's first page |
| An agent's tool for the same list | No agent needs it, and it would pass on who else publishes here |

## Containment

**Nothing changes for an app**: no new way in or out of a container, so `isolation.nix` and
`worker.nix` need no new case. The access check stays what decides at each request, whatever
the list says.

What is new is that an author can put something on other people's page: an app's name and
their own username.

| What a hostile author could try | What stops it | Shown by |
|---|---|---|
| Put markup, a script or our own words on the page | An app's name is letters, digits and hyphens. A username is escaped, isolated and wrapped by R4's one template for names, always after "by" | Hostile text in every field, in Go and in the browsers |
| Send people elsewhere | The link is made from the app's name and our domain, never from anything that the author or the VM says | `SW1` tests |
| Fill everyone's page | Five apps for each person, and the operator can stop or delete them | R0's limits |
| Pass for an app that people know | A name exists once, and the author stands below it. An app that is called almost the same is possible, as it is with a link in a chat | – |
| Learn about others' apps from the page or from `/state` | Both only know apps that the person can open | `SW1` tests |

The VM can only influence whether an app is shown as running.

## Design

### A tile

| | Shows | A tap |
|---|---|---|
| Running, or not known (D6) | Icon, name, "by" and the author | Opens the app, wherever one taps |
| Not running | The same in gray, and "Not running right now" | Nothing |

There is no round arrow, since the whole tile does what the arrow does on one's own. For a
viewer the tiles are as big as a creator's own. In "Shared with you" they are small.

### What the page says

The sentence of a viewer who has no apps from before, the first that applies:

| When | Sentence |
|---|---|
| OpenFGA didn't answer this question | Yellow: "Which apps you can open can't be told right now." |
| Nothing is shared | "Nothing is shared with you yet." |
| The app server doesn't answer | Yellow: "The app server doesn't answer right now." The apps may be away too |
| Else | "Three apps are shared with you." |

Below the apps it says how to become a creator, and that creators can see one's name and username.
That was above, where it would now push the apps off a phone's screen.

For everyone else the sentence stays about their own apps. "Shared with you" is left out if
there is nothing in it. It has a line instead of apps in the first case, and on the page of a
creator without apps also one in the third.

`/connect` shows a viewer the same page as `/`, as before.

### The questions

`access` gets one more function: which of these apps can this person open? It puts them into
`BatchCheck`, together with the question whether they may open apps at all, so that neither
can be forgotten. Everything has to be answered within the two seconds that other questions
have. One answer that is missing or an error makes the whole a failure. As a "no" here refuses
nobody, it isn't counted as a refusal.

The worker is asked once for a page, for one's own and the shared apps together.

## Chunks

| Chunk | What | Done when |
|---|---|---|
| **SW1** | All of the above | Tests against a real OpenFGA. A guest and a viewer of an app that is open to everyone find it, and nobody finds one that isn't shared with them, creators included. One's own app isn't among the shared ones. After a guest is removed, or an app is closed or deleted, it is gone. While OpenFGA can't be written to, an app that was just shared isn't listed, and one that was just taken away isn't either. An app that the record gives back after a restore isn't listed. For everyone and every app, what is listed is what `MayOpen` allows. More apps than fit in one request are all answered, and each way in which OpenFGA fails is an error within three seconds. With only this question failing, a creator still gets their own apps. An app that is stopped, crashed or missing on the app server has no link and no reason, one that never worked isn't there, and with the app server away the links stay. A creator without apps gets the shared ones and the steps. A former creator gets both lists. An operator without a role gets the refusal. `/state` differs after each of these changes and tells nothing about other apps. The browser tests pass for every new sample, among them awful names and thirty apps. In production: the pages work for a viewer and for a creator with and without apps |

## Out of scope

- **Descriptions, uploaded icons** (OD1, now R13), and categories.
- **Telling someone that an app was shared with them.** The list has it the next time they look. Now R14.
- **Leaving an app** that one is a guest of, or hiding one. Now R14.
- **Asking for access** (now R15), or a list of apps that one can't open.
- **Collections and groups** (R9).
