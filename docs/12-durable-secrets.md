# R12 — Secrets that survive the VM

**Scope**: where the secrets that creators set for their apps are kept, how they are
encrypted, who holds the key, and how they come back after the VM's disk is lost. No
change to what an app sees: a secret is still an environment variable.

**Builds on**: the publisher's database and `rebuild-all`, and the worker's
connection and certificates, as [`README.md`](../README.md) describes them. Chunk
prefix `SK`.

## Why

The worker has the only copy of every secret, on the VM's disk. After losing that
disk, `rebuild-all` brings the apps back from their source, but each creator has to
find and type every secret again. An app that can't start without one fails its
rebuild, and needs another after that.

The publisher's database is elsewhere and already has everything else that a rebuild
needs. But whoever gets a copy of it, or of its backups, must not get everyone's API
keys with it.

## What "done" means

| Goal | Verified by |
|---|---|
| After losing the VM's disks, `rebuild-all` brings back an app that can't start without its secret, in one run, and nobody types anything | `SK4` test in a booted VM, and a drill |
| The publisher's database and files, without the key, reveal no secret's value | `SK3` test: the value is in no table, file or log line |
| Apps start, restart and roll back while the publisher and its database are away | `SK1` test |
| A sealed value works only for the app and the name it was set for | `SK1` test |
| The key can be replaced without a creator noticing | `SK5` test |
| A new VM gets the same key without anyone's help | `SK2`: a throwaway VM opens a value sealed for the public key |

## Questions for the owner

All answered 2026-12-30.

| # | Question | Recommendation | Answer |
|---|---|---|---|
| OD1 | Does the database become the place where secrets are kept, encrypted, with the VM's file only a copy? | **Yes.** | Yes, 2026-12-30: "encrypted secrets in the db", not plaintext on the VM's data disk. That the VM keeps an encrypted copy (D4) was proposed in answer to it |
| OD2 | Where does the private key live? | **With the platform's other secrets on the private side**: encrypted in the private repo under a key in a cloud key service, and delivered to the VM like the worker's certificate. All of that exists. A secrets server would be one more thing that everything depends on, for one key | As recommended |
| OD3 | Is there a second copy of the private key, offline? | **Yes**, in a password manager or on paper. It is 32 bytes. Without it, losing the account at the key service together with the VM means that every secret is gone | **No.** If both are lost, creators type their secrets again, as they would today. *Added 2026-12-31:* confirmed by the owner: when the key is replaced, the old private key is kept, encrypted and outside the VM, until the database backups from before that have expired, except after a leak |
| OD4 | Must the plaintext also be kept out of Docker's own files in the VM? | **Not now.** Docker stores a container's environment with the container. Avoiding that takes a launcher of ours in front of every image's own command, and Docker could no longer start apps by itself after a reboot. It would help only against someone who gets the VM's disk but not the VM | As recommended: not now |
| OD5 | How often is the key replaced? | **Once a year, and after any suspicion.** The yearly one is mostly to know that it works. After a leak it isn't enough: the secrets themselves must be replaced where they were issued | As recommended |

## Decisions

