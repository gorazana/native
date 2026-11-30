import assert from 'node:assert/strict'
import { mkdtemp, rm, writeFile } from 'node:fs/promises'
import { createRequire } from 'node:module'
import { join, resolve } from 'node:path'
import { pathToFileURL } from 'node:url'

const [appArg, outputArg] = process.argv.slice(2)
if (!appArg || !outputArg) throw new Error('Usage: node testdata/device-bundle/run.mjs <generated-app> <new-output-directory>')
const app = resolve(appArg)
const output = resolve(outputArg)
const require = createRequire(join(app, 'package.json'))
const { build } = await import(pathToFileURL(require.resolve('vite')).href)
const fixture = await mkdtemp(join(app, '.native-device-bundle-'))
try {
  const entry = join(fixture, 'entry.ts')
  await writeFile(entry, "import { nativeDevice } from '@native/device'\nvoid nativeDevice()\n")
  const result = await build({
    root: app,
    configFile: join(app, 'vite.config.ts'),
    build: { outDir: output, emptyOutDir: false, rollupOptions: { input: entry } },
  })
  const bundles = Array.isArray(result) ? result : [result]
  const chunks = bundles.flatMap(bundle => bundle.output).filter(item => item.type === 'chunk')
  const sdk = chunks.find(chunk => Object.keys(chunk.modules).some(name => name.endsWith('/resources/assets/wails-v3.0.0/runtime.js')))
  assert.ok(sdk?.isDynamicEntry, 'The pinned Wails SDK must be a lazy Vite chunk')
  assert.ok(chunks.some(chunk => chunk.isEntry && chunk.dynamicImports.includes(sdk.fileName)), 'The real device helper must import the SDK chunk')
  console.log(`Device helper resolves through the generated app aliases; pinned Wails SDK is lazy chunk ${sdk.fileName}.`)
} finally {
  await rm(fixture, { recursive: true, force: true })
}
