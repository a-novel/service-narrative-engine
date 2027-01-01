# Contributing to service-narrative-engine

This document covers what is specific to the Narrative Engine service. Read the [README](./README.md) first for what the service does. The [developer guide](https://a-novel-kit.github.io/stack/) sets up the platform, and the [taxonomy](https://github.com/a-novel/.github/blob/master/docs/taxonomy.md#inside-a-service-layers-and-contracts) explains the layers every service shares.

---

## Quick local interactions

Start the server, then load the ports the `a-novel` daemon gave it into your shell:

```bash
a-novel run start service-narrative-engine/rest
eval "$(a-novel run env service-narrative-engine)"
```

Check that it answers:

```bash
# Liveness
curl "http://localhost:${REST_PORT}/v1/ping"

# Dependency check (Postgres and JSON Keys)
curl "http://localhost:${REST_PORT}/v1/healthcheck"
```

The routes are described in [`openapi.yaml`](./openapi.yaml).

---

## Where things live

`internal/core` is one flat package. Its file names group it:

| Files          | What they hold                                                                                                                                                                                                                                                                                                                                                                                                             |
| -------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `project*.go`  | The project's model, its own operations, its logo, its default instance, and the drift and edit lists.                                                                                                                                                                                                                                                                                                                     |
| `instance*.go` | The instances of a project: their model, and the operations on their name, on their content and on their links.                                                                                                                                                                                                                                                                                                            |
| `plugin*.go`   | The plugin registry: its reads, and the operations of a publisher. `pluginVersionPublish.go` adds a version and checks it first, `pluginMessagesUpdate.go` replaces its translations, `pluginVersionProofsUpdate.go` signs versions again, and `pluginVersionChecksumsList.go` lists what signing again takes. `plugin.go` holds its models, and turns a version between its text and the numbers the registry keys it by. |
| `common.go`    | The sentinels, the size limits, and the checks operations share: `lockOwnedProject`, `checkProjectOwnership` and `keepProjectBudget` for a project, and `checkPluginProof` for the proof of a plugin version.                                                                                                                                                                                                              |
| `validate.go`  | The request validator and its custom tags, and the check every stored document passes: `checkDocument`.                                                                                                                                                                                                                                                                                                                    |

## Documents

An instance's content and its links are JSON documents the client owns. The service stores them and bounds them, and never reads what they mean: no code here validates a document against a plugin's schema, or checks that a plugin version or an item a link names exists. `checkDocument` holds a content to its size and its depth, and refuses what PostgreSQL stores in no `jsonb` value: the NUL character, half of a surrogate pair, a number of more than 16383 digits. It counts the size as the database stores it, however the document was sent: one space after each comma and each colon, no other whitespace, each character in UTF-8 unless JSON needs its escape, and each number in full, so an exponent adds its digits. The links have a fixed shape, so the service decodes them, and holds each to its sizes. Every cap is configuration, in `config.Caps`, so a check that breaks one returns a `core.FieldError` instead of a validator error.

`PluginVersionPublish` holds the schema, the exports, the rules and the messages of a version to the same check, at 256 KiB each and with no depth of its own, and refuses an object that repeats a name (RFC 7493, section 2.3): readers disagree on which value of it counts. The content of an instance goes without that rule, since reading the names of a document at its cap of 4 MiB allocates up to 58 MiB. `PluginVersionPublish` also checks the shape of the exports and of the rules, which `jsonShape` describes in `validate.go`: a refused rule names its place, as `links[order].steps.select` does. `pathKey` writes a name the publisher chose as a JSON string when it would read as more of the path, as in `links[order]["steps.select"]`. `PluginMessagesUpdate` holds the messages it replaces to it too.

A document write names the `updatedAt` it read, and its statement applies only while the row still holds that value. The content and the links of an instance carry a stamp each, so a write of one never makes a write of the other stale. An instance that never wrote its links holds no stamp for them, and its first links write names none. PostgreSQL keeps microseconds, so the value travels as the exact text the service sent: a client that parses it into a JavaScript date loses three digits, and every write of it then answers 409.

`internal/dao` holds one statement per file, `pg.<operation>.sql` beside its `pg.<operation>.go`, and `internal/handlers` one route per `rest.<operation>.go`, with the shared error maps in `rest.errors.go` and the per-caller limits in `rest.limit.go`. The routes that write the registry decode their body with golib's `httpf.DecodeClosedJSON`, which refuses a member that is unknown, in another case, or sent twice. `httpf` also answers the ping and runs the health probes, which `rest.health.go` lists: `postgres.Health` and JSON Keys.

## Transactions

Writes that must land together run in a `transaction.Transactor`. The service that needs one takes it as a constructor dependency, and `cmd` injects it. The transactor names no database, so business code says "these writes are one unit" without knowing what stores them:

```go
// internal/core
type SomeService struct {
	dao        SomeServiceDao
	transactor transaction.Transactor
}

err := service.transactor.WithinTx(ctx, func(ctx context.Context) error {
	// every data-access call made with this ctx is part of one transaction
})

// cmd
service := core.NewSomeService(daoSomething, postgres.NewTransactor(nil))
```

**Pass the callback's `ctx` down, never the outer one.** A data-access object resolves its database handle from the context, and the transaction lives on the context the callback receives. An inner call given the outer context runs on the connection pool and commits on its own, while the block still reports success.

The golib [`transaction` package](https://pkg.go.dev/github.com/a-novel-kit/golib/transaction) holds two more rules. Call no external service inside `WithinTx`. A nested `WithinTx` joins the transaction in progress, so a rollback anywhere discards the whole unit of work. `postgres.InTx(ctx)` reports whether a transaction is open, so a data-access object that makes an outbound call can refuse to run inside one.

Unit-test a service that takes a transactor with `transactiontest.NewTransactor`, which runs the callback inline. `NewFailingTransactor` covers the path where the transaction never opens: asserting that no dependency is reached proves the writes sit inside the transaction. A test that needs a real rollback needs a real database. Use `postgrestest.RunDBTest` for it, since the passthrough transaction of `postgrestest.RunTransactionalTest` cannot tell a working transactor from a broken one.

## Project lock

Every write to a project's content takes the project lock with `lockOwnedProject` before its first write, in the same transaction. The content is the project's own fields, its instances with their content and their links, and its default instance. The lock runs the project's writes one at a time and stamps the project's `edited_at`, which `ProjectEditsList` returns. A write that fails later rolls the stamp back with it.

```go
err := service.transactor.WithinTx(ctx, func(ctx context.Context) error {
	err := lockOwnedProject(ctx, service.daoLock, projectOwnershipOpts{
		projectID: request.ProjectID,
		ownerID:   request.OwnerID,
	})
	if err != nil {
		return fmt.Errorf("lock project: %w", err)
	}

	// the writes, on this ctx
})
```

A write reads the clock once it holds the lock: `time.Now` for its stamps, and `uuid.NewV7` for its IDs, which carry the instant they were made at. A write that waited then stamps its records later than the write before it did.

`TestProjectWriteLock` in `internal/core/projectWriteLock_test.go` enforces both rules. It fails when the `Exec` method of a service builds a DAO request that inserts, updates, upserts, deletes or moves before it calls `lockOwnedProject`, or reads the clock before it. The services that write without the lock, such as `ProjectCreate` and the logo writes, are listed with their reason in its `projectWriteLockExempt` map, and a new exemption goes there.

## Handler tests

Each shared error map in `internal/handlers/rest.errors.go` is tested sentinel by sentinel once, through one representative handler: `ProjectUpdate` for `projectErrors`, `ProjectLogoUpdate` for `logoErrors`, `InstanceContentUpdate` for `instanceErrors`, `PluginManifestGet` for `pluginErrors`. Every other handler keeps one wiring case: it raises a sentinel only its own map holds, to prove which map it uses, even when its route never produces that error.

## Refresh goldens

`pnpm generate:go` rewrites every golden file from the current code: the schema snapshots of the migrations. Review its diff before you commit it.

---

## Code license

The copyrightable source code that the Licensor owns in this repository is released under [RPL-1.5](LICENSE). [NOTICE.md](NOTICE.md) names the Licensor and holds the License Notice and the licensing history.

## Contributor agreement

Before submitting a contribution for inclusion in an official A-Novel repository, review the [Contributor License Agreement](CLA.md). The Project Owner may require a signed individual or corporate agreement before accepting the contribution. A pull request, a checkbox or a signed-off commit does not replace that signature.

If you developed the contribution for an employer or a client, or it includes third-party material, make sure you may grant the rights in the agreement, and disclose any third-party license terms.

The agreement gives the Project Owner additional rights over accepted contributions, including proprietary relicensing where lawful. It changes neither the RPL-1.5 license of public releases nor anything for the maintainers of independent forks who have not signed it.

## Submitting changes

1. Open an issue or pull request describing the proposed change.
2. Identify any incorporated third-party material and its license notices.
3. When asked, sign the agreement and identify your GitHub account, the repository and the pull request or commit it covers.
4. Keep existing copyright and license notices intact.

The Project Owner records signatures and matches them to accepted pull requests or commits. GitHub neither executes nor validates the agreement.

---

## Questions?

[Open an issue](https://github.com/a-novel/service-narrative-engine/issues) with logs and environment details.
