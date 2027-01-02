# R4 — A new console

**Scope**: the look of the console, its pages and main flows, what it is built with, and
how it replaces today's. Creators can also start, go back and delete there, and the
operator gets pages for apps, people, limits and agents' notes. No change to the VM, the
worker or the MCP server.

**Builds on**: the [publisher](../README.md#the-publisher), its console as it is after
[R7's `RL8`](07-resource-limits.md#the-console), R7's `start_app` (`RL3`) and limits for
one app or person (`RL6`), and [R1's roles](01-roles.md). R2, R3 and
R5 in [`ROADMAP.md`](../ROADMAP.md) put their parts into it.

**Chunk prefix**: `NC`.

*Revised 2026-12-30 after the owner's answers. The first draft moved all pages to the new
look and then changed them one by one, and had neither actions nor pages for the operator.*

## Why

Today's console is a few plain pages, made for entering secrets and downloading data. R7
adds bars and charts, R2 and R3 need a place for sharing, and R5 brings people who never
publish anything. Added one by one to pages without a common look, each would invent its
own.

What people come for:

| Who | For what | Since |
|---|---|---|
| Creator | See whether my apps run, and what to do if one doesn't | Today, more with R7 |
| Creator, sent by their agent | Enter a secret, often on another device than the agent's | Today |
| Creator | Open one of my apps, download its data or a version's source | Today |
| Creator | Connect an agent | Today |
| Creator | See how close an app is to its limits, and when it hit one | R7 |
| Creator | See and change who can open an app; invite someone | R2, R3 |
| Viewer | Find an app that someone shared, and open it | R5 |
| Creator | Start a stopped app, go back to an older version, delete an app, without an agent at hand | New (OD5) |
| Former creator | Download what their apps kept | Today |
| Operator | Give someone a role, change limits, stop an app, read agents' notes | Today with commands; new here (OD6) |

Most of these take one look or one tap, and many happen on a phone.

## What "done" means

| Goal | Verified by |
|---|---|
| Every page works and reads well at 320 px and at 1,280 px, in light and dark | `NC1` browser tests on every page and state; the owner's look before the switch |
| Whether something is wrong is the first thing one reads, in words | `NC2` tests |
| Everything a person must be able to do works without scripts | `NC5`: the browser tests pass with scripts turned off |
| No page has a known accessibility fault, and every flow works with a keyboard and a screen reader | `NC1`: axe on every page and state; `NC7`: a pass by hand |
| Text from apps, their authors and the app server can't become markup or script | `NC1` to `NC8` tests with hostile text in every field, and the policy in [Containment](#containment) |
| Each of today's protections still holds | The tests listed in [Containment](#containment) |
| Links that agents have given keep working | `NC4` test |
| No app is deleted, stopped or changed by a page of an app, or by a tap too many | `NC6` and `NC8` tests |
| Only the operator gets the operator's pages, and hears of every change made there | `NC8` tests |
| A new page can be built from existing parts, and seen without a database | `NC1`: the gallery |

## Questions for the owner

| # | Question | Recommendation | Answer |
|---|---|---|---|
| OD1 | Which look? Three were drawn: a **home screen** with big icons, a **workbench** with a sidebar and tables, and a **headline** page whose colour follows the state | **The home screen, with the workbench's charts on an app's own page and the headline's plain sentences for problems.** With at most five apps for each person, tables stay mostly empty, and viewers can have the same page as creators | As recommended, 2026-12-30, and after a second round the look in [the reference images](#the-look) |
| OD2 | Which agents does the page about connecting one explain? | – | Claude Code, and Claude Desktop together with claude.ai, 2026-12-30. *Revised 2026-12-31:* opencode too, since the plugin now works there |
| OD3 | What is it built with? See [the comparison](#what-to-build-it-with) | **Server-rendered Go templates, as today, with one small script of our own.** No framework, and no build step | As recommended, 2026-12-30 |
| OD4 | Does it replace today's console at once, or page by page? | The new look on all pages at once, and then the pages one by one | **All at once**, 2026-12-30. Until then it is merged in steps that only chosen accounts see: first the owner, with real apps, then everyone (D14) |
| OD5 | Can people do more in it than today: start a stopped app, go back to an older version, delete an app? | Not in R4. Agents already go back and delete, and will start one with R7's `start_app` (`RL3`). Each of the three here is one more thing that a hostile page could try to set off | **All three**, 2026-12-30. To delete one, its name must be typed, as recommended |
| OD6 | Does the operator get pages in it: people, roles, limits, agents' notes? | No. The operator's commands can't be reached from outside. As web pages, a mistake in the console could give someone a role or stop everyone's apps | **Yes, all of it**, 2026-12-30, as the last part of R4, after the switch |
| OD7 | How are the operator's pages kept apart from the rest? | An address of their own, with a login that ends after an hour. A flaw in the console, or a browser left open, then couldn't act as the operator | **The same console, without another login**, 2026-12-30. [What that means](#what-od7-accepts) |
| OD8 | What stays a command, even so? | Making someone an operator, and recovery and setup: `rebuild-all`, `access-init`, and what R2 and R12 add of that kind | **Nothing: every operator action gets a page**, 2026-12-30. The commands stay beside the pages. Two things can't work as a page: `access-init`, since the console refuses everyone until the model is loaded, and making the first operator |

## Decisions

| # | Decision | Why |
|---|---|---|
| D1 | **Each page opens with a sentence that says how things are**: "All four apps are running." It gets a coloured panel only when something needs the person. [Which one wins](#the-sentence) is fixed. | One reads it before looking at anything else. A panel that is always there stops being noticed. |
| D2 | **An app's icon is drawn from its name**, by us, from fixed shapes and colours. | An app is found faster by a picture than by a word, and nothing is uploaded or fetched. Two apps can look alike, so the name always stands with the icon. |
| D3 | **The sentence, the states and the help are our own words**, chosen by a table in the code from what the worker reports. A state that the table doesn't know is shown as "Not known". | Else a new or false state from the VM would be put into the largest text on the page. |
| D4 | **All text from elsewhere goes through one template**, which isolates its direction, wraps it anywhere and says whose words they are. | One place to get right, and one to test. A name in a right-to-left script can't rearrange the sentence around it. |
| D5 | **The views are a package of their own**, `publisher/internal/console`. It gets plain structs and gives back HTML, and knows neither the database nor the worker. Routes, access and actions stay in `publisher`. | It can be shown and tested with invented data. Who may do what stays in one place. |
| D6 | **A gallery shows every page and component in every state**: `go run ./gallery` in `publisher/`, with invented data. It isn't in the image. | People and agents see what they change without a database, OpenFGA and a worker. The browser tests use the same pages. |
| D7 | **Scripts only improve a page that already works.** There is one file, without dependencies, for [six things](#the-script). | A script that fails or is blocked costs comfort, not function. |
| D8 | **The script never turns text into HTML.** It writes text, or loads the page again. The browser enforces it with [Trusted Types](https://developer.mozilla.org/en-US/docs/Web/API/Trusted_Types_API). | Updating parts of a page with HTML from the server is where such scripts usually go wrong. |
| D9 | **Pages where one types a secret load no script at all**, and their policy allows none. | Whatever happens to the script one day, it can't read a secret. It costs the "saving" animation. |
| D10 | **Two typefaces are served from here**: [Gabarito](https://github.com/naipefoundry/gabarito) for headings and names, [Figtree](https://github.com/erikdkennedy/figtree) for the rest. Together 52 KB, both under the SIL Open Font License, whose text is in the repo beside them. | They carry most of the look. Nothing is fetched from another site. Letters that they lack come from the system's own font. |
| D11 | **Fonts, styles and the script have a hash of their content in their address**, and may be cached for good. Pages still aren't. A copy of the publisher that gets a hash it doesn't know answers with its own file, not to be cached. | Else 52 KB of fonts load again with every page. During an update, two releases answer side by side. |
| D12 | **Times are shown in the person's own time zone if the script runs, and otherwise in UTC, with "UTC" beside them.** | The server doesn't know the zone. "Yesterday at 21:40" that is two hours off is worse than a UTC time that says so. |
| D13 | **Browser tests run with Playwright, in Chromium and WebKit**, as a job of their own that can't publish anything. | WebKit is what every iPhone uses. The usual Go libraries for this, chromedp and rod, drive only Chrome. Its packages come from npm, but never into the image. |
| D14 | **A setting says who gets the new console**: nobody, a list of login IDs, or everyone. The same addresses then show the new page if there is one, and today's if not. Routes, access and actions are the same code for both. After the switch, today's pages and the setting are removed. | OD4. Each step can be merged and deployed without anyone else seeing it, the owner tries it with real apps, and the way back is the setting. |
| D15 | **What can't be undone has a page of its own**, which says what will be lost. Deleting needs the app's name typed, and the server compares it. Going back needs one more tap. Starting needs none. | The page works without a script, and nothing is deleted by a tap too many. |
| D16 | **Actions here call the same functions as the agents' tools**, with the same checks, limits and audit log. | One place decides. An app that the operator stopped can't be started from here either. |
| D17 | **Being the operator is a relation of its own in OpenFGA**, `operator`, with the question `can_operate`. `publisher admin operator <who> on` or `off` writes it, and so does the operator's page about a person (OD8). It isn't a role: the operator also is a creator or a viewer, or neither. | It is asked at each request like the others. The command makes the first operator, and can always take the right away from anyone. Like a role, it has no other record than OpenFGA and the audit log, where its changes are an event of their own: as `role.changed` they would hide the person's last role. If OpenFGA is restored from a backup, a removed operator is one again, so [R2's comparison](02-app-access.md) reports operators who differ from the audit log, as it does for roles. |
| D18 | **The operator's pages load no script**, as those for secrets (D9). For everyone else, their addresses answer like ones that don't exist. For that, the console gets a route for every address that it doesn't know, which asks for the login and `can_open_apps`, and then says "not found". `/operator` asks `can_operate`, and after a no the same as that route. So someone without a role gets R1's refusal from both, which tells them what to do, and an operator without a role still gets in. | They show the most text from others, and can do the most. Today an unknown address gets the router's own 404 without either question, which would tell the two apart. *Revised 2026-12-31, as the owner asked:* they load the script like other pages, so that adding a guest works the same everywhere. The script is still our one file, can't make markup from text (D8), and is refused if it's anyone else's. What is given up: a flaw in that file could now do what an operator can. |
| D19 | **Every change on the operator's pages is recorded with the person who made it, and sent to the operator's phone** in the same transaction, as other notifications are. | With OD7, this is how someone else at work there is noticed. |
| D20 | **The operator's pages show no more than the commands do, and in one case less**: no data, source, secrets' names or logs of other people's apps. `rebuild-all` prints the names of secrets that an author must set again. The page only says which apps lost some, and how many. *Revised 2026-12-31:* in one case more: who among an app's guests came through its invite link, as the operator's phone was told already, and people's first and last names where one adds a guest, as creators see them (R2's D14). *Revised 2026-12-31, with [R16](16-creator-links.md):* and in another: a link for creators, to the operator who made it, while it has a place left (R16's D1 and D2). *Revised 2026-12-31, with [R19](19-creators-invites.md):* a person's page says who invited them and whom they invited, as the operator's phone was told already. | The operator can get at those in other ways, but one stolen session shouldn't. |

## The look

Drawn 2026-12-30 with invented apps and people. They are references for the look, not
exact to the pixel, and where they differ from the text, the text counts.

**The list of apps**: with a problem, all well, for a viewer, and with the app server away.

![The list of apps at phone and computer widths, light and dark](04-new-console/apps.png)

**One app's page**, for a day and for 30 days. "Who can open it" is R2's.

![One app's page at phone and computer widths, light and dark](04-new-console/app.png)

**Entering a secret, the page after it, and connecting an agent.**

![The page for a secret, its confirmation, and the page for connecting an agent](04-new-console/secret-and-agent.png)

**Starting, going back and deleting.**

![A stopped app, going back to a version and deleting an app](04-new-console/actions.png)

**The operator's pages**: apps, one app, people, a role, and agents' notes. Repairs, and
making someone an operator, are made of the same parts and aren't drawn.

![The operator's pages at phone and computer widths, light and dark](04-new-console/operator.png)

Known differences:

- "Shared with you" and the viewer's list come with R5, "Who can open it" with R2.
  Until then there is nothing in their place, not even an empty card. *2026-12-31: both are
  there. [docs/05](05-shared-with-you.md) has R5's.*
- The page for a secret doesn't claim that "your agent asked for it": anyone can make a
  link to it.
- "Good to know" keeps the line that everyone with access here can open one's apps, until
  R2 makes it untrue.
- The initials under "Who can open it" are only for people who were added one by one. For
  an app that is open to everyone, they would tell who else is here.
- The secret's field has a stronger edge than in the image.
- The page for deleting an app also says that the operator can bring its data back for 14
  days, as agents are told. In the image, all is gone at once.

## What to build it with

| | Go templates alone | **Templates and a little script** (OD3) | A framework with a build step |
|---|---|---|---|
| **UX** | Good pages, and with today's CSS also smooth changes between them. But times only in UTC, a build that finishes shows only after a reload, commands are copied by hand, and charts can't be read with a finger | All of that works. What it can't do well is a page that is an application of its own, such as an editor | Anything. The first page waits for the script, unless a second server renders it |
| **Supply chain** | Go's standard library | The same. The script is ours, and short enough to read in one go | React or Svelte with a bundler brings from dozens to hundreds of npm packages, whose code runs in the build and partly in the page where secrets are typed |
| **Content policy** | No script at all, as today | One own file, and none on pages for secrets (D9). Trusted Types for the rest | Own files too. But the framework itself writes HTML, so Trusted Types need an exception for it |
| **Build and tests on GitHub's runners** | As today | As today, and a job with browsers | Node in the image's build, a second lock file that decides what is published, and a JSON API that needs tests of its own |
| **Extending it** | One language, one way. Agents know both well | The same. Someone who adds a page needs no script | The most examples to copy from, but two languages, and every page is made twice: as an API and as a view |

The console has about fifteen pages that show things, and ten small forms. A framework pays off when
much changes on the screen without a new page, and here little does. If a later item needs
that, it can bring one for its page: the views get plain structs (D5), so an API could give
out the same.

## Considered and rejected

| Idea | Why not |
|---|---|
| The workbench look for everything | The most at a glance on a computer, but built for more apps than anyone has here, and more than a viewer needs to open one |
| The headline look for everything | One small problem colours the whole page, and the sentence pushes the apps off a phone's screen |
| [htmx](https://htmx.org) or a similar library | It lets attributes in the page load and insert HTML. That is what D8 rules out, and we need four small things |
| Parts of a page that update with HTML from the server | D8. The page loads again when something changed, which looks the same here |
| Icons that authors upload or their agents draw | Pictures from hostile people on the page where secrets are typed. R5 can ask again what an app says about itself |
| A switch in the page between the old and the new console | OD4. The setting of D14 is for trying it out, and goes away |
| Pages for the operator that a browser shows only after another login, or at another address | Recommended, but the owner chose the convenience (OD7). The pages are apart in the code, so it can still be done |
| Asking "are you sure?" with a script | It wouldn't be there without one, and doesn't say what will be lost |
| A new address for the console | Agents have given links to the old one |
| Comparing screenshots in CI pixel by pixel | They differ with each browser update. The tests ask what is on the page, and a person looks at the pictures |
| Tailwind or another CSS toolkit | A build step or a very large file, for one stylesheet |

## Containment

**Nothing changes for an app.** It gets no new way out, and it can't reach the console from
the VM today or after this. `isolation.nix` and `worker.nix` need no new case.

What changes is what the console's pages may load, and what can be done there. The policy
today, and after `NC5`:

| Part of the content policy | Today | Pages for secrets, and refusals | Other pages, the operator's too since 2026-12-31 (D18) |
|---|---|---|---|
| `default-src`, `frame-ancestors`, `base-uri` | `'none'` | The same | The same |
| `style-src`, `form-action` | `'self'` | The same | The same |
| `font-src` | nothing | `'self'` | `'self'` |
| `script-src`, `connect-src` | nothing | nothing | `'self'` |
| `require-trusted-types-for`, `trusted-types` | – | `'script'`, `'none'` | `'script'`, `'none'` |

No inline styles and scripts anywhere, also not by hash or nonce. Pictures are SVG in the
page.

Today's protections, from the code, and how each is kept:

| Protection today | Kept by | Shown by |
|---|---|---|
| The proxy signs people in. A request without its headers gets a 401 | Untouched. Only the files of D11 answer without a login, as the stylesheet does today | `TestConsoleIsPrivate`, extended to every route from the router's own list |
| Every route asks OpenFGA first, and needs a creator unless it is marked otherwise | The routes stay in `publisher` (D5). The new ones go through the same function | The tests of R1, for each kind of person |
| An app of someone else and one that doesn't exist get the same answer | Untouched, also for the address that the script asks | `TestConsoleIsPrivate`, with the new routes |
| Forms from other origins are refused (`http.CrossOriginProtection`) | It wraps the whole router, as today | `TestConsoleSecrets`: refused from another site and from an app's, works from here |
| The download of data starts only from the console or the address bar | Untouched | The same request from an app's page is refused, and works from here |
| The page can't be framed, may load nothing from elsewhere, and sends forms only home | The table above. The policy is set where pages are rendered, so none can lack it | Every page of the gallery and every refusal is checked for its exact policy |
| No page writes a role ([docs/01](01-roles.md), D8) | **Given up** with OD6. The checks below stand in its place | `NC8` tests |
| `nosniff`; pages aren't stored; no address is given to other sites (`Referrer-Policy`) | The same, except that the files of D11 may be cached | A test for the headers of pages, files and downloads |
| A page of another site that opens this one gets no hold of its window (`Cross-Origin-Opener-Policy`) | Untouched. It is set around the whole router, so also on the new pages and on the files of D11 | `TestEveryPageHasItsOwnWindow`, extended to every route |
| A secret is never shown, stored or logged here, and its size is limited while reading | The form and its handler keep doing what they do, with R12's change. No page gets the value, not even after an error | `TestConsoleSecrets`; `NC4` with the value searched for in every answer |
| Text from elsewhere is escaped, and what the app server said is marked as such | Go's `html/template`, and D4. No template marks text as safe HTML | Hostile text in every field of every page, in Go and in a real browser |
| A link can't put words on the page: a notice is one of two fixed sentences with a checked name | The page after saving asks the record what is set, and takes only the names from the address | The case in `TestConsoleIsPrivate`, moved to the new page |

What a hostile author or app could try with this change:

| Try | What stops it |
|---|---|
| Run a script in the console through a name, an error or a log line | Escaping first, then the policy: only our file runs. With D8 that file can't make markup from text |
| Look like the console: a name or message that reads as our words | Names of apps and secrets allow only a few characters. The rest is marked as someone else's words (D4), and never in the sentence (D3) |
| Put numbers from the VM into the drawing | Numbers are checked when they arrive (R7), and positions are computed from them, never copied |
| Start, go back or delete through the author's browser | The console refuses forms from other origins, can't be framed, and changes nothing when a page is only loaded. Shown for each action: refused from an app's origin, works from here |
| Become a creator or an operator, or get higher limits, through the operator's browser | The same, and only the operator's account may ask. An app can link the operator to a page, but the change is theirs to confirm |
| Fool the operator with a name or a note | A role goes to the login's ID, which stands on the page beside the name. Names and notes are marked as someone else's words (D4) |
| Break the layout with a very long word | It wraps anywhere, tested at 320 px |

### What OD7 accepts

- **Whoever uses the operator's signed-in browser is the operator**, for as long as that
  login lasts. They can give roles, change limits, and stop and delete apps.
- **A flaw in any page of the console** that lets someone else's script run could do the
  same while the operator visits it. Two things would have to fail for that: the escaping,
  and the policy that runs only our own file.

- **Whoever gets in can stay**: with OD8 they can make their own account an operator, and
  take the right from the others.

What limits it: every change is on the operator's phone within moments (D19), a new
operator first of all. `publisher admin operator <who> off` works whatever was done in the
pages, and counts from the next request (D17). What the pages show is little (D20). A deleted app's data is
kept for 14 days. What is left is the owner's decision, and a separate login can be added
without a new design of the pages.

A stolen npm package in the browser tests could make a test pass or print nonsense. It runs
in a job without secrets and without the right to publish, and the image is built without
it.

## Design

### The pages

| Address | Page | Today |
|---|---|---|
| `/` | The apps. For a viewer, the ones they can open (R5) | The same address |
| `/apps/<app>` | One app | The same |
| `/apps/<app>/secrets/<NAME>` | Enter or replace a secret. **This is the link that agents give** | The same |
| `/apps/<app>/secrets/<NAME>/saved` | What happened to it | New. It was a line on the app's page |
| `/apps/<app>/secrets/<NAME>/removed` | The same after removing it | New (2026-12-30: "saved" is the wrong word there) |
| `/apps/<app>/secrets/<NAME>/remove` | Asks once more before a secret is removed | New |
| `/apps/<app>/start` | Starts an app that was stopped after crashes. Only a form's target, on the app's page | New |
| `/apps/<app>/versions/<n>/go-back` | Go back to a version | New |
| `/apps/<app>/delete` | Delete an app | New |
| `/connect` | Connect an agent | The same |
| `/invites`, `/invites/<link>/end` | A creator's own invites ([R19](19-creators-invites.md)) | New |
| `/operator`, `/operator/apps/<app>`, `/operator/people`, `/operator/people/<ID>`, `/operator/links`, `/operator/creator-links` ([R16](16-creator-links.md)), `/operator/people/<ID>/invites` ([R19](19-creators-invites.md)), `/operator/repairs`, `/operator/alarms`, `/operator/notes` | The operator's pages, with a page below them for each change | New |
| `/apps/<app>/data`, `/apps/<app>/versions/<n>/source` | Downloads | The same |
| `/state`, `/apps/<app>/state` | A short text that differs when the page would. For the script | New |
| `/assets/<hash>/<file>` | D11 | New. `/console.css` is for the pages of an invite link only: they work without a login, so they load one file, whose address never changes and which names no fonts |
| `/join/<app>/<secret>`, and `/new` below it; `/joining` | What an invite link opens. For strangers too, so without the menu, and without a script but on `/joining`, which needs the login | From R3, in the new look since 2026-12-31 |
| `/apps/<app>/sharing`, and `/everyone` below it | Who can open the app: a guest is added or removed, and it is closed. Opening it to everyone has the second page, which says what that means. The app's invite link (R3) is there too *Since 2027-01-02* the first is the app's page with [a panel](22-share-panel.md) over it, which `/?share=<app>` opens on Apps | From R2, in the new look since 2026-12-31 |

The menu has two entries, Apps and Your agent, and a third for the operator: at the bottom on a phone, at the top on a
computer. A viewer has nothing to connect, so they get none. The round button with one's
initial opens the name one is signed in with, and signing out. It is a `<details>`, so it
needs no script.

On the list, an icon leads to the app's page, and the round arrow on it opens the app. An
app that is stopped has no arrow. For a viewer the whole tile opens the app, because there
is no page about it for them. The tile "One more" is there while the person may still
create one, and leads to Your agent.

On an app's page, from the top: name and **Open app**, the sentence if something is wrong,
the meters, the charts, who can open it (R2), secrets, versions, data, and deleting it. On a phone that is
long, but the order is by how often each is the reason to come.

### The sentence

The first that applies is the sentence. The next ones are single lines below it, at most
two, each with a link to its app.

| | What | Panel |
|---|---|---|
| 1 | The app server doesn't answer | Yellow |
| 2 | The operator has stopped an app | Red |
| 3 | An app is stopped after crashes, or isn't running and should be | Red |
| 4 | An app's first version didn't work, so there is nothing to open | Red |
| 5 | An app ran into a limit in the last 24 hours | Yellow |
| 6 | An app's newest version didn't work, and the one before runs | Yellow |
| 7 | One is close to a limit that apps share | Yellow |
| – | None of these | None: "All four apps are running." |

An app that is being built is no problem, so only its tile says so. Below the sentence
stands what to do, from the help texts of R7: mostly what to ask one's agent.

### The design system

One stylesheet, with everything below as custom properties at its top. Colours come in
pairs with `light-dark()` and follow the device.

| Token | Light | Dark | For |
|---|---|---|---|
| `--bg` | `#f1f2f4` | `#141416` | The page |
| `--card` | `#ffffff` | `#202024` | Cards, and the menu |
| `--ink` | `#17171a` | `#f4f4f5` | Text, and main buttons with `--card` or `--bg` on them |
| `--soft` | `#5f6068` | `#a5a6ae` | Second lines |
| `--line` | `#e2e3e7` | `#33343a` | Lines between rows, tracks of bars, quiet buttons |
| `--edge` | `#80818a` | `#7d7e88` | Edges of fields |
| `--warn` on `--warn-bg` | `#5c3b00` on `#ffe7a8` | `#ffd978` on `#4a3608` | Look at this |
| `--bad` on `--bad-bg` | `#8a1c10` on `#ffd9d3` | `#ffb4a8` on `#54201a` | Something is down |
| `--good` | `#14804a` | `#5cd394` | Dots and ticks only, never text |
| `--focus` | `#2563eb` | `#8ab4ff` | The ring around what has the focus |

Computed 2026-12-30: all text has a contrast of at least 4.8 to 1 on what it stands on, and
edges and marks at least 3 to 1. The colours for apps in charts are those of `RL8`. On the
new cards they can still be told apart with every common colour blindness, but four of the
five are below 3 to 1 on white. So names and numbers always stand beside them, as they do.

| | |
|---|---|
| **Type** | Gabarito for the sentence (34 px on a phone, 52 on a computer), names and headings (20 to 24). Figtree for text (16, second lines 14.5). The system's monospace font for what one copies |
| **Space** | Steps of 4 px. 16 at a phone's edges, 14 to 16 between cards, 20 to 26 in them. At most 1,120 px wide |
| **Shape** | Cards 26 px round, icons 24 % of their size, buttons entirely |
| **Touch** | At least 44 by 44 px for everything one can press |
| **Motion** | Pages fade into each other with the browser's own [view transitions](https://developer.chrome.com/docs/web-platform/view-transitions/cross-document). Browsers without them just show the page. Off for those who ask for less motion |

**Components**, each a template with its struct and its place in the gallery: page frame
with menu, sentence with panel, line below it, icon, tile, card, row, meter, shared bar,
chart, button, field, steps, copyable text, someone else's words, confirmation.

The **icon** is a square of four cells. A hash of the name picks one of 12 sets of colours,
one of 7 arrangements of four shapes, and their turn. The hash is ours and stays, so an app
keeps its icon.

**States**, for every page:

| State | What one sees |
|---|---|
| Empty | What will be here and how it gets there. Someone's first visit to `/` shows Your agent's steps, not an empty grid |
| Loading | Pages come whole, so there are no skeletons. The button for a secret says beforehand that it can take half a minute |
| Under way | A build shows its step, and the page follows it |
| Partly known | With the app server away, the list still shows the apps, without colour and with "Not known", and old numbers with their age |
| Refused or failed | A sentence with the reason and whom to ask, then, marked, what the app server said |
| No access | R1's text, in the same frame. Without a menu for someone who has no role, since its entries would refuse them too |

### Entering a secret

It is the most important flow, so it fits on one phone screen: which app, which name, one
field, one button, and what one should know. The field shows what is typed, since a key is
pasted and one wants to see that all of it arrived. Password managers are told to keep out.

After saving, the browser is sent to the page that says how it went, so that loading again
sends nothing twice. It has one of three answers, and the third is the one from today:

1. Saved, and the app runs with it. Go back to your agent.
2. Saved, but the app doesn't have it yet (R12). Nothing to do.
3. The app didn't start with it, or it may not have been saved, with what the app server
   said. This one isn't redirected, since its text is kept nowhere.

Removing a secret asks once more, on a page of its own. Today one tap removes it.

*Added 2026-12-30, with `NC4`.* The page after saving takes what it says from the app server,
which adds answers for a secret that isn't set, an app that isn't running and an app server
that doesn't answer. "Running" is what the app server reports, so it isn't proof that the app
got through its last start: only the redirect after saving is.

*Added 2026-12-31, with R12's `SK3`.* A secret that is saved here can be ahead of the app, so
the page says which of these is so: the app gets the change by itself, or only the operator can
settle it, or the app server doesn't answer. The same goes for one that was removed. A change
that was saved, and with which the app didn't start, isn't called one that didn't work.

### Starting, going back and deleting

They need a creator who owns the app, as every change does. A former creator doesn't see
them.

| | Offered | What happens |
|---|---|---|
| **Start it again** | In the red panel, when an app was stopped after crashes. Not when the operator stopped it | As `start_app`: the same version, and a new count of crashes. The panel says that it helps only if the cause was elsewhere |
| **Go back** | Beside each version that the app server can still run, but the one that runs | As `rollback`, with its limit of 50 a day. The page says that only the code goes back, and that what the app has saved stays |
| **Delete this app** | At the end of the app's page | As `delete_app`. The page says how much the app keeps, offers the data once more, and wants the name typed. While a version is being deployed it refuses, and says so |

After each, the browser is sent to a page that shows how things are now, from the record.

### The operator's pages

| Page | Shows | Can change |
|---|---|---|
| **Apps** | Every app with its owner, state and use, and those that only the app server knows. The sentence counts what is stopped | – |
| **One app** | Its limits, which of them are its own and since when, what it uses, and who can open it | Its limits; who can open it, on a page of its own with the forms that its author has; stop and release it; delete it, with the name typed. An app that only the app server knows can only be deleted |
| **Invite links** | The apps with an open one, since when and how many have joined, and who is joining now. Never a link itself: whoever has it can join | End one |
| **People** | Name, ID, role, first visit, number of apps. Whoever has no role comes first, and is the sentence | Their role, the limits for all their apps together, and whether they are an operator. That has a page of its own, which says what an operator can do, and wants their name typed |
| **Repairs** | What the record and the app server disagree on, and how far a rebuild is | `rebuild-all`. It goes on in the background. What it says about each app is stored with the run, also for one that was skipped or failed before it got a version, and the page shows the last run from there. It tells a run that was cut short from one that is under way, and then names those that it didn't reach. A version's number is stored with the run as soon as there is one, and how it ended comes from the record, as a deployment is seen through even if the run stops. "Interrupted" is only for an app that had no version yet. It also names the apps whose authors must set secrets again. Where the record and OpenFGA disagree on who may do what stands here too, and who is left out is let in or taken out one by one. Two pages below it ask what the access check would answer about everyone, and make the apps invite-only that are from before their authors could choose. A page below it is about the key that apps' secrets are sealed for: which is in use, by its ID, how many apps are sealed for which, and which apps differ from the app server or can't be settled. From there, `secrets-adopt`, `secrets-rekey` and `secrets-retire` |
| **Alarms** | What the VM's watch has raised and nobody has acknowledged, the newest first, with what the VM says as its words. Then those acknowledged lately, and when the daily drill last raised one | Acknowledge one, unless more of its kind came since the page was loaded; raise a test alarm |
| **Notes** | Agents' notes, the newest first, as someone else's words, with who, when and which app | Close and remove one |

They do what the commands do, through the same functions: the limits that the worker
refuses are refused here, and `none` warns that it takes copies away too. Someone who has a
role or is an operator but never visited is on the list with their ID alone. From `NC8` on,
`admin users` lists every operator too. For a new person who never
visited, **People** has a field for the ID of their login, as the command takes it. The page
to confirm says that nobody with this ID has been here yet. The commands all stay: the pages
are no help while the console is down.

*Revised 2026-12-31, on the owner's word that no command should lack a page:* `access`,
`access-compare`, `access-ask-all` and `access-close-all` of [R2](02-app-access.md), `invites`
and `invite-end` of [R3](03-invite-links.md), and the alarms got theirs. What a
restored backup has left out is settled one by one on **Repairs**; settling a whole app at once
stays with the command. Without a page are
`access-init` and making the first operator, as nobody can open these pages before both, and
`secrets-adopt` until R12 brings it. *Added 2026-12-31:* the same goes for R12's `secrets-rekey`
and `secrets-retire`. *Revised 2026-12-31, on the owner's word that these need pages too:* all three
have one now, below **Repairs**.

- The page tells what each step would do, and offers only what can work. Without
  `SECRETS_PUBLIC_KEY` it says so, and offers nothing.
- `secrets-adopt` and `secrets-rekey` go on in the background, as a rebuild does. What was said about
  each app is stored with the run, also with a command's, and a run that was cut short is told from
  one under way. For that, the run notes which connection holds the lock: a retirement, and the
  release before this one, take the same lock without a run.
- `secrets-retire` deletes for good, so its page wants the key's ID typed. If an app may still need the
  key, it names the app and the reason instead. A key that only the app server holds has no link to
  that page, as it may be the next one.
- The commands name the secrets that were replaced or given up. By D20 the page only says how many,
  and the log has the names. It doesn't quote why the app server refused either, as that can name one.

### The switch

1. `NC1` to `NC6` are merged one after another. Only the accounts in the setting see them:
   first none, then the owner.
2. The owner uses it with their own apps, on a phone and a computer, until they say so.
3. The setting becomes "everyone". Links, addresses and the database stay, so the way back
   is the setting.
4. A week later, `NC7` removes today's pages and the setting.

*Revised 2026-12-31: the owner tried it, said yes and had the old pages removed the same day,
before the pass by hand of `NC7`. From then on the way back is the release before. The pages
where an author chooses who can open an app (`OA4` of [R2](02-app-access.md)) came with the old
look, and have the new one since.*

The setting is made on the private side, like the others.

### The script

| | Without it |
|---|---|
| Times in the person's own zone (D12) | UTC |
| **Copy** beside commands | The button isn't there. The text can be selected |
| Following what changes: it asks `/state` every 5 seconds while something is under way and else every minute, only while the page is visible, and loads the page again if the answer differs. Never while a field has text in it | One loads the page again |
| Reading a chart: the value under the finger, the mouse or the arrow keys | The summary below each chart, and the table |
| Finding whom to add as a guest while one types, with what matches in bold *(added 2026-12-31)* | A **Search** button, and the server does the same. The people are then a list on the page. *Revised 2026-12-31, as the owner chose:* with the script, the list drops down from the field, and one tap on a person adds them. Enter only adds whom one has chosen with the arrow keys, or on a second press if there is just one, as phones have that key for being done with typing |
| Saying that a form takes longer than usual: after 0.7 seconds the words of the button that was pressed give way to a ring. The button keeps its size, so nothing on the page moves, and a quick answer changes nothing. Pressing it again within 10 seconds doesn't send the form twice | The browser shows that it is loading, as on the pages without a script (D9) |

*Added 2027-01-02:* Escape closes [the panel for sharing](22-share-panel.md), which has a link for that
without the script. There, the button that copies stands for the link, which is shown without it.

If asking fails three times, for example because the login has expired, it stops.

*Added 2026-12-31:* the last row. A change of who can open an app can take some seconds
([docs/02](02-app-access.md#decisions), D3), and until then nothing on the page said so.
While a form is under way, the page isn't loaded again for a change, which would drop its answer.

### Accessibility

[WCAG 2.2](https://www.w3.org/TR/WCAG22/), level AA. Beside the contrast and sizes above:

- The sentence is the page's heading, and the menu, the main part and the sections are
  marked as such. A link in front jumps past the menu.
- A state is never told by colour alone: the dot has a word beside it, and "stopped" also
  another shape. Icons are hidden from screen readers, since the name is there.
- Charts keep `RL8`'s summary and table.
- It works at 200 % text size and with forced colours.

### How R2, R3 and R5 fit in

They use what is here, so that nothing is built twice:

| Item | Its place | Made of |
|---|---|---|
| R2 | The card "Who can open it" on an app's page, with [what R2 needs](02-app-access.md#what-a-creator-needs-from-a-console): open to all viewers after a confirmation, invite-only, a guest chosen from a list or removed, and whether the last change is in force. Agents change it with their own tools, so there is no page for a link from them | Card, rows, list to choose from, confirmation |
| R3 | Inviting starts in the same card, below the people who are in. An invited person's first page is the frame with a sentence | The same |
| R5 | The list for viewers, and "Shared with you" below a creator's own apps. The tile takes a second line, here the author | The same tile and icon |

What they allow and what they say is theirs to decide. If R2 is built first, it adds plain
pages to today's console, and `NC3` takes them along.

### Tests

- **Go tests**, as today, ask the running publisher: who gets what, the headers, and that no
  value of a secret comes back.
- **Browser tests** open the gallery at 320, 390 and 1,280 px, in light and dark, with and
  without script. They check that nothing scrolls sideways, that axe finds nothing, that the
  browser reports nothing against the policy, and the flows with the keyboard alone.
  Pictures of all pages are kept with the run, for whoever reviews it.
- The browser job runs on GitHub's runners, only reads the repo, installs exactly what the
  lock file says without running packages' install scripts, and has to pass before an image
  is pushed. Renovate keeps the versions up to date.

## Chunks

[`RL8`](07-resource-limits.md#chunks), which they build on, is merged. Until the switch, the way back from
each is the setting of D14, and after it the release before. Only `NC8` changes what is
stored: a relation in OpenFGA, which gives nobody a right in older releases, and the results
of a rebuild, which they don't read. Today's list of roles would show the relation as a role,
so `NC7` makes it leave out relations that it doesn't know. The release before `NC8` then
shows the right roles. `NC8` changes the model, so `access-init` has to run in a new copy of its
release, which isn't ready until then, as in R1.

| Chunk | What | Done when |
|---|---|---|
| **NC1** | The ground: the setting, the package, the stylesheet with its tokens, fonts, files with a hash, the frame with the menu, the first components, the gallery and the browser tests. The refusals are the first pages made of it | With the setting empty, every page is the same as before, byte for byte. With one account in it, only that one gets the new pages, and today's where there is none yet. The browser tests pass in both browsers. Each row of [today's protections](#containment) has a test that fails when the protection is taken out, and runs for both consoles. Hostile text in every field shows as text. A page from one release loads its files from the other. The image has nothing from npm in it. `README.md` says how to look at the gallery |
| **NC2** | The list of apps, with icons and the sentence, and Your agent | Tests: for every row of [the sentence](#the-sentence), alone and with a worse one, the right one wins. Every state that the worker and the publisher know has words, and an unknown one shows as "Not known". An icon's drawing doesn't change between releases. An app that is stopped has no arrow. A former creator can still get at their apps. The steps for Claude Code, Claude Desktop and claude.ai were each followed with a real account, up to a published app |
| **NC3** | An app's page: meters, charts, versions, data | `RL8`'s criteria hold on the new page. A number that is close to its limit says so in words. An app without numbers, without versions and with the app server away each have their page. The download of data still can't be set off by an app's page |
| **NC4** | Entering, replacing and removing a secret, and the page after it | A link made by the release before opens the form, on a phone after signing in too. Each of the three answers is shown when it is true, and a made-up link to the page after saving claims nothing that isn't so. These pages load no script, and one put there on purpose doesn't run. The value is in no answer, log line or address. Removing takes two steps. The whole flow was done on a real phone, from an agent's link |
| **NC5** | The script | With scripts off, all earlier tests pass. With them on: a build's end shows within 10 seconds without a tap, and a page with text in a field never loads again by itself. Times are right in a zone with daylight saving. A chart can be read by finger and by keyboard. An attempt to write HTML from the script is refused by the browser |
| **NC6** | Starting, going back and deleting. Needs `RL3` | Tests, for each of the three: the owner can; another creator, a viewer, a former creator and someone without a role can't, and the answers for an app that doesn't exist are the same. A form from an app's origin is refused, and the same from here works. Loading a page changes nothing. An app that the operator stopped can't be started. A wrong, empty or differently spelled name deletes nothing, and the right one does. All count towards the same limits as the agent's, and are in the audit log |
| **NC7** | [The switch](#the-switch), then without today's pages | Before: every flow by hand on an iPhone and an Android phone, and with VoiceOver or NVDA, and the owner has said yes. After it: every address that the old console had still answers, for each kind of person. A week later, today's pages and the setting are gone, and so are their tests. `README.md` and the texts for agents are true again. A relation that isn't a role shows up neither in `admin users` nor in what `admin role` says |
| **NC8** | The operator's pages. Needs `RL6` | Tests: every address below `/operator` answers an operator. For everyone else it answers exactly as an address that doesn't exist, with the same status, headers and text: a 401 without a login, the same refusal while OpenFGA fails, "not found" for a creator and a viewer, R1's refusal for someone without a role, and the same for a method that the address doesn't have. Taking the relation away counts from the next request, by command and by page, and the command works after every other operator was removed. No agent's tool writes it. An operator without a role who never visited is on **People** and in `admin users`, and isn't shown as having a role. Every change of it is in the audit log. After OpenFGA is put back to an older state, the comparison reports an operator who was removed since, and one who was added. If `NC8` is built before R2's comparison, this moves to `OA1`. A rebuild that is started from the page goes on when the browser is closed, and can be started again after the publisher stopped in the middle. The page shows every app of the last run with its result: live again, still there, skipped, failed before and after it got a version, and secrets lost. After a stop in the middle it says that the run was cut short, with "not reached" for the apps after it. Stopped before the version was recorded, the app shows as "interrupted", and stopped after, with how that version ended. Each change does the same as its command, is recorded with the person's ID, and sends one notification. Each is refused from an app's origin and works from here. A role goes to the ID on the page, also when two people have the same name, and to an ID that was typed for someone who never visited. Hostile names and notes show as text. No page holds a secret's name, a log or a link to data or source. OpenFGA failing means a refusal for an operator too. In production, someone new gets a role from the owner's phone |

## Out of scope

- **What R2, R3 and R5 decide**: who may open what, invitations, and what an app says about
  itself.
- **A login of its own for the operator's pages** (OD7).
- **Publishing from the console.** Agents do that.
- **The login page, and the page that refuses to open an app.** The first is the private
  side's. The second is the access check's, a separate program: it can take over the colours
  later.
- **An app to install, and notifications.** The pages work from a phone's home screen.
- **Other languages than English.**
