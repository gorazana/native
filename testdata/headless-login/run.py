#!/usr/bin/env python3
"""Run real generated-app authentication with extracted assets and no TCP."""

import argparse
import ctypes
import errno
import json
import os
from pathlib import Path
import platform
import shutil
import subprocess
import sys
import tempfile


class Filter(ctypes.Structure):
    _fields_ = [('code', ctypes.c_ushort), ('jt', ctypes.c_ubyte), ('jf', ctypes.c_ubyte), ('k', ctypes.c_uint)]


class Program(ctypes.Structure):
    _fields_ = [('len', ctypes.c_ushort), ('filter', ctypes.POINTER(Filter))]


def deny_internet_sockets():
    # Pin the x86_64 ABI and deny socket(AF_INET/AF_INET6, ...) with EPERM.
    # Installed before exec: the Go runtime and all package init functions inherit it.
    instructions = (Filter * 10)(
        Filter(0x20, 0, 0, 4), Filter(0x15, 1, 0, 0xC000003E), Filter(0x06, 0, 0, 0x80000000),
        Filter(0x20, 0, 0, 0), Filter(0x15, 0, 3, 41), Filter(0x20, 0, 0, 16),
        Filter(0x15, 2, 0, 2), Filter(0x15, 1, 0, 10), Filter(0x06, 0, 0, 0x7FFF0000),
        Filter(0x06, 0, 0, 0x00050000 | errno.EPERM),
    )
    program = Program(len(instructions), instructions)
    libc = ctypes.CDLL(None, use_errno=True)
    if libc.prctl(38, 1, 0, 0, 0) or libc.prctl(22, 2, ctypes.byref(program), 0, 0):
        raise OSError(ctypes.get_errno(), 'install seccomp filter')


