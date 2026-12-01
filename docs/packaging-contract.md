# Native packaging contract, schema 1

Native owns the platform recipes, packaging metadata and icons, generated host
adaptations, startup paths, installed mode default, and its advertised
capabilities. Core owns CLI argument mapping, the selected package manager,
doctor checks, cancellation, request/result validation, hashing, and atomic
publication into `dist`.

The build pins remain **Go 1.26.11, Goravel v1.18.0, Wails v3.0.0**. The Native
helper checks its Go runtime, the invoked Go command, the installed Wails CLI's
module build information, and the application's resolved Goravel/Wails modules.
Wails and Goravel replacements are rejected for these production recipes.

The ordinary Native descriptor and the packaging helper do not import Wails
application packages. The legacy `build`, `run`, `dev`, `native:assets` and
`test` tasks remain available with their previous behavior. In particular,
legacy `build` continues to write `bin/<app-name>-native`.

## Capability advertisement

Native publishes `build/native/contract.json` through its target file manifest.
The authoritative advertisement is that file, not the existence of a Taskfile
entry or a row in this recipe table. A candidate can ship recipes with an empty
`targets` array while platform verification runs. Add a capability only after
its actual packaging build has passed; retain mobile's experimental label.

The top-level fields are `schema`, `wails`, `go`, `goravel`, `taskfile`,
`request_env`, `artifacts_file` and `targets`. Their fixed values are shown in
the shipped contract. Each `targets` element has this shape:

```json
{
  "target": "linux",
  "task": "package:linux",
  "hosts": ["linux/amd64"],
  "architectures": ["amd64"],
  "modes": ["local"],
  "formats": ["deb"],
  "destinations": ["desktop"],
  "experimental": false,
  "verification": "build"
}
```

This is an illustrative capability shape, not an independent claim of support.
`hosts` are exact Go `GOOS/GOARCH` pairs. Arrays are capability sets; the
dispatcher must require membership of every requested dimension and must not
invent fallbacks. `verification: "build"` means a real package was built and
inspected. It does not claim GUI acceptance, a trusted signing certificate,
successful application provisioning in every mode, or store approval.

Recipe implementations are bounded as follows:

| Target | Fixed task | Host constraint | Target architecture | Format | Destination |
| --- | --- | --- | --- | --- | --- |
| Linux | `package:linux` | Matching Linux host and architecture | amd64 or arm64 | `deb` | `desktop` |
| macOS | `package:darwin` | Matching macOS host and architecture | amd64 or arm64 | `dmg` | `desktop` |
| Windows | `package:windows` | Matching Windows host and architecture | amd64 or arm64 | `nsis` | `desktop` |
| Android | `mobile:android` | Linux amd64, or macOS | amd64 or arm64 | `apk` | `debug` |
| iOS | `mobile:ios` | macOS arm64 | arm64 | `app.zip` | `simulator` |

An implemented combination must also appear in the shipped advertisement
before Core offers it. Cross compilation of desktop packages, universal
desktop binaries, device IPA, release Android signing, AAB, notarization and
store submission are outside schema 1's initial recipes.

## Request

Core creates a temporary request file outside a fresh staging output directory
and sets `GORAZANA_NATIVE_BUILD_REQUEST` to its absolute clean path. The
request is one UTF-8 JSON object, at most 64 KiB. Unknown fields, duplicate
object names and trailing JSON values are rejected. Field names must match
the exact lower-case schema spelling; case variants and Unicode aliases are
not accepted as alternate names.

```json
{
  "schema": 1,
  "manager": "npm",
  "target": "linux",
  "arch": "amd64",
  "mode": "local",
  "format": "deb",
  "destination": "desktop",
  "output_dir": "/absolute/cli-staging/native-output"
}
```

`manager` is exactly `npm` or `pnpm`. `mode` is `local`, `client`, `remote-db`
or `synced`, further restricted by the advertised capability. The request
contains decisions only: no shell arguments, command fragments, environment
maps, signing credentials, database settings or application secrets. Desktop
destination is `desktop`; Android's only destination is `debug`; iOS's only
destination is `simulator`.

Core invokes exactly one task from `Taskfile.native.yml`, for example:

