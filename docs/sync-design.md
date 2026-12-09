# Synced mode: design and one headless slice

## Status and boundary

Native mode `synced` runs the normal local application against SQLite and may
exchange explicitly opted-in records with a remote Gorazana application. The
native brief calls for a design and one working slice, not a general replication
platform. This directory's executable proof covers an offline notes entity,
durable delivery, a second device and a conflict. It uses three SQLite files and
direct in-process calls. It does not start a TCP listener or a Wails window.

The future engine belongs in `gorazana/sync`. Core owns a small tenant outbox
primitive and declarative module metadata. Neither installing Native nor
selecting synced mode silently makes every module, account or table replicable.
The rest of the application continues to use its existing routes, sessions,
CSRF checks, module use cases and permissions.

| Owner | Responsibility |
| --- | --- |
| Core | Trusted tenant scope, strict module manifests, small local outbox adapter |
| Module | Stable record ID, revision field, explicit allowed fields and operations, validation, business permissions and conflict policy |
| Future sync package | Transport, device registration, retry scheduling, feeds/cursors, receipts, conflict workflow and retention |
| Selected identity provider | Current authenticated account, active tenant membership, credential lifecycle and permission decisions |
| File storage owner | Authorized file metadata, content transfer, hashes, quotas and deletion |
| Native target | Local database and settings paths, connectivity/lifecycle signals and optional device UI |

No layer imports Defender as a requirement. The proof server uses Core's neutral
`security.Permissions` port through an explicitly supplied trusted adapter; the
authenticated tenant and actor reach it through the kernel scope.
It does not claim to integrate a real session or external identity provider yet.

## Explicit entity opt-in

The proof declares the entities it intends to synchronize in its native-owned
`syncproof/testdata/notes/sync.json`, beside the module's schema-2 `module.json`:

```json
{
  "entities": [
    {
      "key": "note",
      "idField": "id",
      "revisionField": "revision",
      "conflictPolicy": "manual"
    }
  ]
}
```

The separate manifest contains the ordinary module key and metadata. A missing
sync declaration or empty `entities` list means no opt-in. Entity keys
are unique within the module, ID and revision field names are distinct, and
the policy is exactly `server_wins`, `last_write_wins` or `manual`. Native validates
these four fields; they are not core manifest data. Core keeps only `sync.events`
for the future sync package.

The declaration is discovery metadata, not permission to copy SQL tables.
An entity adapter must explicitly serialize allowed fields and call the owning
module's validation and authorization rules. Account tables, credentials,
tokens, role grants, audit internals and arbitrary newly added columns must
never become part of a payload through reflection or table discovery.

The proof loads `syncproof/testdata/notes/module.json` through
`core/module/manifest` and reads `sync.json` through its own strict decoder.
Its one adapter recognizes only `notes/note` with `id` and
`revision`. It refuses undeclared modules and entities. Notes carry text and a
revisioned deletion marker; unknown payload fields, including tenant identity
claims and file contents, are rejected.

## Stable identities and revisions

Record IDs are created offline and remain unchanged after upload and across all
devices. The proof uses cryptographically random opaque IDs; it does not use
local auto-increment IDs as portable identity. Operation IDs are separate,
equally stable identifiers for one immutable proposed change. An operation ID
must not be reused for a different record, base revision, operation or payload.

The server owns each record's revision. A new offline record has base revision
zero; first acceptance assigns revision one. Each accepted mutation increments
the authoritative revision once. A queued edit records the revision its writer
last observed, so concurrent or stale changes can be detected. A revision is
not a timestamp, a grant, a tenant selector or a feed cursor.

All storage keys include the trusted tenant. The same identifier in a different
tenant cannot select or update that tenant's row. A server change sequence
orders the tenant feed; the proof's SQLite sequence may have gaps because the
physical feed can contain multiple tenants. Gaps have no authorization meaning.

## Local transaction and durable delivery

The module writes its record and calls `outbox.Append(ctx, tx, change)` in the
same SQLite transaction. Core does not open a second transaction or commit on
the module's behalf. If either write fails, the caller rolls the transaction
back. A record without a delivery entry must never be reported as a committed
offline change. The `core_sync_outbox` table includes the tenant, immutable
operation ID, module/entity, record ID, base revision, operation and JSON body.

Reading a bounded pending page does not claim, remove or acknowledge entries.
Delivery is at least once. A sender keeps its operation ID and exact content
through a timeout, disconnect or application restart. The proof opens disk
SQLite with WAL and synchronous `FULL`, and its tests close and reopen the
files. Those tests establish transaction and restart behavior, not a simulated
filesystem or power-loss durability certification.

