# Native v0.2.0 packaging verification

The first complete platform proof passed on 2026-12-01 at candidate
`1a3e34fa9c438771c4891dd02493acf7672d64d1`:
[manual run 46616091918](https://github.com/gorazana/native/actions/runs/46616091918).
Every required verification job succeeded. Its release job was skipped because
the dispatch requested `release_minor=false` on the candidate branch.

The final release path reruns every gate on the exact `main` commit before
creating the immutable tag. That run also covers the subsequent package-name
normalization and v0.2.0 manifest/capability changes. The release script checks
the actual commit marker, current main identity, next minor version, package
identity and existing tags. An earlier candidate proof cannot authorize a tag
for another commit.

## Pins and actual package evidence

Every job used Go **1.26.11**, Goravel **v1.18.0**, and Wails **v3.0.0**.
Generated applications used released Core v0.6.0 at
`40ce135e46560568f2f4491090ffce6b68e148b5` and the checked-out Native candidate.

| Target / host | Manager | Package and checks | Candidate job |
| --- | --- | --- | --- |
| Linux amd64 / Linux amd64 | npm | `.deb` structure, architecture, executable, fresh local and synced provisioning from the extracted package | [142533459831](https://github.com/gorazana/native/actions/runs/46616091918/job/142533459831) |
| Windows amd64 / Windows amd64 | npm | NSIS installer, silent installation, fresh local and synced provisioning from the installed executable, silent uninstall | [142533459750](https://github.com/gorazana/native/actions/runs/46616091918/job/142533459750) |
| macOS arm64 / macOS arm64 | pnpm | `.dmg` mount, Applications shortcut, application signature verification, fresh local and synced provisioning | [142533459823](https://github.com/gorazana/native/actions/runs/46616091918/job/142533459823) |
| Android arm64 / Linux amd64 | npm | Debug APK integrity, requested native library, application ID, version name/code and declared debug signing | [142533459668](https://github.com/gorazana/native/actions/runs/46616091918/job/142533459668) |
| iOS arm64 simulator / macOS arm64 | pnpm | `.app.zip` integrity and path containment, executable, application ID/version, ad-hoc signature verification | [142533459801](https://github.com/gorazana/native/actions/runs/46616091918/job/142533459801) |

The same run passed the Linux package/runtime suite and the independent Windows
package/generated-app testbench. Artifact reports contain the exact request,
manifest validation result, byte sizes and SHA-256 hashes. Uploaded evidence
includes package files and JSON reports; private runtime keys and databases
stay outside the upload selection.

The owned `build/native/contract.json` advertises only these host/architecture
tuples. Additional recipes or architecture branches in source do not imply
advertised support.

## Mode coverage

Desktop proofs run the packaged executable's `artisan migrate` from an unrelated
working directory with a fresh private storage root. They require one settings
file, application key and nonempty SQLite database. `NATIVE_MODE` is empty and
there are no previous settings, so the persisted mode proves the packaged
linker default. The synced fixture supplies only the synthetic URL
`https://native-proof.invalid`; it does not contact a server.

All four modes are advertised as **build capabilities**. Every platform recipe
uses the same compiler path; the mode changes the validated linker string and
artifact identity. Existing unit tests cover private-setting precedence,
client isolation and remote-db configuration/storage routing. Actual desktop
provisioning covers local and synced. Live client authentication, PostgreSQL
connectivity and replication require separate configured runtime acceptance.

## Experimental and signing boundaries

Android APK and iOS simulator packages remain experimental. These jobs verify
package construction and contents, without launching a mobile device or
simulator. Wails v3.0.0's Android bridge does not forward ordinary HTTP request
bodies into the embedded backend; local, remote-db and synced forms, login
POSTs and uploads need additional transport work before runtime acceptance.

Desktop provisioning uses the headless Artisan path. WebView interactions,
windowed login/forms/uploads, external-browser launch, GUI performance and
production synchronization remain separate acceptance work.

Linux packages and Windows applications/installers are unsigned. macOS and
iOS simulator applications have ad-hoc signatures; the DMG/ZIP containers are
unsigned. Android uses a development debug signature. Developer ID signing,
notarization, Authenticode, production mobile signing and store submission are
outside this release's verified recipes.

## Reproduce the release gate

Prepare the next minor version in both package descriptors, commit it to main
with `[release:next-minor]`, then dispatch:

```sh
gh workflow run ci.yml --repo gorazana/native --ref main -f release_minor=true
```

The workflow requires all seven verification jobs to report success, including
Windows and all five package jobs. A skipped, failed or cancelled job prevents
tagging. Windows jobs and the complete package matrix run only on tags or manual
dispatch; ordinary pushes still run the Linux verification suite.