```sh
wails3 task --taskfile Taskfile.native.yml package:linux
```

The task's target argument is fixed and must match the request. Core must run
the task on the host, without target `GOOS`/`GOARCH` overrides. The helper
clears inherited compiler and target variables for its child host commands,
runs Go with `GOENV=off` to prevent persisted `go env -w` settings from
reintroducing target flags (explicit exported module/proxy settings remain),
runs the selected manager's `run build`, then runs `go run ./cmd/native-assets`.
Only after both succeed does it compile the target, always with
`-tags native,production`, `-trimpath`, `-buildvcs=false`, and `./cmd/native`.
It never invokes Wails' generic root-package build tasks or mutates `go.mod`.

`output_dir` must be absolute, clean, non-root, empty, and free of symlinks.
It must not contain the application's source directory. Paths containing
spaces are supported; build commands receive argument arrays. Intermediate
generated Wails build files live in a separate temporary directory and are
removed after the build. Existing `bin` output is never used as a package
source. Windows resources use an exclusively created temporary `.syso` file
in `cmd/native`, because Go 1.26.11's archive packer requires a physical resource
even when the package loader discovers one through an overlay. Cleanup runs
after compilation and refuses to remove a replaced or edited file. A forced
process kill can leave that explicit generated filename; the next build fails
closed instead of overwriting it.

## Result and publication

After every platform command succeeds and the requested artifact is a fresh
nonempty regular file, Native publishes `artifacts.json` in staging. It writes
and syncs a temporary complete manifest, then links it atomically to the final
name without replacing an existing manifest. A failed or canceled build has
no success manifest. Core discards failed staging, including any partial
artifact files, while preserving the prior published `dist` output.

```json
{
  "schema": 1,
  "target": "linux",
  "arch": "amd64",
  "mode": "local",
  "destination": "desktop",
  "experimental": false,
  "artifacts": [
    {
      "path": "example-linux-amd64-local.deb",
      "format": "deb",
      "signing": "unsigned"
    }
  ]
}
```

Artifact `path` is relative to staging and identifies a regular file. Schema 1
currently emits one concrete package. Core independently validates identity,
freshness, all path components, containment, file types and nonzero sizes;
it computes its own byte counts/checksums before atomic publication. Native's
result intentionally contains no claimed checksums or absolute output paths.

`signing` describes the package file. `application_signing`, when present,
describes the application nested inside it:

| Package | `signing` | `application_signing` | Meaning |
| --- | --- | --- | --- |
| `.deb` | `unsigned` | absent | No package signing key used |
| `.dmg` | `unsigned` | `ad-hoc` | Bundled `.app` is ad-hoc signed; DMG is unsigned and not notarized |
| `-installer.exe` | `unsigned` | absent | NSIS installer and application have no Authenticode signature |
| `-debug.apk` | `debug` | absent | Gradle debug signer; verified with `apksigner`, not a Play Store release key |
| `.app.zip` | `unsigned` | `ad-hoc` | Simulator `.app` is ad-hoc signed; ZIP is unsigned |

Windows' installer carries Wails' WebView2 bootstrapper. Its per-user install
creates the ordinary application shortcuts; uninstallation preserves Native's
private settings and data. Linux installs the binary, desktop entry, and PNG
icon. The macOS DMG contains its `.app` and an Applications shortcut. No recipe
silently promotes an unsigned, debug, or ad-hoc artifact into trusted release
signing.

## Metadata, defaults and storage

`build/native/package.json` contains nonsecret application name, version,
company, description, existing stable desktop `app_id`, icon location, and
optional `mobile_application_id`. Its `name` starts as Core's application name.
Native resolves it for packaging without rewriting this file: lowercase,
underscores replaced by hyphens, trailing periods removed, and `app-` prefixed
when needed for a leading letter, a two-character minimum or a Windows reserved
device name. Names over 80 characters use a 63-character prefix plus a hyphen
and 16 hexadecimal SHA-256 characters of the original name. Already portable
names remain unchanged: `MyApp` becomes `myapp`, `1app` becomes `app-1app`, and
`my-app.v2` remains `my-app.v2`. This affects package, binary and bundle names;
the original `app_id`, mobile identity and private storage paths stay unchanged.
The version is numeric `major.minor.patch`. The PNG source is
`build/native/icons/application.png`; the shipped image and SVGs are explicit
placeholders for the application owner to replace.

