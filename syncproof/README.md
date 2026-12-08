# Headless sync slice

This is a synthetic notes module and a small in-process replication experiment,
not an installable production sync service. It creates no HTTP listener, Wails
window, browser or Defender dependency. Core contributes the tenant outbox;
the server and device logic here will inform a separate future `gorazana/sync`
package.

The fixture's schema-2 `testdata/notes/module.json` is read with
`core/module/manifest`. Entity opt-in belongs to the adjacent native-owned
`sync.json`; it retains the entity key, ID field, revision field and conflict
policy without adding entity data to the core manifest.

Run the tests and the executable proof from the Native repository:

```sh
go test ./syncproof/...
go run ./syncproof/cmd/syncproof
```

During development, before the Core hooks revision is published and pinned, use
a temporary Go workspace or modfile that selects the sibling Core checkout.
Do not commit a local `replace` directive. Use the repository's exact Go,
Goravel and Wails versions.

The command makes a fresh temporary directory by default. `-dir /absolute/path`
selects an empty destination. It leaves three SQLite files for inspection and
prints JSON proving that:

1. A record created offline on device A survives closing and reopening SQLite.
2. The server's accepted mutation survives a lost acknowledgement and restart;
   retrying the operation returns the original revision without another write.
3. Device B pulls that record using a durable cursor.
4. A later server edit and B's competing offline edit produce a manual conflict.
   Both versions remain available, with B's change still in its durable outbox.

The command's credentials and grants are explicitly synthetic and are confined
to the in-process executable. The reusable server requires a caller-supplied
trusted authenticator and Core `security.Permissions`; it provides no default
authentication or permissions. The server's tenant rows go through Core
`database.Scoped` on the authenticated tenant: `OpenServer` installs its
SQLite file as the store of an in-process application (one server per
process).

The tests additionally cover all three declared conflict policies, denied and
revoked permissions, revoked credentials, permission-provider errors, forged
tenant assertions, foreign tenant records, payload identity fields, opt-out,
unknown entities, changed-content operation replay, revisioned deletion,
record/outbox failure, record/feed/receipt failure, and record/cursor rollback.
All persistence checks use actual SQLite files and transactions.

See [the sync design](../docs/sync-design.md) for scope, security assumptions,
protocol decisions and the unimplemented production work.
