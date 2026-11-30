# Native headless verification

This work implements steps 2–4 of Core's `docs/native-brief.md`. The owner
explicitly deferred the window spike and interactive desktop proof. Local
verification is the release gate; no hosted CI success is claimed.

## Source and versions

- Core hooks: [PR #1](https://github.com/gorazana/core/pull/1), commit
  `047249fc6ca24a48a99f93f7ca71b93f7a5bc933`, tree
  `3485af7026f8f84bf723b2d65c05d2fe30363584`.
- Native pins that commit as
  `v0.4.1-0.20261130161102-047249fc6ca2`, with no local replacement in its own
  `go.mod`.
- Goravel is exactly `v1.18.0`; Wails is exactly `v3.0.0`.
- The real-login fixture uses released Defender `v0.2.0`. Tenancy is optional
  and is not installed in the Defender-only login fixture.

The Core PR is based on the published neutral-identity release `v0.4.0` at
`d04a766143e2611f1666ac6b865210a16336c2e1`. Core `v0.3.0` was already published
for the earlier UI work and was preserved.

## Verified runtime behavior

Core's full suite passes in 56 tested packages. Its target hooks expose the
decorated application handler, apply data paths/config before initialization,
disable only `goravel:http`, and preserve normal provider-runner selection.
Ordinary web startup uses the existing path. Native's ordinary dependency graph
contains no Wails imports.

Native's four tested Go packages cover settings, stable private application
keys, client isolation, assets, origin checks, tenant pins, device contracts,
worker lifetime and the sync slice. Tests against the exact published Core
pseudo-version and `go vet ./...` passed without a replacement in Native's
module file. Generated local/client bootstrap tests verify that preparation
happens before host config initialization and that client mode never constructs
the backend or creates a local datastore.

The real-login fixture is reproducible using
[`testdata/headless-login/run.py`](../testdata/headless-login/run.py). It stages
a generated application, packs the production assets and active-module icons,
then removes the source asset directories. The executable runs from an unrelated
working directory. A Linux seccomp filter denies both IPv4 and IPv6 sockets
before process initialization, and the fixture explicitly verifies both denials.

Observed checks include:

- `/login` returns 200 through Core's handler and the Native Wails-origin
  adapter, with component `access/auth/Login` and title “Sign in”.
- Real sign-in succeeds, then account, users, roles and permissions pages all
  return 200. Secure HttpOnly cookies, CSRF and CSP remain present.
- A foreign origin receives 403. Native resolves the normal host boundary; it
  does not inject a trusted tenant scope.
- Production scripts/styles, `/public/site.webmanifest`, identity PNGs, and
  Core plus active-module icons load from extracted assets alone.
- A real provider worker starts and drains. The otherwise-runnable HTTP
  runner is the only disabled signature. The embedded runner returns nil.
- SQLite and mutable storage use Native's configured OS application-data roots.

The fixture manages request cookies explicitly. It does not establish whether
a real WebView accepts secure cookies on its custom origin.

## Package installation and ownership

The target declares 14 application-owned build/entry/configuration/icon files.
Core renders the host Go module name and a bounded, digest-suffixed application
identifier. Its tests cover collisions, symlinks, edited files, failed-build
rollback, old-file removal, custom Go siblings and references to generated
packages. Testbench uses the same target publisher.

The final clean application's real add/remove and the separate fresh testbench
results are recorded in the accompanying verification evidence. Local Native
checkouts are explicit in these installation proofs; a provisional version
selector is not evidence of a published Native release tag.

The [real-app record](verification/real-app.json) reports successful creation
from the exact published Core pseudo-version without a Core replacement,
Native installation, six device tests, 79 architecture tests, the SDK's lazy
Vite chunk, packing, lint with zero findings, Go tests/vet and removal. Removal
deletes all 14 owned files and preserves application-owned notes and data;
the app still passes vet/tests afterward. The SDK files also survive Go module
ZIP creation byte-for-byte. Their provenance and original MIT license ship
under `resources/assets/wails-v3.0.0`.

The separate [fresh-testbench record](verification/testbench.json) confirms
`testbench init --core`, `testbench add`, `testbench test`, all six device tests,
bare-app Go tests, asset packing and lint after packing. The testbench uses the
same verified Core source tree and an explicit local Native checkout.

## Sync proof

The explicit opt-in notes entity commits its record and tenant outbox event in
one SQLite transaction. The record survives closing/reopening device A, is
pushed after fresh tenant/identity/permission checks, and reaches device B.
Retries are deduplicated. A later revision-1 edit on B conflicts with server
revision 2; both versions remain available, and one pending manual conflict is
reported.

Core outbox verification comprises three tests. The Native sync suite comprises
15 top-level tests plus three conflict-policy subtests. The supported policy
design is `server_wins`, `last_write_wins`, or `manual`; files have a separate
future transfer protocol. This is a design and one-slice proof, not an enabled
production background replication service.

## Linux build and provision

A complete generated application's Linux amd64 binary compiled with
`-tags native,production -trimpath` against GTK 4 and WebKitGTK 6. The saved
[binary metadata](verification/linux-binary.json) records **103,319,744 bytes**
and SHA-256 `d79b25241eedb78543c8bc1e56cf877bb062dd0db16d9efaba1b212d15278a86`.
This final binary uses the actual fresh testbench publisher output, rather than
manually rendered templates. The actual binary successfully
ran `artisan migrate` from an unrelated directory with both display environment
variables unset, creating its OS-data SQLite migration/session/workspace
tables and exiting before window creation. The [provision report](verification/native-provision.json)
also records five applied migrations, a private application key, and the
extracted manifest, identity assets and 66 brand icons.

## Deferred desktop gates

The following require the owner's online desktop and remain unverified:

1. Brief step 1's actual Wails window with bare Core, then Tenancy + Defender:
   login/sign-in, one module page, form submission and file upload in local mode.
2. Actual WebView CSP, custom-origin secure cookies, CSRF and redirects.
3. A client window against a remote Gorazana server and a remote-db window
   backed by PostgreSQL.
4. Brief step 5's `wails3 dev`, production window runs in modes A/B/C, login and
   module-page screenshots, and GUI startup time.
5. The actual desktop OpenExternal action. Unsupported device extras remain
   absent with false capability flags.
6. Windows/macOS builds, signing, WebView2 deployment and notarization; optional
   experimental Android/iOS execution.

Goravel 1.18.0's provider lifecycle has no general worker-readiness barrier and
logs individual worker shutdown errors instead of returning them. Core documents
these upstream limitations; the optional jobs adapter does not claim to remove
them for arbitrary providers.