Android writes that exact version into Gradle's `versionName` and derives
`versionCode = major * 1,000,000 + minor * 1,000 + patch + 1`. Each Android
version component must be between 0 and 999, with no leading zeros; the result
is positive, bounded below Android's limit, and increases in semantic-version
order. Metadata `0.1.0` therefore produces version code `1001`, not Wails'
generic default `1`. Changing the applicationId still creates a different
installation; keep it stable across upgrades.

Every package embeds only its requested mode through Native's own linker
variable. Precedence is:

1. Ordinary defaults plus packaged mode for a **new** installation.
2. An existing private settings file, which retains its chosen mode.
3. Explicit runtime `NATIVE_MODE` and `NATIVE_REMOTE_URL` overrides.

An upgrade never rewrites the private settings file just to change the package
default. A fresh client or synced package still needs its remote URL; a fresh
remote-db package needs privately provisioned PostgreSQL settings. The package
does not include a real settings file, app key, database, upload tree or `.env`.
Provisioning and application-specific migrations/seeding remain explicit.
Synced mode's existing local-first proof does not become an enabled production
replication service through packaging.

Android's Java namespace remains `com.wails.app` because Wails v3.0.0 exports
JNI symbols with that name. Android's **applicationId** is independent: either
the explicit valid reverse-domain metadata value or
`app.gorazana.x` plus the first 24 hexadecimal SHA-256 characters of `app_id`.
This preserves existing desktop storage identity and avoids Core AppID's
hyphen suffix in Android package identifiers. The actual Gradle applicationId
is adapted before building, not just described in metadata.

An explicit override used for iOS must also satisfy Apple's bundle-identifier
rules: underscores are rejected for iOS even though Android accepts them.
The generated default identifier is valid for both platforms.

Native inserts `NativeStorage.prepare(this)` before `new WailsBridge(this)`.
It uses Android's private `getFilesDir()` and `getCacheDir()` to set process
roots **before** `System.loadLibrary` starts Go package initialization. Native
can then prepare its private key/settings before Goravel config initializers
without invoking JNI prematurely. `cmd/native/main_android.go` only registers
`main`; Wails calls it after `nativeInit` establishes the bridge.

iOS uses the sandbox HOME already supplied by the operating system. Its data
and config live under Library/Application Support, cache under Library/Caches,
and OS-managed sandbox aliases are resolved before private subdirectory
checks. `cmd/native/main_ios.go` exports `WailsIOSMain`; the pinned Wails app
delegate invokes it after UIKit launch on a background thread, retaining the
OS main thread for UIKit. Native handles the iOS termination event without
installing Unix signal handlers. Android's Wails shutdown and desktop shutdown
use the same worker drain. Mobile force termination may omit callbacks;
background execution and suspension/resume replication are not promised.

