# Brokkr

The workshop of Odin: skills, plugins and tools for agents, each with its versions.

**It is being built. It keeps no skills yet.** The program starts, declares its settings and roles, and says whether it is ready. The package [`bundle`](bundle) names a set of files by one digest and checks them. The rest of this page says what Brokkr is going to do. It can still change while it is designed.

## What it will do

- Keep skills: instructions, files and scripts that an agent loads when it needs them.
- Keep plugins: skills, hooks and tool servers in one bundle.
- Let an organization define tools of its own, and choose which are used.

What an agent may do with a tool is for [Forseti](https://github.com/iRavenIO/forseti) to say.

## What a checker is shown

Brokkr does not trust what an author says about a skill. It computes facts from the files: which programs run when the skill loads, which tools it uses without a question, which servers it asks for, which scripts and addresses it holds, and which characters nobody can see. What Brokkr does not know, such as an unknown field in the head of `SKILL.md`, it refuses. It also refuses a file that agents obey as standing instructions, such as `CLAUDE.md` or `AGENTS.md`: a template needs another name, for example `CLAUDE.md.template`.

The fact `hosts` lists the addresses that a text names. It cannot say what an agent will fetch because a text told it to. That is stopped by the network rule of the place where the agent runs.

## Who may publish and check

An account publishes, checks, chooses the current version or shows an entry to more people only after the owner confirmed it once: `PUT /brokkr/v1/confirmed/{user}`, within 5 minutes after signing in. The owner needs no confirmation. Taking a version back needs none either.

- The first time an account is refused, the owner gets the alert `brokkr.account.unconfirmed` with the id of the account. `GET /brokkr/v1/confirmed` lists the confirmed accounts and those that were refused.
- A confirmation ends when a new identity is joined to the account, when the account loses the right to publish and check, when the owner takes it back, and when the installation gets another owner. One that is older than the last change of the account's identities does not count.
- When a sign-in provider was changed after a confirmation, the list says who changed it and when.
- Who checks, or confirms, must have signed in with a password, a passkey or a provider. A code by mail is not enough without a second factor.

What this does not do:

- It does not help against an owner who confirms two accounts of one person. Ask each person whether they signed in themselves: whoever made an account can also do its first sign-in. Accounts made without a password are the better choice.
- Two people can work only when one of them may check. Two developers need an administrator.
- With sign-in codes by mail switched on, whoever reads a person's mailbox can sign in as that person, and nothing shows it. Leave them off, which is the default.

It needs a Heimdall that writes `auth_time` and `identities_changed_at` into its tokens. With an older one the owner can confirm nobody, and only the owner can publish and check.

A person may check their own version when the owner has switched on `brokkr.check.self`, and only within 5 minutes after signing in. For that Brokkr needs a Heimdall that writes the time of the sign-in into its tokens. With an older one it refuses with `403 sign_in_again`.

## Taking a version back

| | `withdrawn`: a mistake | `blocked`: it does harm |
|---|---|---|
| Who | The publisher, or an administrator | An administrator or the owner |
| New installs | No | No |
| The files | As before, so old work can be repeated | `410 version_blocked`. Only an administrator or the owner still gets them |
| Which versions | This one | Every version with the same files, in every entry. They are not taken again |

Nothing leads back: the fix is a new version. When the current version is taken back, the entry has none, and no older one takes its place by itself.

A block is written to the object store first, sealed with the key service, and then to rqlite. Every minute, and at its start, each copy of `library` compares the two and repairs the one that lacks a block. So a block outlives a restore of either from a backup, but not of both at once.

| Alert | What it says |
|---|---|
| `brokkr.block.forged` | An object below `<tenant>/brokkr/blocked/` was not written by Brokkr, or its key is gone. It blocks nothing. Find out who can write to the bucket, then remove it: Brokkr writes a missing one again |
| `brokkr.blocked.many` | 8,000 bundles are blocked. At 10,000 nothing more is published |
| `brokkr.checker.changed` | A user became administrator or owner, or an identity was joined to one. This person can now check versions |

## Build and run

You need Go 1.27, and `staticcheck` for `make check`. To run the program you need rqlite, Valkey, NATS with JetStream, an object store, a key service with the transit engine (OpenBao or Vault), and the program `odin` for the settings. The development stack in [`dev/` of `odin`](https://github.com/iRavenIO/odin/tree/main/dev) has the stores.

```sh
make build
./bin/brokkr version
```

| First argument | What it does | Its key in the key service |
|---|---|---|
| `library` | Will keep the skills and read uploaded archives | `odin-brokkr-bundles` |
| `sign` | Will sign the lists of what may be used. It never reads an uploaded archive | `odin-brokkr-signing` |
| `migrate` | Makes the tables and the streams of the queue. A second run changes nothing | |
| `version` | Prints the release | |

Give each service a token of its own. The one that reads files from strangers must not be able to open the key that signs.

A service answers on `ODIN_HTTP_ADDR` (`:8080`), and on `ODIN_INTERNAL_ADDR` (`:8081`) with `/healthz`, `/readyz` and `/metrics`. When it is not ready, the log line `service.not_ready` names the first thing that is missing in `code`:

| `code` | What to look at |
|---|---|
| `settings` | Odin has not published the settings of Brokkr yet |
| `tables` | rqlite does not answer, or `brokkr migrate` has not run |
| `cache`, `key_service` | It does not answer |
| `queue` | It does not answer. Both services need it to start. A running `sign` stays ready without it |
| `object_store` | It does not answer, it refuses, or its settings in Odin are wrong. Its key needs the rights to read, write, delete and list below `<tenant>/brokkr/`. `sign` does not use it |
| `key_refused` | The service's token may not use its key |

`library` also looks at the release of Heimdall, and stays ready whatever it finds:

| Log line | What it means |
|---|---|
| `heimdall.too_old` | A copy of Heimdall runs a release before 0.7.0. The owner can confirm nobody, so only the owner can publish and check. Reading, withdrawing and blocking work. `version` names the release that was found and the one that is needed |
| `heimdall.release_unknown` | No copy of Heimdall is seen, or one is a development build. It is told once |

Boot settings: `ODIN_NAME`, `ODIN_BASE_URL`, `ODIN_TENANT_ID`, `ODIN_BROKKR_DB_URL`, `ODIN_CACHE_URL`, `ODIN_QUEUE_URL`, `ODIN_KEYSERVICE_URL`, and either `ODIN_KEYSERVICE_ROLE` or, for development, `ODIN_KEYSERVICE_TOKEN_FILE`. Optional: `ODIN_TRUSTED_PROXIES` (1) and `ODIN_LOG_LEVEL=debug`.

| Setting in Odin | Default | Who writes it |
|---|---|---|
| `brokkr.install.unchecked` | `false` | the owner |
| `brokkr.check.self` | `false` | the owner |
| `brokkr.index.hours` | 72 (1 to 720) | an administrator |
| `brokkr.bundle.max_mib` | 16 (1 to 64) | an administrator |
| `brokkr.bundle.max_files` | 512 (1 to 2048) | an administrator |
| `brokkr.publish.per_hour` | 30 (1 to 1000) | an administrator |

`make check` and `make test` need nothing else. `make itest` needs the development stack, with no tables of Odin or Brokkr in it: the tests make them and remove them.

## Part of Odin

Odin is a back end for AI agents that you run yourself: sign-in, a gateway to models, traces, and encrypted data for each person. Those parts work today. See [odin.iraven.io](https://odin.iraven.io). The charts are in [`asgard`](https://github.com/iRavenIO/asgard).

The parts of Odin have names from the old stories of the North. Brokkr is one of the two brothers who made the hammer of Thor.

## Licence

Apache License 2.0. See [LICENSE](LICENSE).
