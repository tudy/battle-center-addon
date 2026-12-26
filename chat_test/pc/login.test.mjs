// Walks login.mjs with a real browser, a pretend Google page and a pretend add-on behind a pretend Home Assistant login.
import test from 'node:test'
import assert from 'node:assert/strict'
import { createServer } from 'node:http'
import { readdirSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { login } from './login.mjs'

const names = ['SID', 'HSID', 'OSID', 'SSID', 'APISID', 'SAPISID']
const left = () => readdirSync(tmpdir()).filter(n => n.startsWith('chat-test-')).length

async function walk(mint) {
  const google = createServer((q, r) => { r.setHeader('Set-Cookie', names.map(n => `${n}=v-${n}; HttpOnly`)); r.end('<p>signed in') })
  await new Promise(r => google.listen(0, '127.0.0.1', r))
  let step = 'out', got, asked = 0
  const call = async (path, body) => {
    if (path === 'api/botguard.js') return mint
    if (path === 'api/login') { got = body; step = 'pairing'; return true }
    if (step === 'pairing' && ++asked > 2) step = 'pick'
    return { step, emoji: step === 'pairing' ? '🦊' : '' }
  }
  const before = left()
  try {
    await login(call, { start: `http://127.0.0.1:${google.address().port}/`, host: '127.0.0.1', args: ['--headless', '--no-sandbox'], minutes: 0.3 })
  } finally {
    google.close()
    assert.equal(left(), before, 'the window\'s profile was left behind')
  }
  return got
}

test('hands over the six cookies and the browser check, then cleans up', async () => {
  const got = await walk(`(async()=>({botguard_token:JSON.stringify({token:'t',salt:'s'})}))()`)
  assert.deepEqual(names.map(n => got.cookies[n]), names.map(n => 'v-' + n))
  assert.equal(JSON.parse(got.token).token, 't')
})

test('stops and cleans up when the browser check fails', async () => {
  await assert.rejects(walk(`(async()=>({botguard_token:JSON.stringify({error:'timed out'})}))()`), /browser check failed: timed out/)
})