The server commits three things in one transaction: the authoritative record,
its feed entry, and the durable operation receipt. A receipt is keyed by tenant
and operation ID, bound to the authenticated actor, and includes a content
fingerprint and the exact result. Replaying identical content under the same
actor returns that result. Reusing the ID with different content or another
actor fails, including after a device account switch. A lost reply after server commit therefore
cannot increment the revision or append the feed a second time.

On a successful receipt, the device applies the authoritative record and
acknowledges its outbox entry in one local transaction. If that transaction
fails, it resends the unchanged operation later. A manual conflict keeps the
local version and queued change; no acknowledgement discards them.

The slice serializes a device's edit, push and pull operations in one process.
It permits one outstanding mutation per record; another edit to that record
returns `ErrPending`. Other records remain editable offline. General causal
edit chains, coalescing, multi-process sender leases and background retry
backoff are future engine work. They must not change operation identity after
an earlier delivery may have reached the server.

## Authentication, permissions and tenant isolation

Server authentication resolves the account and tenant from a trusted credential
and current membership. The request's tenant is only an expected-scope assertion:
it must equal that authenticated tenant. SQL queries use the authenticated value.
Entity payloads contain no accepted actor or tenant selector. The proof also
overrides any incoming tenant context with the authenticated tenant.

Every push authenticates again and asks the current `security.Permissions` for
the operation's permission. This check occurs before receipt lookup, so an old
successful receipt does not bypass a later revocation. Notes writes require
`notes.write`, deletion requires `notes.delete`, and both also require
`notes.read` because push results can contain an authoritative server snapshot.
This prevents a write-only caller from obtaining protected text through a
conflict or a previously stored receipt. Pulls require fresh read permission;
permission-provider failures are returned and leave local work queued.

Production authentication must also check token expiry, revocation, tenant
suspension, licence state and active membership. The trusted adapter contract
states those requirements; the proof uses explicit synthetic credentials and
grants and tests credential/permission revocation. Local cached permissions
never authorize a remote write. Server-side module validation must additionally
enforce row ownership, field restrictions and business invariants; the notes
slice has only module-level permissions and a bounded text field.

A network adapter must use the application's authenticated request pipeline,
fresh trusted context and tenant operation lock, and keep normal CSRF protection
for session-backed endpoints. A dedicated device-token protocol would need its
own scoped, expiring, revocable credentials. The in-process fixture is not that
protocol and must not be mounted as a production endpoint. No change here
weakens session, CSRF, origin or CSP rules.

Remote revocation cannot erase a copy already on an offline device. Production
policy must distinguish blocking new server operations from local data access.
An offline authorization lease, secure credential storage, local database
encryption where appropriate, and administrator-led device retirement need
separate design and product decisions. A remote wipe remains best effort until
the device reconnects.

## Conflict rules

The owning entity chooses one rule, visible in metadata and documentation.
Matching base revisions apply normally; an impossible future revision is
rejected. The proof exercises each rule with an intentionally stale edit.

| Policy | Behavior in the slice | Main tradeoff |
| --- | --- | --- |
| `server_wins` | Return the current authoritative record, keep its revision unchanged, acknowledge the stale proposed edit after applying that snapshot locally | The local proposal is discarded by an explicit entity policy |
| `last_write_wins` | Accept the later authorized server operation and assign the next revision, even when its base is stale | A late-arriving offline edit can overwrite a newer human decision |
| `manual` | Return a conflict with the current authoritative version; keep the local proposal and operation durable | A user or module workflow must resolve the disagreement |

“Last write” means server acceptance order here. The client clock is never an
authority, so clock skew or a forged future date cannot win forever. A future
engine that needs event-time ordering must explicitly specify and validate its
clock policy, tie-breaking and permitted skew. It must not silently reinterpret
this entity's policy during an upgrade.

Manual review is demonstrated as a result and preserved versions, not a built
conflict UI. A future resolver must fetch the latest server revision, show the
local and server values, and authorize a new operation with a new operation ID
and current base revision. Rewriting the old request or treating a stale
conflict receipt as the newest server state would violate idempotency.

## Pulls, cursors and deletion

The server's feed consists only of committed authoritative versions. A pull is
bounded to 100 entries and filtered by authenticated tenant. The local device
applies a whole page and its cursor in one transaction. A failure to write any
record rolls the page and cursor back. Replayed versions cannot move a newer
local authoritative revision backwards, and applying a pull never creates a
new upload entry.

