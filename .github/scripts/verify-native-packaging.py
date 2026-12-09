#!/usr/bin/env python3
"""Exercise an installed Native target with real platform tools.

The application and dependencies must already be generated/installed. This
script does not advertise contract capabilities or treat compilation as a
WebView runtime test. It preserves JSON evidence and command logs for CI.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
from pathlib import Path
import plistlib
import platform
import re
import shutil
import subprocess
import sys
import tempfile
import time
import zipfile


def configure_output() -> None:
    # Windows pipes may default to a legacy code page even when the child tools
    # emit UTF-8. Keep their Unicode diagnostics printable in hosted CI logs.
    for stream in (sys.stdout, sys.stderr):
        stream.reconfigure(encoding="utf-8", errors="replace")


def main() -> None:
    configure_output()
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--app", "--app-dir", required=True, type=Path)
    parser.add_argument("--target", required=True, choices=["linux", "darwin", "windows", "android", "ios"])
    parser.add_argument("--arch", required=True, choices=["amd64", "arm64"])
    parser.add_argument("--manager", required=True, choices=["npm", "pnpm"])
    parser.add_argument("--output", "--output-dir", required=True, type=Path)
    parser.add_argument("--mode", default="local", choices=["local", "client", "remote-db", "synced"])
    parser.add_argument("--installed-runtime", action="store_true", help="Run local or synced headless provisioning from the actual desktop package; Windows also installs/uninstalls its NSIS package")
    parser.add_argument("--mobile-runtime", action="store_true", help="Install/launch on an already running Android emulator or iOS simulator")
    args = parser.parse_args()
    app, evidence = args.app.resolve(), args.output.resolve()
    evidence.mkdir(parents=True, exist_ok=False)
    staging = evidence / "fresh artifacts with spaces"
    staging.mkdir()
    metadata = json.loads((app / "build/native/package.json").read_text(encoding="utf-8"))
    formats = {"linux": "deb", "darwin": "dmg", "windows": "nsis", "android": "apk", "ios": "app.zip"}
    destination = {"android": "debug", "ios": "simulator"}.get(args.target, "desktop")
    request = dict(schema=1, manager=args.manager, target=args.target, arch=args.arch, mode=args.mode,
                   format=formats[args.target], destination=destination, output_dir=str(staging))
    request_file = evidence / "request.json"
    request_file.write_text(json.dumps(request, indent=2) + "\n", encoding="utf-8")
    env = dict(os.environ, GORAZANA_NATIVE_BUILD_REQUEST=str(request_file), GORAZANA_TESTBENCH="1")
    for name in ["GOOS", "GOARCH", "CGO_ENABLED", "CC", "CXX", "CGO_CFLAGS", "CGO_LDFLAGS", "GOFLAGS"]:
        env.pop(name, None)
    env["GOTOOLCHAIN"] = "local"
    report = dict(schema=1, request=request, host=f"{platform.system()}/{platform.machine()}",
                  build_verified=False, interactive_webview_verified=False, runtime="not executed", artifacts=[])
    commands: list[dict] = []

    def run(command: list[str] | str, cwd: Path = app, overrides: dict | None = None) -> bytes:
        print("+", json.dumps(command), flush=True)
        result = subprocess.run(command, cwd=cwd, env=dict(env, **(overrides or {})), stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        print(result.stdout.decode("utf-8", errors="replace"), end="", flush=True)
        commands.append(dict(command=command, cwd=str(cwd), exit_code=result.returncode,
                             output=result.stdout.decode("utf-8", errors="replace")))
        (evidence / "commands.json").write_text(json.dumps(commands, indent=2) + "\n", encoding="utf-8")
        result.check_returncode()
        return result.stdout

    def provision(executable: Path) -> None:
        if args.mode not in ["local", "synced"]:
            raise RuntimeError("headless package provisioning requires local or synced mode; other modes need separately provisioned private settings")
        home = evidence / "private runtime"
        home.mkdir()
        runtime_env = dict(HOME=str(home), USERPROFILE=str(home), APPDATA=str(home / "config"), LOCALAPPDATA=str(home / "data"),
                           XDG_CONFIG_HOME=str(home / "config"), XDG_CACHE_HOME=str(home / "cache"), XDG_DATA_HOME=str(home / "data"),
                           NATIVE_SETTINGS="", NATIVE_MODE="", NATIVE_REMOTE_URL="", DISPLAY="", WAYLAND_DISPLAY="",
                           # The proof app installs Native alone: no security
                           # provider. A packaged app runs with APP_ENV=production,
                           # where core v0.9.0 refuses open mode unless the
                           # operator opts in (core upgrade guide, R59.5).
                           CORE_SECURITY_OPEN="true")
        if args.mode == "synced":
            # Satisfy mode validation without a mode override or existing
            # settings. Artisan migration uses SQLite and does not connect to
            # this synthetic endpoint or exercise a replication service.
            runtime_env["NATIVE_REMOTE_URL"] = "https://native-proof.invalid"
        unrelated = evidence / "unrelated working directory"
        unrelated.mkdir()
        run([str(executable), "artisan", "migrate"], unrelated, runtime_env)
        stores = list(home.rglob("app.sqlite"))
        settings = list(home.rglob("settings.json"))
        keys = list(home.rglob("app.key"))
        if len(stores) != 1 or stores[0].stat().st_size == 0 or len(settings) != 1 or len(keys) != 1:
            raise RuntimeError("installed package did not provision one private Native store/key/settings set")
        if json.loads(settings[0].read_text(encoding="utf-8"))["mode"] != args.mode:
            raise RuntimeError("installed binary lost the packaged mode default")
        report["runtime"] = "headless installed-package provisioning verified; WebView not opened"
        report["packaged_mode_default_verified"] = args.mode
        if args.mode == "synced":
            report["runtime"] += "; remote connectivity and replication not exercised"
        report["private_store"] = str(stores[0].relative_to(evidence))

    try:
        task = ("mobile:" if args.target in ["android", "ios"] else "package:") + args.target
        run(["wails3", "task", "--taskfile", "Taskfile.native.yml", task])
        result = json.loads((staging / "artifacts.json").read_text(encoding="utf-8"))
        for field in ["schema", "target", "arch", "mode", "destination"]:
            if result[field] != request[field]:
                raise RuntimeError(f"result field {field} differs from the request")
        if result["experimental"] != (args.target in ["android", "ios"]):
            raise RuntimeError("incorrect experimental status")
        if len(result["artifacts"]) != 1:
            raise RuntimeError("expected one concrete package")
        artifact = result["artifacts"][0]
        relative = Path(artifact["path"])
        if relative.is_absolute() or len(relative.parts) != 1 or artifact["format"] != request["format"]:
            raise RuntimeError("invalid artifact path or format")
        package = staging / relative
        if package.is_symlink() or not package.is_file() or package.stat().st_size == 0:
            raise RuntimeError("package is not a new nonempty regular file")
        if package.resolve().parent != staging:
            raise RuntimeError("artifact escaped staging")
        extension = {"deb": ".deb", "dmg": ".dmg", "nsis": "-installer.exe", "apk": "-debug.apk", "app.zip": ".app.zip"}[request["format"]]
        suffix = f"-{args.target}-{args.arch}-{args.mode}{extension}"
        if not package.name.endswith(suffix):
            raise RuntimeError("artifact filename differs from the requested target, architecture or mode")
        # Native resolves Core's application name for platform packaging. Read
        # that resolved name from its checked artifact identity, without
        # duplicating the normalizer or changing the stable metadata app_id.
        package_name = package.name[:-len(suffix)]
        if not re.fullmatch(r"[a-z][a-z0-9.-]{1,79}", package_name) or package_name.endswith("."):
            raise RuntimeError("artifact has an unsafe resolved package name")
        report["package_name"] = package_name
        with package.open("rb") as stream:
            digest = hashlib.file_digest(stream, "sha256").hexdigest()
        report["artifacts"] = [dict(artifact, size=package.stat().st_size, sha256=digest)]
        if args.target == "linux":
            run(["dpkg-deb", "--info", str(package)])
            if run(["dpkg-deb", "-f", str(package), "Architecture"]).decode().strip() != args.arch:
                raise RuntimeError("deb architecture differs from the request")
            extracted = evidence / "extracted package"
            run(["dpkg-deb", "--extract", str(package), str(extracted)])
            binary = extracted / "usr/bin" / package_name
            if not binary.is_file() or not os.access(binary, os.X_OK):
                raise RuntimeError("deb has no executable application")
            if args.installed_runtime:
                provision(binary)
        elif args.target == "darwin":
            mount = evidence / "mounted dmg"
            mount.mkdir()
            run(["hdiutil", "attach", "-readonly", "-nobrowse", "-mountpoint", str(mount), str(package)])
            try:
                bundle = mount / (package_name + ".app")
                run(["codesign", "--verify", "--deep", "--strict", str(bundle)])
                if not (mount / "Applications").is_symlink():
                    raise RuntimeError("DMG lacks its Applications install shortcut")
                if args.installed_runtime:
                    provision(bundle / "Contents/MacOS" / package_name)
            finally:
                run(["hdiutil", "detach", str(mount)])
        elif args.target == "windows":
            if package.read_bytes()[:2] != b"MZ":
                raise RuntimeError("installer is not a Windows executable")
            if args.installed_runtime:
                installed = evidence / "installed application"
                # NSIS requires its final /D= path unquoted, even with spaces.
                # Pass a raw Windows CreateProcess command line (shell=False),
                # quoting only the executable, not Python's whole /D= token.
                run(subprocess.list2cmdline([str(package)]) + " /S /D=" + str(installed))
                try:
                    provision(installed / (package_name + ".exe"))
                finally:
                    uninstaller = installed / "uninstall.exe"
                    if uninstaller.exists():
                        run(subprocess.list2cmdline([str(uninstaller)]) + " /S _?=" + str(installed))
        elif args.target == "android":
            abi = {"amd64": "x86_64", "arm64": "arm64-v8a"}[args.arch]
            with zipfile.ZipFile(package) as archive:
                if archive.testzip() or f"lib/{abi}/libwails.so" not in archive.namelist():
                    raise RuntimeError("APK is corrupt or missing its requested Go shared library")
            if artifact["signing"] != "debug":
                raise RuntimeError("Android result did not identify debug signing")
            app_id = metadata["mobile_application_id"] or "app.gorazana.x" + hashlib.sha256(metadata["app_id"].encode()).hexdigest()[:24]
            sdk = Path(env.get("ANDROID_HOME") or env.get("ANDROID_SDK_ROOT", ""))
            aapt_candidates = list((sdk / "build-tools").glob("*/aapt"))
            if not aapt_candidates:
                raise RuntimeError("Android build-tools aapt is required for packaged manifest verification")
            aapt = max(aapt_candidates, key=lambda path: tuple(int(value) for value in path.parent.name.split(".") if value.isdigit()))
            badging = run([str(aapt), "dump", "badging", str(package)]).decode()
            declared = re.search(r"^package: name='([^']+)' versionCode='([^']+)' versionName='([^']+)'", badging, re.MULTILINE)
            major, minor, patch = map(int, metadata["version"].split("."))
            expected_code = str(major * 1000000 + minor * 1000 + patch + 1)
            if not declared or declared.groups() != (app_id, expected_code, metadata["version"]):
                raise RuntimeError("packaged Android ID/version differs from Native metadata")
            report["mobile_metadata"] = dict(application_id=app_id, version_name=metadata["version"], version_code=int(expected_code))
            if args.mobile_runtime:
                run(["adb", "install", "-r", str(package)])
                run(["adb", "shell", "am", "start", "-W", "-n", app_id + "/com.wails.app.MainActivity"])
                # Settings are written during preparation, before the native
                # window is constructed. This is startup/storage evidence only.
                for attempt in range(20):
                    check = subprocess.run(["adb", "shell", "run-as", app_id, "find", "files", "-name", "settings.json"], capture_output=True)
                    if check.returncode == 0 and b"settings.json" in check.stdout:
                        run(["adb", "shell", "pidof", app_id])
                        report["runtime"] = "Android process launch and private settings creation verified; UI interactions not verified"
                        break
                    time.sleep(1)
                else:
                    raise RuntimeError("Android launch did not create private settings")
        else:
            extracted = evidence / "extracted simulator"
            with zipfile.ZipFile(package) as archive:
                if archive.testzip():
                    raise RuntimeError("simulator archive is corrupt")
                for entry in archive.infolist():
                    destination_path = (extracted / entry.filename).resolve()
                    if not destination_path.is_relative_to(extracted.resolve()):
                        raise RuntimeError("simulator archive contains an escaping path")
                    archive.extract(entry, extracted)
                    destination_path.chmod((entry.external_attr >> 16) & 0o777)
            bundle = extracted / (package_name + ".app")
            info = plistlib.loads((bundle / "Info.plist").read_bytes())
            app_id = metadata["mobile_application_id"] or "app.gorazana.x" + hashlib.sha256(metadata["app_id"].encode()).hexdigest()[:24]
            if info["CFBundleIdentifier"] != app_id or info["CFBundleShortVersionString"] != metadata["version"] or info["CFBundleVersion"] != metadata["version"]:
                raise RuntimeError("packaged iOS bundle ID/version differs from Native metadata")
            report["mobile_metadata"] = dict(application_id=app_id, version=metadata["version"])
            run(["codesign", "--verify", "--deep", "--strict", str(bundle)])
            if artifact.get("application_signing") != "ad-hoc" or not (bundle / info["CFBundleExecutable"]).is_file():
                raise RuntimeError("simulator bundle lacks its executable or ad-hoc signature status")
            if args.mobile_runtime:
                run(["xcrun", "simctl", "install", "booted", str(bundle)])
                run(["xcrun", "simctl", "launch", "booted", info["CFBundleIdentifier"]])
                report["runtime"] = "iOS simulator install/launch command succeeded; UI interactions not verified"
        report["build_verified"] = True
    finally:
        (evidence / "report.json").write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
    print(json.dumps(report, indent=2))


if __name__ == "__main__":
    main()
