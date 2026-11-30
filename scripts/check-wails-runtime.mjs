import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { readFile } from 'node:fs/promises'

const root = new URL('../', import.meta.url)
const vendor = new URL('resources/assets/wails-v3.0.0/', root)
const provenance = JSON.parse(await readFile(new URL('UPSTREAM.json', vendor), 'utf8'))
const goMod = await readFile(new URL('go.mod', root), 'utf8')
const goSum = await readFile(new URL('go.sum', root), 'utf8')
assert.equal(provenance.module, 'github.com/wailsapp/wails/v3')
assert.equal(provenance.version, 'v3.0.0')
assert.equal(provenance.source, 'internal/assetserver/bundledassets/runtime.js')
assert.match(goMod, /^\s*github\.com\/wailsapp\/wails\/v3 v3\.0\.0\s*$/m)
assert.ok(goSum.split('\n').includes(`${provenance.module} ${provenance.version} ${provenance.moduleSum}`))
assert.equal(provenance.license.file, 'LICENSE')
assert.equal(provenance.license.source, 'LICENSE')
for (const [name, expected] of [['runtime.js', provenance.sha256], ['LICENSE', provenance.license.sha256]]) {
  const contents = await readFile(new URL(name, vendor))
  assert.equal(createHash('sha256').update(contents).digest('hex'), expected, `Vendored Wails ${name} differs from its pinned provenance`)
}
console.log(`Wails ${provenance.version} runtime and MIT license match the pinned module and SHA-256 provenance.`)
