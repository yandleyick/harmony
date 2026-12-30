// Run from the extracted verification folder. Node 18+, no dependencies or network.
import { createHash, createPublicKey, verify } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { basename } from 'node:path'

const expectedKey = '51119d65f1e568a27ff397e702a79217d6c74cebb35dd133e78e822451cd32bf'
const expectedManifest = '04ad60ebc5be0ed69c71c5939bbd148b8c24cf5727c65d6edab89b5c101356c2'
const sha256 = data => createHash('sha256').update(data).digest('hex')
const load = name => readFileSync(new URL(name, import.meta.url))
const check = (ok, message) => { if (!ok) throw new Error(message) }

try {
  const inputs = process.argv.slice(2)
  check(inputs.length > 0, 'Pass the path to one or more Harmony 1.3.0 archives.')
  const key = createPublicKey(load('harmony-release-public.pem'))
  check(key.asymmetricKeyType === 'ec' &&
    sha256(key.export({ format: 'der', type: 'spki' })) === expectedKey, 'Unexpected release key')
  const signed = (name, data) => check(
    verify('sha256', data, key, load(name + '.sig')), 'Invalid signature for ' + name)
  const manifest = load('SHA256SUMS.txt')
  signed('SHA256SUMS.txt', manifest)
  check(sha256(manifest) === expectedManifest, 'Unexpected checksum list')
  const files = new Map()
  for (const line of manifest.toString('utf8').trimEnd().split('\n')) {
    const m = /^([a-f0-9]{64})  (harmony-1\.3\.0-(?:(?:linux|macos)-(?:amd64|arm64)\.tar\.gz|windows-(?:amd64|arm64)-signed\.zip))$/.exec(line)
    check(m && !files.has(m[2]), 'Invalid checksum entry')
    files.set(m[2], m[1])
  }
  check(files.size === 6, 'Expected six packages')
  const matches = new Set()
  for (const path of inputs) {
    const name = basename(path)
    check(files.has(name), 'Unknown archive name. Keep the original download name.')
    check(!matches.has(name), 'Duplicate input archive')
    const archive = readFileSync(path)
    signed(name, archive)
    check(sha256(archive) === files.get(name), 'Wrong checksum for ' + name)
    matches.add(name)
  }
  for (const name of matches) console.log('Verified signature and SHA-256 for ' + name)
  console.log('Verified the signed checksum list. Timestamp and operating system checks are separate.')
} catch (error) {
  console.error('Verification failed. ' + error.message)
  process.exitCode = 1
}
