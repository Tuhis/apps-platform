# R17 — Faster builds

**Scope**: how long a build takes in the VM, and what builds may find ready when they
begin. The worker, its builder image, the plugin's templates. No change to the
publisher, and nothing is needed from the private side.

**Builds on**: the sandbox for builds, `internal/worker/build.go`.

**Chunk prefix**: `FA`.

## Why

A build starts from nothing, in a sandbox that lives as long as it does. That is what keeps
one person's code from reaching another's app, and it is also what takes the time: each
build downloads a base image, unpacks it in gVisor, and compiles what others compiled before.

Measured 2026-12-31 with the builder under gVisor, 4 cores and 4 GB, on a busy machine and
without the VM's disk limits, one to four runs each:

| Template | Build | Of that |
|---|---|---|
| `python` | 34 to 41 s | Writing out the image 11 s, `pip install` 5 s |
| `node` | 54 to 66 s | Writing out the image 27 s, `npm install` 7 to 14 s |
| Go, compiled in the build | 124 to 143 s | `go build` 69 to 82 s |
| Go, with a prepared image that each build unpacks | 40 to 56 s | Unpacking 28 to 40 s |
| **Go, with the prepared image already unpacked** | **5 to 7 s** | `go build` 3 s |

An image from `scratch` with one program also has nearly nothing to write out.

## What "done" means

| Goal | Verified by |
|---|---|
| The Go template is built from its sources alone within 15 s in production | FA1, in production |
| An agent writes an ordinary Dockerfile, which also builds elsewhere | The template, with plain Docker |
| No build can change what the next one finds | `worker-toolchain` test |
| A build works without what was prepared, and nobody waits for the preparing | `worker-toolchain` test, and `TestPreparingMakesWay` |

## Questions for the owner