The pinned Android asset bridge does not forward ordinary HTTP request bodies
from WebView interception. Wails supplies a separate JavaScript bridge for its
own runtime calls; it does not turn application HTTP forms or login POSTs into
those calls. Local Android form/login/upload behavior therefore remains a
known transport limitation, beyond the build-only capability advertised here.
See the pinned [Android request bridge and transport comment](https://github.com/wailsapp/wails/blob/v3.0.0/v3/pkg/application/application_android.go).

## Host prerequisites and verification

Use the exact Go and Wails versions above. Desktop Linux needs GTK4,
WebKitGTK 6, `pkg-config`, a C compiler and their development headers. Windows
needs NSIS `makensis` on PATH. macOS needs Xcode command-line tools,
`codesign`, `hdiutil` and PlistBuddy. Mobile doctor checks must not require
desktop GTK/WebKit.

DMG creation supplies explicit filesystem capacity: twice the staged logical
file bytes plus 32 MiB, rounded up to MiB with a 128 MiB minimum. Sparse-file
holes count toward payload size; the `/Applications` shortcut is not followed.
The source filesystem remains unchanged (APFS on the verified macOS host).
The recipe reports source size, requested image capacity, host work/temp
disk space, and `hdiutil info -plist` attachment diagnostics before creation,
before a busy retry, and on a create/verify failure. Diagnostics never replace
the original failure or cause a success manifest to be emitted.

Each image-create command writes stdout and stderr to its own private regular
log file, then replays that output. This avoids waiting for output pipes that a
`diskimages-helper` child may keep open. A failed create is retried only when
its final nonempty output line is exactly
`hdiutil: create failed - Resource busy`: at most five attempts with cancellable
waits of 2, 4, 8 and 16 seconds. Only the expected regular partial image inside
the fresh private workspace may be removed between attempts. Other errors,
including insufficient space, stop immediately; verification is a separate
mandatory step and is never retried. Exhausted retries and cancellation cannot
publish a success manifest.

The [initial release-candidate failure](https://github.com/gorazana/native/actions/runs/46618209865/job/142540753378)
reported insufficient space while copying the executable into an automatically
sized image, after the first local-mode package had succeeded. That log did
not measure host free space, so it cannot establish whether the host disk or
image capacity caused the failure. Explicit capacity removes that automatic
sizing dependency; actual local and synced DMG verification remains required
on macOS before release.

A [subsequent release-candidate run](https://github.com/gorazana/native/actions/runs/46624968676/job/142564174933)
verified the local image, then failed the synced create with `Resource busy`
while the host still had about 38 GiB available. The
[hosted-runner report](https://github.com/actions/runner-images/issues/7522)
also records this transient failure with HFS+, so changing the filesystem
alone is not an established remedy. The narrow retry policy and regular-file
capture follow the [create-dmg implementation](https://github.com/create-dmg/create-dmg/blob/master/create-dmg).
They leave security services and unrelated mounted images untouched. A fresh
macOS run must still create, verify, mount and exercise both local and synced
packages before release.

Android uses SDK platform 35, an installed build-tools package containing
`apksigner`, an installed NDK and JDK 17 or 21. Set absolute `ANDROID_HOME`
(or `ANDROID_SDK_ROOT`) and preferably `ANDROID_NDK_HOME`. The host helper
chooses the newest installed NDK only when its explicit variable is absent.
The native recipe retains Wails' AGP 8.7.3 and pins its documented Gradle 8.9
pairing with the official distribution SHA-256. The SDK target/minimum remain
35/21. These are Native build inputs; the Wails Go version remains v3.0.0.
See the [AGP 8.7 compatibility table](https://developer.android.com/build/releases/agp-8-7-0-release-notes)
and [Gradle 8.9 distribution checksum](https://services.gradle.org/distributions/gradle-8.9-bin.zip.sha256).

iOS requires a full Xcode installation with the arm64 iPhone Simulator SDK.
The recipe targets iOS 15.0 and creates an ad-hoc simulator bundle only. It
compiles the launch storyboard and app icon catalog, links the Go archive
with Wails' Objective-C host, verifies the signature and preserves executable
permissions in the resulting ZIP.

Run `.github/scripts/verify-native-packaging.py` against a generated application
with Native installed. Its arguments are `--app`, `--target`, `--arch`,
`--manager`, `--output` and optional `--mode`. The output directory must not
exist. `--installed-runtime` additionally provisions the actual desktop
package's private SQLite datastore from an unrelated working directory in
`local` or `synced` mode;
Windows installs and uninstalls the per-user NSIS package for that proof.
For `--mode synced`, the script supplies only a synthetic remote URL, starts
without private settings or a process mode override, and checks that the
installed executable persists the requested mode. This verifies the packaged
non-default mode without exercising remote connectivity or replication.
`--mobile-runtime` additionally installs/launches on an already-running
emulator or simulator. It never fabricates a desktop session or silently
creates a device.

The script records commands, result validation, artifact sizes/checksums and
the exact verified scope in `report.json`. It never marks interactive WebView
behavior verified. Login, cookies, redirects, forms, uploads, backgrounding,
mobile filesystem behavior across real restarts and device acceptance still
require the corresponding real runtime exercises. Contract fixtures live in
`testdata/packaging`; they are examples, not build evidence.
