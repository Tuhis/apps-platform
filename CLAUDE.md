# apps-platform

Read `README.md` first: what each directory is, and the layers that contain an
app. This file holds only the rules.

- **This repo is public.** No secrets, and nothing about the private network
  the VM runs in: no internal addresses, hostnames or cluster layout. That
  goes for commit messages, pull requests and CI logs too. The design and the
  Kubernetes manifests are in a private repo; don't quote them here.
- **Merging to `main` is deploying.** The VM switches to it by itself. Change
  `main` only through a pull request.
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