| # | Question | Recommendation | Answer |
|---|---|---|---|
| OD1 | Should each person also get a build cache of their own, limited in size? | **No, and do `FA2` now instead** *(updated 2026-12-31, after [measuring it](#a-cache-for-each-person-measured))*. With the base images prepared, a cache saves about 8 s more for Node and 4 s for Python, and only if no dependency changed. For that, a build that was taken over once, by a bad package for example, could leave files in that app's later builds, also after the package is gone. It also needs a limit, a way to empty it, and disk for every app. The first version of this row said that a cache doesn't shorten the writing out. It does, in part, but so does `FA2` | **No, not for now** (2026-12-31). [The metrics](#what-is-measured) are there to decide again |
| OD2 | May `FA2` begin before there are times from production? | **Yes** *(added 2026-12-31)*. It was to wait for them. Measured here, it takes 21 s off Node's builds and 12 s off Python's, first ones too, and keeps nothing of anyone's | **Yes** (2026-12-31) |

## Decisions

| # | Decision | Why |
|---|---|---|
| D1 | **Only the worker makes what builds share, from a source in this repo.** No build writes to it | A cache that builds write to would let one app plant code in another |
| D2 | **It is a layer on the builder's own image.** A build runs in a new container of that image | No new mount and no shared directory. Whatever a build does to its files ends with its container |
| D3 | **The worker prepares it in the sandbox that every build has**, and Docker unpacks only files, directories and links from it, below one directory | A public base image and public packages run there. They get no more trust than in a build |
| D4 | **It has BuildKit's state with the image unpacked**, not only the image. Large layers are mounted read-only, the small rest is copied | Unpacking 20,000 files in gVisor takes longer than all else together |
| D5 | **`FROM golang:1.27-alpine` means the prepared image**, and so do the names that the `node` and `python` templates begin with. The templates' Dockerfiles say which names those are, and Go's `go.mod` what is compiled. *Revised 2026-12-31 for `FA2`* | The Dockerfile stays an ordinary one. An app with another version is built as before |
| D6 | **It is tried with a build before any deployment gets it** | BuildKit has to accept a state that it finds, and every build would fail if it didn't |
| D7 | **A deployment ends the preparing**, which begins again later. It is made anew when the builder or the template changes, and after a week | Preparing takes minutes. The week is for updates of the image with that name |
| D8 | **The template writes its program to a directory of its own**, `/out/app` | To copy a file from `/`, BuildKit reads all of the image. That took 12 s |
| D9 | **The `static` template has a small server of its own, in Go**, built on the prepared image. *Added 2026-12-31* | busybox starts a process and a connection for each request, which is slow under gVisor, and its pages weren't compressed: [the numbers](#static-pages). It builds a second or two slower |
| D10 | **All images are in one prepared builder.** *Added 2026-12-31* | BuildKit has one state, and a Dockerfile may use two of them. The worker doesn't have to read a stranger's Dockerfile to choose. In return, one that can't be prepared holds up new versions of all: what was prepared before stays in use |
| D11 | **Images that apps run on are prepared with uncompressed layers**, so Node's and Python's, but not Go's. *Added 2026-12-31* | An app's image has them uncompressed, and each build would convert them: 7 s for Node. A Go app's image has nothing of Go's |
| D12 | **The worker measures each app's builds from the outside**, and keeps the times with the app. *Added 2026-12-31* | What a build prints is the app's word. The worker restarts with each update, and an app may be deployed once in a month |

## Considered and rejected

| Idea | Why not |
|---|---|
| The agent compiles, and uploads the program | As fast, but needs Go there, doesn't work with `put_files`, and a forgotten step puts an old program live without an error |
| A cache that all builds write to | See D1 |
| Publishing the prepared image in a registry | Each build would still download and unpack it |
| nginx, or static-web-server, for static pages | nginx was half as fast with small pages and faster with large ones, and is one more image to download at each build. static-web-server was slower than both |
| Publishing an image with our static server | It would build in about 3 s, but is one more thing to release and update |
| Making it when the VM's system is built | Nix would need every file by its hash, and a VM to run BuildKit in |

## A cache for each person, measured

Measured 2026-12-31 with prototypes in the builder's image, under gVisor with a build's usual
arguments, on a shared machine and without the VM's disk limits. From the start of the build until Docker
has the image, without the worker's checks. The app was deployed before, so Docker had the base
image's layers. Each is the median of three runs, with the range. The machine was busier for those marked \*.

| What a build finds | Node: code changed | Node: dependency changed | Python: code changed | Python: dependency changed | Kept |
|---|---|---|---|---|---|
| Nothing, as today | 45 s (45 to 46) | The same work | 27 s (23 to 30) | The same work | Nothing |
| `FA2` as Go's image is made | 27 s (26 to 32) | | 18 s (17 to 18) | | Nothing of anyone's |
| **`FA2` with uncompressed layers** | **24 s (22 to 25)** | **21 s (21 to 23)** | **15 s (14 to 16)** | **17 s (16 to 22)** | **Nothing of anyone's** |
| The same, and a cache of downloads | | 20 s (18 to 25) | | 17 s (16 to 18) | 8 MB, 2 MB |
| The same, and an exported cache (`type=local`) | 16 s (15 to 30) \* | 30 s (28 to 31) | 11 s (11 to 15) \* | 21 s (20 to 24) | 236 MB, 135 MB for each app |
| BuildKit's whole state, on a shared directory | 30 s (25 to 31) | 37 s (36 to 45) | 26 s (21 to 29) | 33 s (30 to 34) | 568 MB, 324 MB, and 25 to 40 MB more with each deployment |
| BuildKit's whole state, copied in and out as one file | 26 s (23 to 58) \* | | 17 s (16 to 21) \* | | 552 MB, 314 MB |

In the busier series, `FA2` with uncompressed layers took 24 s (19 to 26) and 16 s (14 to 20).

- **What a cache can still save is the install step**: about 11 s for `npm install` and 6 s for
  `pip install`. If a dependency changed, that step runs again, and the exported cache made the
  build slower, because writing it takes 3 to 6 s. That could be done after the deployment. Then a
  cache would save about 14 s for Node and 7 s for Python, by estimate.
- **Downloads are not what takes long**: `npm install` took as long with them there.
- **Preparing uncompressed layers** spares each build the conversion: "exporting layers" went
  from 7 s to 1 s for Node. Prepared each on their own, they took 0.65 GB for
  Node and 0.35 GB for Python.
- **What is left** is 4 to 6 s in which BuildKit writes the whole image out, also if it goes to
  `/dev/null`. The base image is nearly all of it. To leave it out, the worker would have to put
  layers that it knows into the archive itself, before `imagetar.go` checks it. Not tried.

### If the answer is yes

| Question | Proposal |
|---|---|
| Which kind | The exported cache, on top of `FA2`. The whole state is larger, slower and grows |
| Whose | One for each **app**. A person's apps would share little, and one bad build would reach them all |
| Kept from others | The worker picks the file by the app it deploys, never by what a build says, and gives it to that build's sandbox alone. No build shares a directory with another |
| Handling | One file that the worker never unpacks or reads, only copies in and out of the sandbox. Its content is as hostile as the build |
| Limit | The worker counts while it copies out, and beyond the limit deletes the cache and keeps none. That holds against any build, and needs no quota on a disk that has none. Nothing is evicted inside the file: each build writes it anew, with only what that build used |
| Disk | Counted as the app's, like its images (D7 of [`docs/07`](07-resource-limits.md)). When the person's space or the disk runs short, caches go first, and no deployment is refused for one |
| Emptying | With the app, after 7 days, when the builder or the prepared image changes, after a failed build, and by a button or tool: "build without the cache" |

What stays is that **a taken-over build can reach the same app's later ones**. Tried with the
prototype: a file was added to the layer of `pip install` in the exported cache, with all hashes
made right again. The next build, of other source, said `CACHED` and had the file in its image,
and so did the one after it. BuildKit checks that a layer has its hash, not that the step made it.
A signature by the worker wouldn't help, as it would sign what the sandbox gave it. Even without an
attack, `npm install` without a lock file would keep the version that it once got, also a bad one
that is gone from the registry.

Before it could be merged, `worker.nix` would need: an app's second build finds what its first left,
another app's build, of the same person and of another, doesn't, a cache over the limit is gone and
the deployment works, and nothing is left after emptying. The limit, the emptying and the separation
are designed here, not tried.

## Containment

What a hostile build could try is to leave something in what the next one starts from. The
container's own layer stops it (D2): the image isn't mounted, and Docker never writes to one.
`worker-toolchain` has a build that changes and deletes the toolchain's files. It gets what it
changed, the next build gets the original, and the image's files have the same hashes as before.

The way out of a build is the same as before: the preparing runs with the arguments of any
build (`buildArgs`), so the firewall and the limits hold, which `worker-secrets` tests.

A bad version of a package or image that the template names would be in every Go app that is
built from then on, until the next preparing. Without this, each would download the same bad
version itself. `go.sum` holds the packages fast. The base image's tag isn't, as in the other
templates.

BuildKit runs as before in gVisor, and nothing changes for an app that runs.

## Design

- `apps-build` in `nixos/packages.nix`: `prepare` builds the images and writes `/ready` out as a
  tar, `check` tries it, and a build uses it if it is there. If BuildKit doesn't start with it, the
  build goes on without.
- `internal/worker/toolchain.go`: when it is made, how it becomes an image, and which image a
  build gets.
- All three images take about 2.2 GB of the disk that may be lost, of which Go's 0.8 GB. Preparing
  them took four minutes in the sandbox and up to four more to add the layer, on a busy machine.
  It may take 30 minutes, not a build's 10.

### Static pages

The template's `main.go` reads `public` when it starts, keeps up to 64 MB of it in memory and
compresses text once. A browser asks each time whether its copy is still good, and gets an
answer without the content if so. `plugin-test/testdata/static_test.go` tests it.

Measured 2026-12-31 under gVisor with one core, without the proxies in front, on a busy
machine, two runs each:

| | busybox, before | The template's server |
|---|---|---|
| One visitor, a small page, median | 4.3 to 4.8 ms | 0.4 to 0.5 ms |
| 20 connections, a small page | 174 to 178 requests/s | 2,890 to 3,490 requests/s |
| 10 connections, a script of 392 KB | 162 requests/s | 1,040 requests/s |
| What is sent of that script | 392 KB | 97 KB |
| Build, once the prepared image is in the disk cache | 3.9 to 5.5 s | 5.0 to 5.9 s |

The very first build after the image was loaded took 17 s.

### In production

Measured 2026-12-31, one deployment each, on a quiet platform. From the call of `deploy` until
the app was live, with up to a second of overhead from measuring:

| Deployment | Until live | The build's steps |
|---|---|---|
| `static`, as it is | 6.6 s | 2.1 s |
| `static`, a page changed, twice | 7.6 and 8.6 s | 2.0 and 2.2 s |
| `go`, as it is | 10.6 s | 3.2 s |
| `go`, its code changed | 8.7 s | 3.4 s |
| `go`, a package added that it didn't have | 9.7 s | 3.6 s |

The prepared image was used in all six. The other 4 to 7 s go into what is around the steps, such
as starting the sandbox, loading the image and starting the app. The logs don't say how much
each takes.

`FA2`, measured 2026-12-31 by the worker's own metrics, one deployment each. The first ones ran
before the images were prepared, and Docker didn't have all their layers yet:

| Build | `node` | `python` |
|---|---|---|
| Without the prepared images, first deployment | 45.1 s | 26.0 s |
| With them, a line of code changed | 20.7 s | 14.6 s |
| With them, a package added | 20.2 s | 15.4 s |

The start took another 2 to 4 s. Of the 20 s for Node, `npm install` took 7 and writing the image out
9. Preparing all three images took 7 min 54 s.

### What is measured

At `:9101/metrics` of the VM, for each app:

| Metric | What it says |
|---|---|
| `apps_app_last_deployment_seconds{phase="wait"}`, `"build"`, `"start"` | The last deployment that went live: how long it waited for other builds, how long the build took until Docker had the image, and the rest until the app answered |
| `apps_app_build_seconds_total` | All good builds together, without the waiting. Divided by the next one it is the mean |
| `apps_app_builds_total{result="good"}`, `"failed"` | How many. An app whose image was built but didn't start counts as good |

The worker's log line "deploy finished" has the same three times for every deployment, failed
ones too. How long a step such as `npm install` took is in the deployment's log only.

A cache is worth another look if apps are often deployed again and their builds stay long: what it
would save is the install step, if no dependency changed.

## Chunks

| Chunk | What | Accepted when |
|---|---|---|
| `FA1` | The prepared Go image, and the Go template | The tests above pass. In production, after the log says "prepared the builder", the template deploys within 15 s, also with a package that it didn't have |
| `FA2` | Node's and Python's images, unpacked as Go's, with uncompressed layers. And the times of each app's builds as metrics | Both templates build at least 10 s faster than without. `worker-toolchain` has an app that runs on a prepared image, one build that uses two, a hostile build on each, and the metrics. In production, both templates deploy, and their times are among the metrics |

## Out of scope

- Leaving the base image out of what a build writes, see [above](#a-cache-for-each-person-measured).
- More than one build at a time.