def ignored(directory, names):
    omitted = {'.git', '.testbench', '_testbench', '.gorazana-backup', 'node_modules', 'vendor', 'bin', 'storage'}
    return [name for name in names if name in omitted or name.startswith('.env') or name.endswith('.test')]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--app-dir', required=True, type=Path, help='Generated app with Defender and Native installed; no Tenancy')
    parser.add_argument('--output-dir', type=Path, help='Logs/report directory, outside the supplied app; defaults to a temporary directory')
    parser.add_argument('--replace', action='append', default=[], metavar='MODULE=DIR', help='Optional local Go replacement; may repeat')
    parser.add_argument('--go', default='go', help='Go executable (default: PATH)')
    parser.add_argument('--keep-work', action='store_true', help='Retain the disposable staged app and runtime data for debugging')
    args = parser.parse_args()
    if sys.platform != 'linux' or platform.machine() not in ('x86_64', 'amd64'):
        parser.error('the seccomp proof requires Linux x86_64')
    original = args.app_dir.resolve(strict=True)
    output = (args.output_dir or Path(tempfile.mkdtemp(prefix='native-headless-results-'))).resolve()
    if output == original or original in output.parents:
        parser.error('--output-dir must be outside --app-dir')
    output.mkdir(parents=True, exist_ok=True)
    required = ['go.mod', 'bootstrap/app.go', 'bootstrap/modules.go', 'config/native_target.go',
                'internal/nativeinit/init.go', 'internal/nativeassets/assets.go', 'public/build/.vite/manifest.json']
    for name in required:
        if not (original / name).is_file():
            parser.error(f'missing {name}; install Native target templates and build the frontend first')

    env = dict(os.environ, GOWORK='off')
    definition = subprocess.run([args.go, 'mod', 'edit', '-json'], cwd=original, env=env,
                                text=True, check=True, stdout=subprocess.PIPE)
    definition = json.loads(definition.stdout)
    module = definition['Module']['Path']
    local_replaces = []
    for replacement in definition.get('Replace') or []:
        if replacement['New'].get('Version'):
            continue
        old = replacement['Old']['Path']
        if replacement['Old'].get('Version'):
            old += '@' + replacement['Old']['Version']
        path = Path(replacement['New']['Path'])
        path = path if path.is_absolute() else original / path
        local_replaces.append(old + '=' + str(path.resolve(strict=True)))
    for replacement in args.replace:
        module_path, separator, local = replacement.partition('=')
        if not separator or not module_path or not local:
            parser.error('--replace must be MODULE=DIR')
        local_replaces.append(module_path + '=' + str(Path(local).resolve(strict=True)))

    work = Path(tempfile.mkdtemp(prefix='work-', dir=output))
    app = work / 'app'
    try:
        # Dereference module checkout links into this disposable copy before
        # writing its synthetic icon, so no installed source is modified.
        shutil.copytree(original, app, ignore=ignored)
        shutil.copy2(app / 'go.mod', app / 'proof.mod')
        if (app / 'go.sum').exists():
            shutil.copy2(app / 'go.sum', app / 'proof.sum')

        def run_logged(name, command):
            with (output / name).open('w') as log:
                log.write(json.dumps(command) + '\n')
                log.flush()
                result = subprocess.run(command, cwd=app, env=env, stdout=log, stderr=subprocess.STDOUT)
            if result.returncode:
                print((output / name).read_text(), file=sys.stderr)
                raise RuntimeError(f'{name} failed with exit {result.returncode}')

        if local_replaces:
            run_logged('replacements.log', [args.go, 'mod', 'edit', '-modfile=proof.mod'] + ['-replace=' + value for value in local_replaces])

        # Defender currently has no owned icon, so give the active descriptor a
        # synthetic one only inside this copy and exercise the real packer.
        candidates = [path for path in (app / 'modules').rglob('access') if path.is_dir() and (path / 'module.go').exists()]
        if len(candidates) != 1:
            raise RuntimeError('expected one installed Defender/access directory in the generated app')
        icon = candidates[0] / 'resources/brand/icons/native-proof-module.svg'
        icon.parent.mkdir(parents=True, exist_ok=True)
        icon.write_text('<svg xmlns="http://www.w3.org/2000/svg"><title>headless-module-icon</title></svg>\n')
        run_logged('pack-assets.log', [args.go, 'run', '-mod=mod', '-modfile=proof.mod',
                   'github.com/gorazana/native/cmd/pack-assets', '-root', '.', '-active', 'access,native',
                   '-public', 'public', '-resources', 'core/resources', '-out', 'internal/nativeassets/data'])

        source = Path(__file__).with_name('login_test.go.stub').read_text()
        if source.count('__APP_MODULE__') != 2:
            raise RuntimeError('unexpected proof template import tokens')
        fixture = app / 'tests/nativeproof'
        fixture.mkdir(parents=True, exist_ok=True)
        (fixture / 'login_test.go').write_text(source.replace('__APP_MODULE__', module))
        binary = work / 'headless-login.test'
        run_logged('build.log', [args.go, 'test', '-mod=mod', '-modfile=proof.mod', '-tags=native', '-c', '-o', str(binary), './tests/nativeproof'])

        # Only the binary's embedded assets may satisfy subsequent requests.
        for relative in ['public', 'core/resources', 'modules']:
            shutil.rmtree(app / relative)
        runtime = work / 'runtime'
        runtime.mkdir()
        run_env = dict(env, XDG_CONFIG_HOME=str(runtime / 'config'), XDG_CACHE_HOME=str(runtime / 'cache'),
                       XDG_DATA_HOME=str(runtime / 'data'), GORAZANA_NO_TCP='1', GORAZANA_PROOF_APP=str(app))
        for key in ('APP_KEY', 'APP_URL', 'NATIVE_SETTINGS', 'NATIVE_MODE', 'NATIVE_REMOTE_URL'):
            run_env.pop(key, None)
        result = subprocess.run([str(binary), '-test.run=^TestRealDefenderThroughNativeHandlerWithoutTCP$', '-test.v'],
                                cwd=runtime, env=run_env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                                text=True, preexec_fn=deny_internet_sockets, timeout=45)
        (output / 'proof.log').write_text(result.stdout)
        marker = 'HEADLESS_NATIVE_PROOF '
        proof = next((json.loads(line.split(marker, 1)[1]) for line in result.stdout.splitlines() if marker in line), None)
        if result.returncode != 0 or proof is None:
            print(result.stdout, file=sys.stderr)
            raise RuntimeError('proof failed or exited without its completion report')
        (output / 'proof.json').write_text(json.dumps(proof, indent=2) + '\n')
        print(json.dumps(proof, indent=2))
        print(f'Proof logs and report: {output}')
        return 0
    finally:
        if not args.keep_work:
            shutil.rmtree(work)


if __name__ == '__main__':
    try:
        raise SystemExit(main())
    except (OSError, RuntimeError, subprocess.SubprocessError) as error:
        print(error, file=sys.stderr)
        raise SystemExit(1)
