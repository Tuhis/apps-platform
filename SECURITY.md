# Security Policy

Please don't open a public issue or pull request for a vulnerability. Report
it privately with
[**Security → Report a vulnerability**](https://github.com/Tuhis/apps-platform/security/advisories/new).

What matters most here is an app getting out of its container: reaching the
VM, another app, or the private network. `README.md` lists the layers that
should stop it. A way through one layer is worth reporting even if the next
one holds.

Only the current `main` is supported. One person maintains this in their spare
time, so expect a first answer within about a week.

Please test on your own copy of the VM, not on the running one.
