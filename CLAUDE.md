# apps-platform

Read `README.md` first: what each directory is, and the layers that contain an
app. This file holds only the rules.

| You want | Read |
|---|---|
| How it works today | `README.md` |
| What is planned, and the status of every item | `ROADMAP.md` |
| Why something was designed as it is | its `docs/NN-*.md`; `docs/README.md` is the index |

Each fact has one home. Link to it, don't copy it: status only in `ROADMAP.md`,
decisions only in the design doc.

## Rules

- **This repo is public.** No secrets, and nothing about the private network
  the VM runs in: no internal addresses, hostnames or cluster layout. That
  goes for the roadmap, design docs, commit messages, pull requests and CI logs
  too. The first version's design and the Kubernetes manifests are in a private
  repo; don't quote them here. Nor describe a weakness that isn't fixed yet:
  `SECURITY.md` says where it goes.
- **Merging to `main` is deploying.** The VM switches to it by itself. Change
  `main` only through a pull request. A `feat` or `fix` in `publisher/` is released
  and deployed by itself some minutes later, so the VM must keep working with
  the last release.
- **Commit messages and PR titles are Conventional Commits**, like
  `feat(publisher): what changes`. The title becomes the commit on `main`, and
  release-please makes the publisher's releases from it: `feat`, `fix` and `!`
  release a change in `publisher/`, and other types or none don't.
- **Friends' code is hostile.** Assume an app will try to reach the VM, other
  apps and the private network. A change must not weaken a layer listed in the
  README because another layer would still hold.
- **The isolation test decides.** A new way in or out of a container needs a
  case in `nixos/tests/isolation.nix`, or in `worker.nix` if it needs the
  worker, with each refusal paired with the same request succeeding from
  somewhere it should. Never loosen the test to make a change pass.
- **Bug fixes are test-first** where a test can reach the bug: watch it fail,
  then fix it.
- **CI runs on GitHub-hosted runners only**, never self-hosted ones: anyone
  can open a pull request that changes what runs. Pin third-party actions to a
  commit SHA, with the version in a comment.

## Testing in production

- **Use the canary probe's accounts** rather than making new ones, where they are
  enough: for signing in, and for who the canary app lets in or refuses. They are
  refused everywhere else, by every other app, the console and for agents, so a
  refusal there says nothing about what you test. Never change their roles,
  passwords or whether they are enabled, delete them, or change the canary app or
  who can open it: the probe checks the real login with them every five minutes,
  and would raise a false alarm or miss a real one.
- **Make a temporary account for anything else**, such as other apps, sharing,
  the console, roles, pauses or deletion. Give it a name that says it is a test.
- **Clean up before you finish, also if the test failed**: delete the test's
  apps, set the account's role to `none`, and delete it in the login. If you
  can't do one of these, tell the owner exactly what is left.

## Planned work

- **A roadmap item gets a design doc before code**, in the shape that
  `docs/README.md` describes, with acceptance criteria for every chunk. Fixes
  and small changes need neither an item nor a doc.
- **Questions that are the owner's to decide** go in the doc with a
  recommendation. Don't build on one that is still open.
- **Read the item's doc before changing what it covers.** If the change departs
  from a decision, revise the decision there with a dated note, in the same pull
  request.
- **The pull request that finishes a chunk updates `ROADMAP.md`**, and
  `README.md` if what it says is no longer true. "Done" means that the
  criteria were checked; say what is left if some weren't.
