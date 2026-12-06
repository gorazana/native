# Native

Run the same Gorazana application from a second, configured desktop entry point.
The package pins **Wails v3.0.0** and **Goravel v1.18.0**. It uses Core's target
hooks, decorated application handler and embedded runner lifecycle. Ordinary web
builds remain usable: `native.Module()` declares a target, while Wails imports
exist only in the `native`-tagged `desktop` adapter and generated entry.

This branch prepares Native v0.5.0 for the Core 0.9 runtime line through its
`^0.9.0` package compatibility range. Its schema-2 manifest declares the target
files and four modes; `Module()` supplies that static descriptor without package
initialization. The sync proof reads Core's strict module manifest and its own
adjacent `sync.json` entity declaration. Until the coordinated Core dependency
pin is published, verify this branch with a temporary Go workspace or modfile
selecting the matching Core checkout; do not commit a local replacement.
The package includes a versioned packaging contract, desktop installers,
experimental mobile packages, and an installed mode default. The release tools
use **Go 1.26.11**.

## Public and private dependency access

The public Core and Native repositories require no GitHub login, custom CI token,
or `GOPRIVATE`. Use the ordinary Go module proxy and checksum database.

Only for private forks, authenticate an account with read access and configure the
private module paths (replace the example owner with your fork's owner):

```sh
gh auth login --hostname github.com --git-protocol https --web
gh auth setup-git --hostname github.com
export GOPRIVATE=github.com/your-private-owner/*
```

Private-fork CI requires `GORAZANA_CI_TOKEN` or `GORAZANA_READ_TOKEN`, plus checkout
repository names and a `GOPRIVATE` pattern matching those forks. Public CI skips
that credential preflight and authentication setup. Linux checks run on every
push; Windows checks run on version tags and `workflow_dispatch`.

## Four configured modes

| Mode | Backend | Data |
| --- | --- | --- |
| `local` | Entire app in-process; no HTTP listener | SQLite in the OS app-data directory; offline |
| `client` | None; window opens `remote_url` | Settings and WebView cache only; no database or persisted app key |
| `remote-db` | Entire app in-process; no HTTP listener | PostgreSQL from private settings; local storage for application files |
| `synced` | Same local runtime as `local` | Local SQLite; replication remains the separate opt-in proof described in [sync-design.md](docs/sync-design.md) |

The single binary accepts all four modes. Mode D does **not** silently enable a
production synchronization service. Its small headless proof demonstrates an
explicitly opted-in entity, two devices, permission checks and a conflict; file
transfer and broader production rollout remain separate work.

## Install and build

Use the Core v0.9 CLI to read the package's compatibility range and install
Native into a new application. These commands apply once the coordinated
Core `v0.9.0` and Native `v0.5.0` tags have been published through their release
gates.

```sh
go install github.com/gorazana/core/cmd/gorazana@v0.9.0
gorazana new myapp
cd myapp
gorazana add github.com/gorazana/native@v0.5.0
```

After adding this package with the Core CLI (`gorazana add native`), install
the exact desktop CLI and build from the application root:

```sh
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.0.0
wails3 task --taskfile Taskfile.native.yml build
```

The target publishes `cmd/native/main.go`, a tagged host-config dependency,
app-owned initialization/assets packages, `Taskfile.native.yml`, Wails build
configuration, an explicit build manifest and role-named SVG icon placeholders.
The publisher derives a bounded, digest-suffixed `AppID` from the full Go module
path for OS data isolation and the `app.<AppID>` product identifier. `AppName`
names the binary and build metadata; different modules with the same basename
therefore keep distinct installation data and product identifiers.
Core tracks ownership of those generated files; it refuses unmanaged collisions
and removal of edited files. The separate Taskfile leaves existing app tasks
available. Generated source uses the host's Go module name.

Linux production compilation needs a C compiler, `pkg-config`, GTK 4 and
WebKitGTK 6 development packages. On an available desktop, run the generated
binary or `wails3 task --taskfile Taskfile.native.yml dev`. Development rebuilds
the same in-process handler and production frontend without a frontend proxy.

### Platform packages

The [schema 1 packaging contract](docs/packaging-contract.md) defines the fixed
tasks, structured request, capability advertisement and artifact result. Native
owns the recipes and writes an atomic success manifest into fresh staging.
The contract assigns manifest validation, file hashing and atomic publication
into `dist` to Core's CLI. CLI routing requires a Core release implementing this
handoff; the fixed task invocation is documented in the contract. Existing
`bin` output is never a packaging input.

| Platform | Release verification host and target | Package | Signing and status |
| --- | --- | --- | --- |
| Linux | Linux amd64 → amd64 | `.deb` | Unsigned desktop package |
| Windows | Windows amd64 → amd64 | NSIS `.exe` | Unsigned application and installer |
| macOS | macOS arm64 → arm64 | `.dmg` | Ad-hoc signed application; no notarization |
| Android | Linux amd64 → arm64 | Debug `.apk` | Experimental; development signing |
| iOS | macOS arm64 → arm64 simulator | `.app.zip` | Experimental; ad-hoc signed simulator application |

The installed `build/native/contract.json` is the capability authority. Other
host/architecture combinations are not advertised by this release. The helper
routes frontend builds through the selected `npm` or `pnpm`, prepares assets on
the host, and only then sets the target compiler environment. It verifies the
exact Go, Goravel and Wails versions before compilation.

All four modes use the same compiled runtime and receive the selected mode as
an installed default. Existing private settings take precedence, followed by
explicit process overrides. Client mode needs a remote URL; remote-db needs
private PostgreSQL settings; synced needs a remote URL. Those settings and
credentials are supplied separately from the package request. Packaging does
not establish remote connectivity or production replication.

## Initialization and settings

`config/native_target.go` imports `internal/nativeinit` under `//go:build native`.
Go initializes that dependency before **any** host config initializers, so
`native.Prepare(appID, native.WithAssets(assets))` sets a valid `APP_KEY` before
Goravel validates it. Doing this only in `main` would be too late. Client mode
uses an ephemeral key to satisfy imported configuration, then branches before
the backend factory, provider boot, jobs or database access.

Settings are stored as `settings.json` under the app's OS config directory.
`NATIVE_SETTINGS` can select another absolute file; it must be private (0600).
`NATIVE_MODE` and `NATIVE_REMOTE_URL` are process overrides. Unknown fields and
invalid values fail startup. No settings values or database passwords belong in
`module.json`, build arguments or source control.

```json
{
  "mode": "local",
  "backend_origin": "https://native.invalid",
  "window": {"title": "My app", "width": 1200, "height": 800}
}
```

For `client`, set `remote_url` to the remote application URL and omit tenant and
database credentials. HTTPS is required except for loopback development URLs.
For `remote-db`, supply `database.host`, `port`, `database`, `username`,
`password`, `sslmode` and `schema`; defaults are port 5432, `verify-full` and
`public`. Local and synced modes always select their OS-data SQLite path.

Local runtime paths use XDG data/config/cache on Linux, Application Support and
Caches on macOS, and the OS config/cache locations with LocalAppData for data on
Windows. Backend modes persist a 32-character random application key in private
`app.key`; a corrupt key is rejected instead of replaced. Mutable storage,
sessions and uploads are separate from embedded assets. Settings and application
data must be backed up together when the encrypted datastore is backed up.
Remote-db sessions and mutable files use a separate directory keyed by the
non-secret database endpoint, so switching databases cannot reuse local login
sessions. Password rotation preserves that directory.

### Assets and provisioning

The build runs the existing frontend build, then generated `cmd/native-assets` copies
`public/` and `core/resources/` into `internal/nativeassets/data/`. The generated
package embeds these roots. At startup, backend modes extract them into a
content-addressed, integrity-checked directory under OS app data. Public storage,
hot-proxy files, symlinks and environment files are not bundled. There is no
public API that changes the process working directory.

The build tool reads the exact descriptors from `bootstrap.Modules()` without
creating the application or booting providers. Core's validated icon collector
consolidates Core and active-module SVGs into `resources/brand/icons`; inactive
modules are excluded and duplicate names or unsafe assets fail the build. The
tool's config imports have the same normal environment/key requirements as
existing frontend route-generation commands.

Provision the selected native datastore through the **built native binary**.
For a binary named `myapp-native`, this exact command migrates its OS-data SQLite
store and exits through Artisan before Wails creates a window:

```sh
NATIVE_MODE=local ./bin/myapp-native artisan migrate
```

The command was also verified from an unrelated working directory with no
display environment. Use the same absolute `NATIVE_SETTINGS` file as the app
when selecting a custom settings file. For PostgreSQL, select `remote-db` and
configure that database in settings before running the same command. Client
mode has no local application to provision. Goravel v1.18.0's `migrate` command
does not take a `--force` flag.

With Defender installed, configure `AUTH_SEED_EMAIL`, `AUTH_SEED_NAME` and
`AUTH_SEED_PASSWORD` through the normal secret/environment setup, then run:

```sh
NATIVE_MODE=local ./bin/myapp-native artisan db:seed
```

An alternative identity provider uses its own account-provisioning workflow.
Native does not choose users, passwords or an owner, and does not copy existing
web data into a new local database.

If Tenancy is installed, it must be configured for single-organisation mode with
a persisted default tenant in that datastore. Set `tenant.id`, `tenant.host` and
a matching HTTPS `backend_origin`. The tenant must be active and own the exact
host; that host must differ from **every** landlord host. Missing capability,
missing pin, changed ownership, unavailable tenant or multi-organisation mode
fails closed. Bare Core and Defender-only applications omit the tenant setting.

For an initial Tenancy installation, first leave `tenant` absent in Native
settings, migrate and seed as above, and configure `TENANT_ORGANISATION_MODE`
as `single`, plus `TENANT_DEFAULT_NAME`, `TENANT_DEFAULT_HOST` and
`TENANT_DEFAULT_OWNER_EMAIL`. The owner email must identify the seeded landlord
account; the chosen host must differ from the landlord host. After setting the
shell variable `tenant_slug` to the chosen slug, provision with:

```sh
NATIVE_MODE=local ./bin/myapp-native artisan tenant:create \
  --name "$TENANT_DEFAULT_NAME" --slug "$tenant_slug" \
  --domain "$TENANT_DEFAULT_HOST" --owner-email "$TENANT_DEFAULT_OWNER_EMAIL"
NATIVE_MODE=local ./bin/myapp-native artisan tenant:migrate --all
```

Copy the reported tenant ID and domain into Native's `tenant` settings and set
the matching `backend_origin`. Keep the single-organisation deployment variables
configured for later commands and app launches. The usual Tenancy installer
persists the default pin; Native verifies it rather than selecting a tenant.

## In-process request boundary

The adapter accepts Wails v3.0.0's exact platform asset origin: `wails://localhost`
on Linux/macOS or `http://wails.localhost` on Windows, with Android's HTTPS origin
recognized for the experimental bridge. It accepts Wails' server-form requests
(Wails strips URL scheme/host and retains Request.Host), validates the exact host
and any Origin/Referer, and rejects forwarded-origin headers. Mount this handler
only in Wails' in-process asset server, never on a TCP listener.

For Tenancy, the public Core `TenantDirectory` verifies the configured pin on
startup and each request. Mapping the host lets the **normal** Tenancy middleware
resolve the domain and create its trusted scope; Native never injects tenant
scope. Cookies, CSRF tokens, permissions and CSP remain the application's own.
Only matching absolute `Location` and `X-Inertia-Location` headers map back to
the Wails origin. Relative and external redirects are preserved.

The desktop lifetime starts Core's normal enabled background runners in-process
and disables only the HTTP listener. Window shutdown cancels and joins them.
No local HTTP server or frontend framework rewrite is introduced.

### Optional device action

Backend modes register one Wails device service and the optional Core
`target.device` capability: **open externally**, restricted to absolute HTTP(S)
URLs without credentials. File dialogs, notifications, tray and menu actions
are unavailable and their flags are false. The service is absent in ordinary
web builds and remote-client mode. The optional `resources/js/device.ts` helper
returns all-false capabilities when Wails or the service is absent; React pages
can hide the action using that result. It makes no runtime request in an ordinary
browser and does not alter shared page props. Opening a real external browser
remains part of the deferred desktop verification.

## Verification and distribution status

The [headless verification report](docs/headless-verification.md) records the
tested Core commit, reproducible login/sync fixtures, Linux build evidence and
the exact desktop checks that remain.
The [packaging verification report](docs/packaging-verification.md) links the
platform jobs and records their mode, signing and runtime scope.

Headless tests cover configuration, stable keys, client isolation, assets,
origin/redirect behavior and tenant-pin failures. Linux CI runs these tests and
compiles a generated application's native binary. The manual release workflow
also builds and inspects every package in the table above. Desktop package
proofs provision fresh private stores from the packaged executables in both
local and synced modes, with no `NATIVE_MODE` override; the synced proof checks
that a non-default installed mode reaches persisted settings. These gates do
not establish WebView behavior: the owner deferred the window spike and
interactive testbench.
Login/form/upload windows, custom-origin cookie handling, CSP in WebView,
remote-client navigation, PostgreSQL in a window, screenshots, GUI start time,
`wails3 dev` execution and mobile execution remain unverified.

The recipes create the required icon formats from a placeholder PNG; final
application branding and production signing remain release-owner work. Windows
artifacts are unsigned. The macOS application has an ad-hoc signature, without
Developer ID signing or notarization. Android and iOS remain experimental build
capabilities, with no device or store-distribution claim.

Wails v3.0.0's Android asset bridge does not forward ordinary HTTP request
bodies into the embedded backend. Local, remote-db and synced login POSTs,
forms and uploads therefore require additional transport work before runtime
acceptance. A successful APK build does not establish those interactions.

## Minor releases

Prepare the next stable `0.N.0` in the canonical package manifest,
and put `[release:next-minor]` in the actual commit on `main`. Run the `headless`
workflow manually on `main` with `release_minor=true`. The default is false;
pushes and pull requests never create tags. This source declares the coordinated
`v0.5.0` release following `v0.4.0`.

The same manual run must finish the Linux and Windows verification jobs and
all Linux, Windows, macOS, Android and iOS package proofs before the release
job can run. Windows jobs run only on tags and manual dispatch. The script
checks the actual Git commit's
marker, exact current main SHA, package identity and next declared minor. It
creates one immutable tag. Repeating the same tag/commit is a no-op; a conflicting
tag, moved main or second minor for the same commit fails. A tag written by the
workflow token does not need to trigger another workflow to supply Windows proof.
