# R4 — A new console

**Scope**: the look of the console, its pages and main flows, what it is built with, and
how it replaces today's. No change to the VM, the worker or the MCP server, and no new
right for anyone.

**Builds on**: the [publisher](../README.md#the-publisher), its console as it is after
[R7's `RL8`](07-resource-limits.md#the-console), and [R1's roles](01-roles.md). R2, R3 and
R5 in [`ROADMAP.md`](../ROADMAP.md) put their parts into it.

**Chunk prefix**: `NC`.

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
| Former creator | Download what their apps kept | Today |

Most of these take one look or one tap, and many happen on a phone.

## What "done" means

| Goal | Verified by |
|---|---|
| Every page works and reads well at 320 px and at 1,280 px, in light and dark | `NC1` browser tests on every page and state; the owner's look at each chunk |
| Whether something is wrong is the first thing one reads, in words | `NC2` tests |
| Everything a person must be able to do works without scripts | `NC5`: the browser tests pass with scripts turned off |
| No page has a known accessibility fault, and every flow works with a keyboard and a screen reader | `NC1`: axe on every page and state; `NC5`: a pass by hand |
| Text from apps, their authors and the app server can't become markup or script | `NC1` to `NC5` tests with hostile text in every field, and the policy in [Containment](#containment) |
| Each of today's protections still holds | The tests listed in [Containment](#containment) |
| Links that agents have given keep working | `NC4` test |
| A new page can be built from existing parts, and seen without a database | `NC1`: the gallery |

## Questions for the owner

| # | Question | Recommendation | Answer |
|---|---|---|---|
| OD1 | Which look? Three were drawn: a **home screen** with big icons, a **workbench** with a sidebar and tables, and a **headline** page whose colour follows the state | **The home screen, with the workbench's charts on an app's own page and the headline's plain sentences for problems.** With at most five apps for each person, tables stay mostly empty, and viewers can have the same page as creators | As recommended, 2026-12-30, and after a second round the look in [the reference images](#the-look) |
| OD2 | Which agents does the page about connecting one explain? | – | Claude Code, and Claude Desktop together with claude.ai, 2026-12-30 |
| OD3 | What is it built with? See [the comparison](#what-to-build-it-with) | **Server-rendered Go templates, as today, with one small script of our own.** No framework, and no build step | Open |
| OD4 | Does it replace today's console at once, or page by page? | **The new look comes to all pages at once, and then the pages get their new layout one by one.** Nobody sees two looks side by side, and each step is small enough to review and to undo | Open |
| OD5 | Can people do more in it than today: start a stopped app, go back to an older version, delete an app? | **Not in R4.** Agents already go back and delete, and will start one with R7's `start_app` (`RL3`). Each of the three here is one more thing that a hostile page could try to set off. Starting and going back would be handy on a phone, so the app's page has room for them later | Open |
| OD6 | Does the operator get pages in it: people, roles, limits, agents' notes? | **No.** The operator's commands can't be reached from outside. As web pages, a mistake in the console could give someone a role or stop everyone's apps | Open |

## Decisions

| # | Decision | Why |
|---|---|---|
| D1 | **Each page opens with a sentence that says how things are**: "All four apps are running." It gets a coloured panel only when something needs the person. [Which one wins](#the-sentence) is fixed. | One reads it before looking at anything else. A panel that is always there stops being noticed. |
| D2 | **An app's icon is drawn from its name**, by us, from fixed shapes and colours. | An app is found faster by a picture than by a word, and nothing is uploaded or fetched. Two apps can look alike, so the name always stands with the icon. |
| D3 | **The sentence, the states and the help are our own words**, chosen by a table in the code from what the worker reports. A state that the table doesn't know is shown as "Not known". | Else a new or false state from the VM would be put into the largest text on the page. |
| D4 | **All text from elsewhere goes through one template**, which isolates its direction, wraps it anywhere and says whose words they are. | One place to get right, and one to test. A name in a right-to-left script can't rearrange the sentence around it. |
| D5 | **The views are a package of their own**, `publisher/internal/console`. It gets plain structs and gives back HTML, and knows neither the database nor the worker. Routes, access and actions stay in `publisher`. | It can be shown and tested with invented data. Who may do what stays in one place. |
| D6 | **A gallery shows every page and component in every state**: `go run ./gallery` in `publisher/`, with invented data. It isn't in the image. | People and agents see what they change without a database, OpenFGA and a worker. The browser tests use the same pages. |
| D7 | **Scripts only improve a page that already works.** There is one file, without dependencies, for [four things](#the-script). | A script that fails or is blocked costs comfort, not function. |
| D8 | **The script never turns text into HTML.** It writes text, or loads the page again. The browser enforces it with [Trusted Types](https://developer.mozilla.org/en-US/docs/Web/API/Trusted_Types_API). | Updating parts of a page with HTML from the server is where such scripts usually go wrong. |
| D9 | **Pages where one types a secret load no script at all**, and their policy allows none. | Whatever happens to the script one day, it can't read a secret. It costs the "saving" animation. |
| D10 | **Two typefaces are served from here**: [Gabarito](https://github.com/naipefoundry/gabarito) for headings and names, [Figtree](https://github.com/erikdkennedy/figtree) for the rest. Together 52 KB, both under the SIL Open Font License, whose text is in the repo beside them. | They carry most of the look. Nothing is fetched from another site. Letters that they lack come from the system's own font. |
| D11 | **Fonts, styles and the script have a hash of their content in their address**, and may be cached for good. Pages still aren't. A copy that gets a hash it doesn't know answers with its own file, not to be cached. | Else 52 KB of fonts load again with every page. During an update, two releases answer side by side. |
| D12 | **Times are shown in the person's own time zone if the script runs, and otherwise in UTC, with "UTC" beside them.** | The server doesn't know the zone. "Yesterday at 21:40" that is two hours off is worse than a UTC time that says so. |
| D13 | **Browser tests run with Playwright, in Chromium and WebKit**, as a job of their own that can't publish anything. | WebKit is what every iPhone uses. The usual Go libraries for this, chromedp and rod, drive only Chrome. Its packages come from npm, but never into the image. |

## The look

Drawn 2026-12-30 with invented apps and people. They are references for the look, not
exact to the pixel, and where they differ from the text, the text counts.

**The list of apps**: with a problem, all well, for a viewer, and with the app server away.

![The list of apps at phone and computer widths, light and dark](04-new-console/apps.png)

**One app's page**, for a day and for 30 days. "Who can open it" is R2's.

![One app's page at phone and computer widths, light and dark](04-new-console/app.png)

**Entering a secret, the page after it, and connecting an agent.**

![The page for a secret, its confirmation, and the page for connecting an agent](04-new-console/secret-and-agent.png)

Known differences:

- "Shared with you" and the viewer's list come with R5, "Who can open it" with R2.
  Until then there is nothing in their place, not even an empty card.
- The page for a secret doesn't claim that "your agent asked for it": anyone can make a
  link to it.
- "Good to know" keeps the line that everyone with access here can open one's apps, until
  R2 makes it untrue.
- The initials under "Who can open it" are only for people who were added one by one. For
  an app that is open to everyone, they would tell who else is here.
- The secret's field has a stronger edge than in the image.

## What to build it with

| | Go templates alone | **Templates and a little script** (OD3) | A framework with a build step |
|---|---|---|---|
| **UX** | Good pages, and with today's CSS also smooth changes between them. But times only in UTC, a build that finishes shows only after a reload, commands are copied by hand, and charts can't be read with a finger | All of that works. What it can't do well is a page that is an application of its own, such as an editor | Anything. The first page waits for the script, unless a second server renders it |
| **Supply chain** | Go's standard library | The same. The script is ours, and short enough to read in one go | React or Svelte with a bundler brings from dozens to hundreds of npm packages, whose code runs in the build and partly in the page where secrets are typed |
| **Content policy** | No script at all, as today | One own file, and none on pages for secrets (D9). Trusted Types for the rest | Own files too. But the framework itself writes HTML, so Trusted Types need an exception for it |
| **Build and tests on GitHub's runners** | As today | As today, and a job with browsers | Node in the image's build, a second lock file that decides what is published, and a JSON API that needs tests of its own |
| **Extending it** | One language, one way. Agents know both well | The same. Someone who adds a page needs no script | The most examples to copy from, but two languages, and every page is made twice: as an API and as a view |

The console has about ten pages that show things, and four forms. A framework pays off when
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
| The old and the new console side by side, with a switch | Two of everything to keep safe, for a handful of people |
| A new address for the console | Agents have given links to the old one |
| Comparing screenshots in CI pixel by pixel | They differ with each browser update. The tests ask what is on the page, and a person looks at the pictures |
| Tailwind or another CSS toolkit | A build step or a very large file, for one stylesheet |

## Containment

**Nothing changes for an app.** It gets no new way out, and it can't reach the console from
the VM today or after this. `isolation.nix` and `worker.nix` need no new case.

What changes is what the console's pages may load. The policy today, and after `NC5`:

| Part of the content policy | Today | Pages for secrets and refusals | Other pages |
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
| `nosniff`; pages aren't stored; no address is given to other sites (`Referrer-Policy`) | The same, except that the files of D11 may be cached | A test for the headers of pages, files and downloads |
| A secret is never shown, stored or logged here, and its size is limited while reading | The form and its handler keep doing what they do, with R12's change. No page gets the value, not even after an error | `TestConsoleSecrets`; `NC4` with the value searched for in every answer |
| Text from elsewhere is escaped, and what the app server said is marked as such | Go's `html/template`, and D4. No template marks text as safe HTML | Hostile text in every field of every page, in Go and in a real browser |
| A link can't put words on the page: a notice is one of two fixed sentences with a checked name | The page after saving asks the record what is set, and takes only the names from the address | The case in `TestConsoleIsPrivate`, moved to the new page |

What a hostile author or app could try with this change:

| Try | What stops it |
|---|---|
| Run a script in the console through a name, an error or a log line | Escaping first, then the policy: only our file runs. With D8 that file can't make markup from text |
| Look like the console: a name or message that reads as our words | Names of apps and secrets allow only a few characters. The rest is marked as someone else's words (D4), and never in the sentence (D3) |
| Put numbers from the VM into the drawing | Numbers are checked when they arrive (R7), and positions are computed from them, never copied |
| Break the layout with a very long word | It wraps anywhere, tested at 320 px |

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
| `/apps/<app>/secrets/<NAME>/remove` | Asks once more before a secret is removed | New |
| `/connect` | Connect an agent | The same |
| `/apps/<app>/data`, `/apps/<app>/versions/<n>/source` | Downloads | The same |
| `/state`, `/apps/<app>/state` | A short text that differs when the page would. For the script | New |
| `/assets/<hash>/<file>` | D11 | New. `/console.css` stays for one release, for pages of the one before |

The menu has two entries, Apps and Your agent: at the bottom on a phone, at the top on a
computer. A viewer has nothing to connect, so they get none. The round button with one's
initial opens the name one is signed in with, and signing out. It is a `<details>`, so it
needs no script.

On the list, an icon leads to the app's page, and the round arrow on it opens the app. An
app that is stopped has no arrow. For a viewer the whole tile opens the app, because there
is no page about it for them. The tile "One more" is there while the person may still
create one, and leads to Your agent.

On an app's page, from the top: name and **Open app**, the sentence if something is wrong,
the meters, the charts, who can open it (R2), secrets, versions, data. On a phone that is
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
| No access | R1's text, in the same frame and without a menu |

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

### The script

| | Without it |
|---|---|
| Times in the person's own zone (D12) | UTC |
| **Copy** beside commands | The button isn't there. The text can be selected |
| Following what changes: it asks `/state` every 5 seconds while something is under way and else every minute, only while the page is visible, and loads the page again if the answer differs. Never while a field has text in it | One loads the page again |
| Reading a chart: the value under the finger, the mouse or the arrow keys | The summary below each chart, and the table |

If asking fails three times, for example because the login has expired, it stops.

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
| R2 | The card "Who can open it" on an app's page. The link that an agent gives for a change opens a page like the one for a secret: the change in one sentence, what it means, one button | Card, rows, field, confirmation |
| R3 | Inviting starts in the same card, below the people who are in. An invited person's first page is the frame with a sentence | The same |
| R5 | The list for viewers, and "Shared with you" below a creator's own apps. The tile takes a second line, here the author | The same tile and icon |

What they allow and what they say is theirs to decide. If R2 is built first, it adds plain
pages to today's console, and `NC1` and `NC3` take them along.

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

After [`RL8`](07-resource-limits.md#chunks) is merged. Each chunk ends with the owner
looking at it. The way back from each is the publisher's release before it: none changes
the database.

| Chunk | What | Done when |
|---|---|---|
| **NC1** | The ground: the package, the stylesheet with its tokens, fonts, files with a hash, the frame with the menu, the components that today's pages need, the gallery and the browser tests. All of today's pages move into it with the content they have | Every page and state of today is in the gallery, and the browser tests pass on all of them in both browsers. Each row of [today's protections](#containment) has a test that fails when the protection is taken out. Hostile text in every field shows as text. A page asked from one release loads its files from the other. All tests of `RL8` pass. The image has nothing from npm in it. `README.md` says how to look at the gallery |
| **NC2** | The list of apps, with icons and the sentence, and Your agent | Tests: for every row of [the sentence](#the-sentence), alone and with a worse one, the right one wins. Every state that the worker and the publisher know has words, and an unknown one shows as "Not known". An icon's drawing doesn't change between releases. An app that is stopped has no arrow. A former creator can still get at their apps. The steps for Claude Code, Claude Desktop and claude.ai were each followed with a real account, up to a published app |
| **NC3** | An app's page: meters, charts, versions, data | `RL8`'s criteria hold on the new page. A number that is close to its limit says so in words. An app without numbers, without versions and with the app server away each have their page. The download of data still can't be set off by an app's page |
| **NC4** | Entering, replacing and removing a secret, and the page after it | A link made by the release before opens the form, on a phone after signing in too. Each of the three answers is shown when it is true, and a made-up link to the page after saving claims nothing that isn't so. These pages load no script, and one put there on purpose doesn't run. The value is in no answer, log line or address. Removing takes two steps. The whole flow was done on a real phone, from an agent's link |
| **NC5** | The script | With scripts off, all earlier tests pass. With them on: a build's end shows within 10 seconds without a tap, and a page with text in a field never loads again by itself. Times are right in a zone with daylight saving. A chart can be read by finger and by keyboard. An attempt to write HTML from the script is refused by the browser. Then by hand: every flow on an iPhone and an Android phone, and with VoiceOver or NVDA |

## Out of scope

- **What R2, R3 and R5 decide**: who may open what, invitations, and what an app says about
  itself.
- **More things to do** in the console (OD5), and pages for the operator (OD6).
- **The login page, and the page that refuses to open an app.** The first is the private
  side's. The second is the access check's, a separate program: it can take over the colours
  later.
- **An app to install, and notifications.** The pages work from a phone's home screen.
- **Other languages than English.**
