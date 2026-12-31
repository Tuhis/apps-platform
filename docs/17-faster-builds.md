# R17 — Faster builds

**Scope**: how long a build takes in the VM, and what builds may find ready when they
begin. The worker, its builder image, the plugin's Go template. No change to the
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
| OD1 | Should each person also get a build cache of their own, limited in size? | **Not now.** It would save a second deployment of the same app the download and `npm install` or `pip install`, but not the writing out of the image, which is the largest part for Node. For that, code that nobody has read would leave files that later builds read: a build that was taken over once, by a bad package for example, could stay in all of that person's later ones, also after the package is gone. It also needs a quota, a way to empty it, and disk for everyone who publishes. First prepare the Node and Python images as Go's is (`FA2`), which helps first deployments too and keeps nothing of anyone's. Decide again with the times from production | Open |

## Decisions

| # | Decision | Why |
|---|---|---|
| D1 | **Only the worker makes what builds share, from a source in this repo.** No build writes to it | A cache that builds write to would let one app plant code in another |
| D2 | **It is a layer on the builder's own image.** A build runs in a new container of that image | No new mount and no shared directory. Whatever a build does to its files ends with its container |
| D3 | **The worker prepares it in the sandbox that every build has**, and Docker unpacks only files, directories and links from it, below one directory | A public base image and public packages run there. They get no more trust than in a build |
| D4 | **It has BuildKit's state with the image unpacked**, not only the image. Large layers are mounted read-only, the small rest is copied | Unpacking 20,000 files in gVisor takes longer than all else together |
| D5 | **`FROM golang:1.27-alpine` means the prepared image.** The template's Dockerfile says which name that is, and its `go.mod` what is compiled | The Dockerfile stays an ordinary one. An app with another Go version is built as before |
| D6 | **It is tried with a build before any deployment gets it** | BuildKit has to accept a state that it finds, and every build would fail if it didn't |
| D7 | **A deployment ends the preparing**, which begins again later. It is made anew when the builder or the template changes, and after a week | Preparing takes about four minutes. The week is for updates of the image with that name |
| D8 | **The template writes its program to a directory of its own**, `/out/app` | To copy a file from `/`, BuildKit reads all of the image. That took 12 s |

## Considered and rejected

| Idea | Why not |
|---|---|
| The agent compiles, and uploads the program | As fast, but needs Go there, doesn't work with `put_files`, and a forgotten step puts an old program live without an error |
| A cache that all builds write to | See D1 |
| Publishing the prepared image in a registry | Each build would still download and unpack it |
| Making it when the VM's system is built | Nix would need every file by its hash, and a VM to run BuildKit in |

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

- `apps-build` in `nixos/packages.nix`: `prepare` builds the source and writes `/ready` out as a
  tar, `check` tries it, and a build uses it if it is there. If BuildKit doesn't start with it, the
  build goes on without.
- `internal/worker/toolchain.go`: when it is made, how it becomes an image, and which image a
  build gets.
- It takes about 0.8 GB of the disk that may be lost.

## Chunks

| Chunk | What | Accepted when |
|---|---|---|
| `FA1` | The prepared Go image, and the Go template | The tests above pass. In production, after the log says "prepared the builder", the template deploys within 15 s, also with a package that it didn't have |
| `FA2` | Node's and Python's images, unpacked as Go's | Not before the times in production say that it is worth the disk. Both templates build at least 10 s faster |

## Out of scope

- Writing out images faster, which is what Node's builds would gain most from.
- More than one build at a time.