| # | Decision | Why |
|---|---|---|
| D1 | **The publisher seals and the worker opens.** The publisher has only the public key, the worker has the private one. | The publisher never needs a value again after it was typed. So its database, its backups and its settings together open nothing. |
| D2 | **HPKE ([RFC 9180](https://www.rfc-editor.org/rfc/rfc9180)) from Go's standard library**, `crypto/hpke`, with MLKEM768-X25519, HKDF-SHA256 and AES-256-GCM. | No new dependency in the worker. The key exchange is a post-quantum hybrid, which matters for old backups. Tried 2026-12-30 with Go 1.26.8: the private key is 32 bytes, the public one 1,216, and sealing adds 1,136 bytes to a value. |
| D3 | **The app's and the secret's name are part of the seal**, as HPKE's `info`, with a version of the format in front. | A value moved to another app or name doesn't open, whether by a mistake or on purpose. |
| D4 | **The VM keeps a sealed copy, and the worker opens it only to start a container.** | The worker starts apps by itself, and nothing in the VM may open a connection to the publisher. Asking the database at each start would need a new way out of the VM, and would take apps down with the database. *Revised 2026-12-30: the worker also opens it when it lists the apps or gets a new set, to see that the copy isn't damaged. The values go nowhere.* |
| D5 | **The publisher always sends an app's whole set, with a revision number that only grows.** The worker replaces its copy in one step, refuses a lower revision, and reports the one it has. The leading publisher sends the set again where the VM is behind. | One order that can be repeated, instead of single changes that can get lost. A refused revision keeps a database restored from an old backup from overwriting newer secrets: the operator decides (D8). |
| D6 | **A change is saved in the database first.** If the worker can't be reached, the creator is told that the secret is saved and the app doesn't have it yet. | The database is the truth (OD1), and D5 brings it to the VM within a minute or so. |
| D7 | **The set goes to the worker before a deploy.** So a secret can be set before the first deploy, and a rebuild has them from the start. | Today an app has to be deployed once, and possibly fail, before it can have a secret. |
| D8 | **Today's secrets are adopted with a command**, `/publisher admin secrets-adopt`: the worker seals what it has, and the publisher stores it. The same command settles an app whose VM copy is newer than the database. | Nobody types anything again. The value never leaves the VM unsealed. |
| D9 | **Each sealed value names its key, and the worker can hold two keys.** To replace a key, the worker opens with the old one and seals with the new one, on the publisher's order. | The publisher can't do it itself (D1). The old sealed values stay until the operator retires the old key, so a failed change loses nothing. *Added 2026-12-31: a retired key is never used again. The database keeps its ID, and no copy of the publisher saves anything that is sealed for it.* |
| D10 | **Without the private key, an app that has secrets isn't started**, and the reason is reported. Containers that run stay up. | Starting it without them would look like a bug in the app, and might do worse. |
| D11 | **The key pair is made with a command of ours, on a machine that the operator trusts**, and only the encrypted form is ever written to a disk. | It must exist before the VM does, and outlive it. There is no other copy (OD3). *Added 2026-12-31:* at the owner's request their agent ran the command, not the owner. The private key went through pipes only, from the command to a service of the owner's that encrypts, and the owner approved that step. So the machine that runs the agent and that service are trusted with it for that moment. |

## Considered and rejected

| Idea | Why not |
|---|---|
| Plaintext in the database | One leaked backup is everyone's API keys |
| One symmetric key in the publisher | Simpler, but whoever has the publisher's settings and its database has every secret |
| The certificate issuer that makes the worker's TLS key | It replaces the key at each renewal, which is right for a certificate. Here everything sealed for the old key would be lost |
| A secrets server (Vault, OpenBao) | It has to be unsealed, backed up, updated and watched, and apps would depend on it. Look again if several services need one |
| The worker asks a cloud key service each time | Gives a log of each use, and a key that can't be copied. But the VM would hold a cloud credential, and apps would start only while that service answers |
| [age](https://github.com/FiloSottile/age) | Good, and its files can be opened by hand. But it is a dependency for the worker, and has no place for D3 except inside the plaintext |
| Back up the VM's data disk instead | It would save the apps' data too, which this doesn't. That is another decision, and the secrets on it would still have to be encrypted |

## Containment

Nothing changes for an app: no new way in or out of a container, so
`nixos/tests/isolation.nix` needs no new case. The VM gets one more secret, the
private key.

| Attempt | What stops it |
|---|---|
| An app reads the key or another app's secrets | gVisor, and that only the app's own `/data` is mounted. `SK1` adds the key's directory to the case in `nixos/tests/worker.nix` that tries this with links |
| Someone gets root in the VM | **Nothing: they can read every secret**, from the key or from the running apps. That is so with any design in which apps run there. The key opens nothing else, and can't be used to change the database |
| Someone gets a copy of the database, its backups or the publisher's files | They hold sealed values only (D1) |
| Someone gets the VM's data disk, but not the running VM | The sealed copy doesn't open. Docker's files are OD4 |
| Someone takes over the publisher | They can't open what is stored. But they see what is typed from then on, and the worker gives an app's secrets to whatever version it is told to run: they can deploy one that prints them. **So this protects against a leak, not against a hostile publisher** |
| A hostile VM answers with false sealed values, in D8 or D9 | They could destroy secrets, not read more. The publisher checks size, name and key, and D9 keeps the old values. A false value shows only when an app fails |

## Design

**Setting a secret**: console → publisher seals it → database, in one transaction
with the audit event and the new revision → worker, sealed → the app restarts.

**The database** gets one table, which the release before it ignores, and a column
on `apps` with the revision. A deleted app's row stays, so its revision keeps growing.

```sql
CREATE TABLE secrets (
	app    text COLLATE "C" NOT NULL REFERENCES apps(name),
	name   text COLLATE "C" NOT NULL,
	key    text  NOT NULL, -- which key it is sealed for
	sealed bytea NOT NULL,
	revision bigint NOT NULL, -- of the app, when this was written
	sum    bytea NOT NULL, -- the SHA-256 of sealed, made by the database
	PRIMARY KEY (app, name, key)
);
```

An app's set is the newest row of each name. *Added 2026-12-30: `revision`. Two copies of
the publisher can have different public keys in their settings while a key is being
replaced, and must still send the same set. And `secrets_unconfirmed` on `apps`: true from
an adoption until the worker has taken the adopted set back. While the worker is away, such
an app's secrets can't be changed: a set without one of those that the worker waits for would
be refused, and so would every later one. And a table `secret_keys` with the keys that the
worker held when the leader last saw it. Without it, a wrong public key could replace good
values while the worker is away.*

The limits stay: 50 secrets of 32 KB for each app, so 8 MB for a person with five
apps. They are now checked in the publisher too.

**Removing a secret or deleting an app** deletes the rows and the worker's copy at
once. A trigger on `apps` does that for a deletion, so that it also holds for a release
that doesn't know the table. Older backups of the database still have the sealed value
until they expire.

**The worker** gets an order to replace an app's sealed set, and one to seal what it has
for a given key (D8 and D9; *one order for both since 2026-12-30*). It reports the
revision and the names, never a value. While publishers of two releases run side by side,
it refuses the old order that sets a single plaintext value for an app that has a sealed
set.

### The contract between the two

They are separate modules and are deployed separately, so this is fixed here. The format is
also pinned by `sealed-v1.json` and `digest-v1.json` in `internal/worker/testdata`, which the
tests of both read.

| | |
|---|---|
| Sealed value | HPKE's encapsulated key followed by the ciphertext, no `aad`, and as `info`: `apps-platform secret v1`, NUL, the app, NUL, the name |
| Keys, as text | Standard base64 of the 32 or the 1,216 bytes |
| Key ID | The first 8 bytes of the public key's SHA-256, in hex |
| A set, in JSON | `{"revision": 7, "secrets": {"API_KEY": {"key": "<ID>", "sealed": "<base64>"}}}` |
| A set's digest | SHA-256, in hex, of `apps-platform secrets v1`, NUL, the revision in decimal, NUL, and then for each secret, ordered by the bytes of its name: the name, NUL, the key's ID, NUL, and the 32 bytes of the SHA-256 of the sealed value |

`GET /v1/apps` also has `secret_keys`, the IDs of the keys that the worker holds. Each app
has `secrets_revision`, which is 0 without a sealed set, `secrets_digest` of that set,
`secrets_error` if its secrets can't be opened, and `secrets_plaintext` as long as the VM has a
file with their plaintext. *Added 2026-12-30: the digest. A database that was restored from a
backup and changed since can have the worker's revision and other secrets.*

`PUT /v1/apps/{app}/secrets` takes a set. The worker opens every value before it keeps
any. An app that it doesn't know is made, without a version. It answers 200 with
`{"revision": 7, "started": true}` once it has the set. If the app then doesn't start,
`started` is false and `error` says why: the set is kept all the same.
`started` is also true for an app that is stopped, that kept crashing or that has no version:
new secrets don't start it, and the publisher sees that in the app's `state`. The same set again
is fine, and changes nothing. **An app is restarted only if its values are other than what
it runs with.** Refusals:

| Status | When |
|---|---|
| 400 | A bad name, too many, or a value that doesn't open for this app and name, is larger than 32 KB, has a NUL or isn't UTF-8 (Docker takes the environment as JSON) |
| 409 | A lower revision, the same one with another content, or, while the plaintext is there, a set without some of the secrets in it, adopted or not |
| 412 | The worker doesn't hold a key that the set names |

`POST /v1/apps/{app}/secrets/seal` with `{"key": "<ID>", "revision": 8}` seals what the
app has, plaintext or sealed for another key, for that one. It keeps the result as that
revision and answers with the set. If there is nothing to change, it answers with the set
and the revision that it has. 404 for an app that it doesn't know, 409 if the revision isn't
higher than its own, 412 as above. The app isn't restarted. If the answer is lost, the
worker is ahead of the database, which the same order settles.

The worker checks what an app runs with against the container's environment. If a restart
for new secrets fails, it tries again every minute.

If the VM's file can't be read, or doesn't open although its keys are there, the app reports
revision 0 and an error, and any revision may replace it: it is only a copy (D4). While the
plaintext is there too, that counts instead, as before the adoption. It also counts, for
sealing again, if the key of the adopted set is gone.

The plaintext file stays until the worker gets a set that has every secret in it, by name.
That shows that the publisher has them, so the publisher sends the adopted set back once it
has stored it. *Revised 2026-12-30: at first any newer set removed the plaintext. If the
answer with the adopted secrets had been lost, a set without them would have removed the only
copy.* If that file can't be read and there is no sealed copy, nobody can tell what would be
lost, so every order gets a 409. The operator then removes `/appdata/apps/<app>/secrets.json`
in the VM, and the publisher sends what it has. An app that is deleted loses its secrets at once, not with its data.

**What the publisher makes of it.** With a public key in its settings:

- It doesn't seal for a key that the worker says it doesn't hold: a wrong setting would
  otherwise lose what people type.
- An app that still has plaintext secrets is adopted before its first change. If
  `secrets_plaintext` is still true after that, the adopted set is sent back first.
- *Added 2026-12-30:* **what the database has wins over the plaintext.** An app looks as if it
  had never been adopted if its sealed copy is damaged before the plaintext is gone, and the
  database may have newer values by then. So if the database has every name that the worker
  lists, that set is sent. Otherwise the app is adopted, and only the names that the database
  lacks are taken. A value counts as lacking if the worker doesn't hold its key. For this to be
  right, the plaintext must never be the newer one. So without a public key, the publisher
  refuses to change the secrets of an app that has some in the database. An older release
  doesn't: the README says what that means. *Corrected 2026-12-30:* the older value can win in
  one more case. The answer to an adoption is lost, the worker goes away, and the only name
  that the database lacked is set here. The worker's set then has the same revision and another
  digest, and no name is missing. That looks like a newer set from
  before the database was restored, so `secrets-adopt` takes the worker's. Nobody can tell the
  two apart. So the log and the audit table name each secret of which an adoption gave up one
  value.
- If an adoption would give the app more than 50 secrets, nothing is sealed, and the creator
  first removes some that only the database has.
- If the answer to the first adoption is lost, the next change repeats it, as long as the
  database has no secrets of the app. If it has some, the operator does.
- If the worker has a higher revision, or the same one with another digest, nothing is changed
  or sent, and the creator is told to ask the operator (D5). **One case is left**: the database
  is restored from an old backup, the worker is away, and secrets are changed often enough to
  pass its revision. The set from the database then wins.
- While the worker is away, a change is saved only if the worker was last seen with the
  private half of the publisher's key.
- **Two states that `secrets-adopt` can't settle** need a restored database and one more fault:
  the VM's copy is damaged and the database lacks some of the app's secrets, or the worker is
  ahead with a set for a key that is gone. First make sure that the key isn't only late.
  *Corrected 2026-12-31:* giving up the VM's copy takes these steps, as nothing warns
  afterwards about what is missing.
  1. Note the names of the app's secrets from `/appdata/apps/<app>/sealed.json` in the VM,
     where only the values are sealed. If the file is too damaged to read, ask the creator
     which ones the app needs. The app's page doesn't tell: it lists what the database has,
     and leaves out the names that only the VM has.
  2. Move that file out of the app's directory, and keep it in case the key turns up. The
     worker then takes any revision again, and gets what the database has within half a
     minute, if it holds the keys for it.
  3. The creator sets the others again, and also those that they changed since the backup:
     the database has their old values, and nothing says so.

  Until the next set arrives, the app has no secrets. If the worker was started since the
  fault, it restarts a running app without them within about a minute. Otherwise the app
  keeps its old ones until it is started again.
- The leader sends sets again only for apps that the worker knows. The others get theirs
  with a deploy (D7) or `rebuild-all`. *Added 2026-12-31:* or with `secrets-rekey`.

**Replacing the key** (D9), *added 2026-12-31*. The steps are in the
[README](../README.md#replacing-the-key-for-secrets).

- **The database takes the next revision before the worker is asked** to seal a set for the new
  key, and notes that in `apps.secrets_resealing`. So if the answer is lost, the worker's set with
  that revision and another digest is known to have the same values. It isn't taken for a newer one
  as after a restored backup, `secrets-adopt` isn't needed, and a creator can go on changing
  secrets: any change has a higher revision. Repeating the command takes what the worker sealed,
  even if the old key is gone by then.
- What the worker had already sealed for the new key must come back as it was. The database may have
  no other copy of it.
- An app that the worker doesn't know gets its set first, and is then an app without a version there.
  The alternative was to wait for its first deployment, which may never come.
- An app that only `secrets-adopt` can settle is left alone and named.
- **Retiring takes the key's ID**, not "all but the current one". A copy of the publisher that still
  has the old public key would otherwise take the new key for the one to retire.
- The worker doesn't say which keys its sets need. But the digest covers them, so a set there with
  the revision and the digest of the database's needs the same ones. Retiring asks for that from every app
  that the worker knows, and that the worker can open its set. An app that only the worker knows,
  and that has secrets, has to be deleted first.

**The key** arrives in a share of its own, `apps-secret-keys`, with one file for each key,
whatever its name. It is copied to memory like the certificates. It isn't in the certificates' share, because their issuer owns that.

**What the private side has to do**: keep the encrypted private key, deliver it to the
VM in a second share, give the publisher the public key as a setting, and keep the
private key out of every backup that also holds the database. How well the database
survives other failures is decided there too. This design needs only that it doesn't
share the VM's disk.

## Chunks

Each works without the next. Without a public key in its settings, the publisher
does what it does today.

| Chunk | What | Acceptance |
|---|---|---|
| **SK1** | The worker: sealed sets with revisions, opening at start, the key from its share, and the command that makes a pair | Tests: a sealed value reaches the app; one for another app, another name or an unknown key is refused; a lower revision is refused; a set before the first deploy works; after a reboot with no publisher the app has its secret; without the key, a running app stays up, one with secrets isn't started and says why, and one without them starts. No value is in the worker's log or answers. An app can't reach the key |
| **SK2** | The private side: the pair is made, stored and delivered | The VM has the key in memory only. A throwaway VM gets the same key from the private side alone, and opens a value sealed for the public one. Nothing uses it yet |
| **SK3** | The publisher: the table, sealing, sending again, secrets before the first deploy, and `secrets-adopt`. The texts for agents and in the console follow | Tests: the value is in no table, file or log line; a secret set while the worker is away arrives by itself; two copies of the publisher don't mix up revisions; a database older than the VM changes nothing by itself. In production, all of today's secrets are adopted and no app was restarted for it |
| **SK4** | `rebuild-all` sends secrets first. The worker's plaintext file and its order go away | Test: with empty disks, an app that exits without its secret is live after one `rebuild-all`. The drill: the same in a throwaway copy of the VM, with the key as the private side delivers it. No plaintext file is left. `README.md` is updated. *Revised 2027-01-01:* the owner decided that the drill isn't needed |
| **SK5** | Replacing the key, and the steps for it in `README.md` | Test: all values move to a new key while apps run; it can be interrupted and repeated; after the old key is retired, everything still opens and nothing is sealed for the old one |

## Out of scope

- **Backups of apps' data.** After losing the disk, apps still start empty.
- Keeping secrets from root in the VM, or from the app's own author, whose code can
  print them.
- Secrets that several apps share.
