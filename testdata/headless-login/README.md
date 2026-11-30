# Generated application proof without TCP or a window

This fixture verifies the real Defender login and protected account routes
through Core's shared HTTP handler and Native's origin adapter. It lives under
`testdata` because its imports belong to a generated application, not the Native
module's ordinary `go test ./...` suite.

The runner requires Linux x86_64, Python 3, the project's Go toolchain, and a
generated app containing **Defender and Native without Tenancy**. Build that
app's production frontend first. Core must contain the target/bootstrap and
asset-path hooks used by Native. It does not need a desktop, WebView, GTK,
WebKit, a Wails CLI, or a network listener for the proof itself.

## Create an app from installable packages

Use a Core CLI built from a checkout containing the target hooks until those
hooks have a published Core version. From a directory outside the application:

```sh
# Set CORE_DIR to the Core checkout and NATIVE_DIR to this Native checkout.
work=$(mktemp -d)
(cd "$CORE_DIR" && go build -o "$work/gorazana" ./cmd/gorazana)
"$work/gorazana" new "$work/app" --core "$CORE_DIR"
"$work/gorazana" add defender native --dir "$work/app"
(cd "$work/app" && npm run build)
python3 "$NATIVE_DIR/testdata/headless-login/run.py" \
  --app-dir "$work/app" --output-dir "$work/proof"
```

`gorazana add` resolves installable package revisions and publishes Native's
generated files. Do not add Tenancy for this fixture: this gate deliberately
exercises Native with the optional tenancy capability absent. Private package
read access is the same as the application's usual Go installation.

## Use local checkouts before publication

The testbench installs the real target templates from the local Native checkout
and the identity descriptor from the local Defender checkout:

```sh
# CORE_DIR, DEFENDER_DIR and NATIVE_DIR are absolute checkout directories.
work=$(mktemp -d)
go install github.com/gzuidhof/tygo@v0.2.21
(cd "$CORE_DIR" && go build -o "$work/gorazana" ./cmd/gorazana)
"$work/gorazana" testbench init --core "$CORE_DIR" --dir "$work/app"
"$work/gorazana" testbench add "$DEFENDER_DIR" "$NATIVE_DIR" --dir "$work/app"
(cd "$work/app" && npm run build)
python3 "$NATIVE_DIR/testdata/headless-login/run.py" \
  --app-dir "$work/app" --output-dir "$work/proof" \
  --replace "github.com/gorazana/core=$CORE_DIR" \
  --replace "github.com/gorazana/native=$NATIVE_DIR"
```

Existing local replacements in the app are carried into the staged modfile;
relative paths are resolved against the original app first. Additional
`--replace MODULE=DIR` flags override them. `--go /path/to/go` selects a specific
toolchain. The supplied app and checkout sources are not modified.

## What the runner verifies

The runner clones source and production assets into a disposable directory,
omitting environment files, application storage, module testbenches,
`node_modules`, and binaries. It adds one synthetic SVG to the cloned active
Defender module, invokes the real Native asset packer, and compiles the fixture
using a separate `proof.mod`. The two `__APP_MODULE__` import tokens in the test
source are replaced with the module name parsed from `go.mod`.

After compiling, it removes the cloned `public`, `core/resources`, and `modules`
directories. The binary runs from another working directory. Its actual
generated native-init dependency prepares the key and extracts the embedded
assets before host config initializers run. No source-tree asset can satisfy
the HTTP checks.

Before `exec`, a Linux seccomp filter makes all IPv4 and IPv6 socket creation
return `EPERM`. The Go test explicitly checks both denied families. The proof
then exercises:

- Actual Defender `/login` through both `server.Handler` and
  `native.OpenBackend` at `wails://localhost`, returning `access/auth/Login`
  and the “Sign in” title.
- Production script/style assets, `/public/site.webmanifest`, both identity
  PNGs, a Core brand icon, and the synthetic active-module icon from the
  extracted bundle alone.
- Normal secure HttpOnly cookies, CSRF bootstrap, CSP, real `/api/login`, and
  authenticated account/user/role/permission pages through the same adapter.
- Rejection of an unrelated origin.
- The real, otherwise-runnable Core HTTP runner remaining disabled while a
  background provider worker starts and drains with `target.Run`.
- Native application-data SQLite and framework storage paths.

`proof.json`, `proof.log`, `build.log`, and `pack-assets.log` remain in the output
directory. Temporary source, keys, sessions, database and test binary are removed
by default. `--keep-work` retains them for debugging. A missing completion report
is a failure even if a framework initializer exits with code zero.

This is a headless application/transport proof. It does not assert that a
WebView accepts custom-scheme secure cookies, demonstrate a native window,
exercise packaged GUI startup, or replace the separately deferred desktop checks.
The tests use the real session/CSRF middleware but manage their request cookies
explicitly, as ordinary HTTP feature tests do.

## Linux CI invocation

After generating the Defender + Native app and running `npm run build`, invoke
the same Python command with an output directory such as
`$RUNNER_TEMP/headless-login-proof`. Archive that directory on failure or
success as desired. The normal Native unit suite remains independent of this
generated-app gate.