If an incoming record has a pending local edit, the slice rolls back the entire
page and returns `ErrPending`. It does not silently overwrite the offline edit
or advance past unseen state. A full engine may maintain a separate server
shadow and conflict inbox, but must preserve equivalent information.

Deletion is a new revision with a tombstone, not an immediate disappearance.
The proof removes note text from the tombstone and replicates it to device B.
An older edit under manual policy conflicts with that tombstone instead of
resurrecting the record. Other policies must explicitly decide whether a newer
authorized operation may restore an entity.

Production cursors must bind the tenant, device or subscription, feed epoch,
entity/schema version and authorization scope. Reindexing or restoring a server
must advance an epoch and invalidate incompatible cursors; an integer offset
alone cannot safely survive feed replacement. Permission changes may require
a new snapshot or a purge of a former subscription, not just continuing the
old cursor. Cursor expiry and bounded feed retention require a snapshot/reset
path. The proof intentionally retains all feed entries and receipts and does
not claim compaction, a resnapshot protocol or permission-filtered subscriptions.

Tombstones and receipts cannot be pruned merely because currently online
devices have advanced. A production policy needs a device retirement/expiry
window, retention floor, offline return policy and audit trail. Devices beyond
that window must resnapshot before uploading stale edits. Backups and restores
must preserve receipt/feed consistency or force a new epoch.

## Files use a separate transfer protocol

Record envelopes do not contain file bytes. The future record adapter may
reference an immutable file ID and metadata only after the file owner approves
that reference. Content transfer needs independent resumable chunks or uploads,
integrity hashes, size and type limits, tenant-scoped authorization, quotas and
malware/content processing where the application requires it.

A metadata reference must not make an incomplete or unauthorized object
readable. Publish availability only after the content owner validates and
commits the completed object. Download permission is checked independently;
possession of a hash or local path is not authorization. File deletion and
garbage collection follow references, tombstones and retention policy. The
proof's strict notes payload rejects file fields and makes no file-transfer
claim.

## Migration and compatibility rules

Module schema upgrades and sync protocol upgrades are separate versioned
changes. Before receiving writes, production adapters must advertise supported
entity payload versions and reject unsupported versions without dropping the
queued operation. Additive changes need explicit defaults; destructive field
changes need an expand/migrate/contract window with old-client behavior and
rollback documented.

Local database migration must preserve queued payloads, operation IDs, base
revisions, receipts and cursors. If an old payload requires transformation,
transform a not-yet-delivered operation only when its delivery state is known;
otherwise retain its immutable request and translate at a versioned server
adapter. Installing changed module or sync declarations does not migrate business data or
authorize a newly opted-in entity. Removing or opting out a module pauses
delivery and leaves retained local work for an explicit retention/export policy.

The proof has one schema version and uses idempotent creation of its tables.
It contains no automatic destructive migration, mixed-client compatibility
negotiation, general relationship ordering or cross-entity transaction protocol.
The Core adapter is SQLite-specific; a server-side PostgreSQL outbox/feed adapter
is future work and must prove equivalent atomicity with its real transaction
mechanism.

## Evidence and remaining risks

Run `go test ./syncproof/...` and `go run ./syncproof/cmd/syncproof` from Native;
run `go test ./outbox` from Core. Before publishing the Core hooks revision,
select the sibling checkout with a temporary workspace or modfile rather than
committing a local replacement. The command leaves its three databases and a
JSON result, including both versions of the demonstrated conflict.

Tests use actual disk SQLite, explicit transaction failures and closed/reopened
connections. They cover offline commit/outbox atomicity; lost acknowledgements;
immutable operation replay, account switches and concurrent retries; server record/feed/receipt atomicity; local
record/cursor atomicity; tenant assertions and forged context; denied/revoked
permissions and credentials; permission outages; sync opt-out; conflict
policies; pending edits; tombstones; and rejection of identity/file payload fields.

This evidence does not establish a production distributed system. Remaining
work includes real authenticated network transport, bounded retries/backpressure,
request size and rate limits at that transport, device key storage and rotation,
row-level adapters, causal chains, multi-process/concurrent-writer fencing,
manual conflict UI, related-record dependencies, schema negotiation, cursor
epochs, snapshots, feed/receipt/tombstone retention, separate file transfer,
database encryption policy, observability and real network/power-loss fault
testing. Wails window behavior, mobile lifecycle constraints and GUI-backed
session/origin checks belong to the deferred native desktop proof.
