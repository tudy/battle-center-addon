// Opens a clean Chrome window for the Google sign-in and hands that sign-in to the add-on, through Home Assistant.
// Needs Node 22+, Chrome or Edge, HA_URL and HA_TOKEN_FILE. It prints no cookie, token or address.
import { spawn } from 'node:child_process'
import { existsSync, mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

const need = ['SID', 'HSID', 'OSID', 'SSID', 'APISID', 'SAPISID']
const wait = ms => new Promise(r => setTimeout(r, ms))

/** One WebSocket with numbered questions: Home Assistant and Chrome both talk this way. */
async function socket(url, ready) {
  const ws = new WebSocket(url), open = new Map()
  let n = 0
  ws.onmessage = e => { const m = JSON.parse(e.data); open.get(m.id)?.(m); open.delete(m.id); ready?.(m, ws) }
  await new Promise((ok, no) => { ws.onopen = ok; ws.onerror = () => no(Error('cannot connect')) })
  ws.onclose = () => { for (const f of open.values()) f({ error: { message: 'the window or connection closed' } }) }
  return {
    ask: async q => {
      const m = await new Promise(ok => { open.set(++n, ok); ws.send(JSON.stringify({ id: n, ...q })) })
      if (m.error) throw Error(m.error.message)
      return m.result
    }, close: () => ws.close(),
  }
}

/** Reaches the add-on the way the Home Assistant app does, so it needs no open port of its own. */
export async function addon(url, token) {
  let ok, no
  const signedIn = new Promise((a, b) => { ok = a; no = b })
  const ha = await socket(url.replace(/^http/, 'ws') + '/api/websocket', (m, ws) => {
    if (m.type === 'auth_required') ws.send(JSON.stringify({ type: 'auth', access_token: token }))
    if (m.type === 'auth_ok') ok()
    if (m.type === 'auth_invalid') no(Error('Home Assistant refused the token'))
  })
  await signedIn
  const sup = (endpoint, method = 'get') => ha.ask({ type: 'supervisor/api', endpoint, method })
  const slug = (await sup('/addons')).addons.find(a => a.slug.endsWith('_chat_test'))?.slug
  if (!slug) throw Error('the Chat test add-on is not installed')
  const base = url + (await sup(`/addons/${slug}/info`)).ingress_url
  const { session } = await sup('/ingress/session', 'post')
  ha.close()
  return async (path, body) => {
    const r = await fetch(base + path, { method: body ? 'POST' : 'GET', body: body && JSON.stringify(body), headers: { Cookie: 'ingress_session=' + session, 'X-Chat-Test': '1' } })
    if (!r.ok) throw Error(`the add-on answered ${r.status}: ${(await r.text()).slice(0, 200)}`)
    return path.endsWith('.js') ? r.text() : r.json()
  }
}

function browser() {
  const e = process.env
  const found = [e.CHROME, ...[e.ProgramFiles, e['ProgramFiles(x86)'], e.LOCALAPPDATA].flatMap(d => d ? [join(d, 'Google/Chrome/Application/chrome.exe')] : []),
    ...[e['ProgramFiles(x86)'], e.ProgramFiles].flatMap(d => d ? [join(d, 'Microsoft/Edge/Application/msedge.exe')] : [])].find(p => p && existsSync(p))
  if (!found) throw Error('no Chrome or Edge found')
  return found
}

export async function login(call, { start = 'https://accounts.google.com/AccountChooser?continue=https://messages.google.com/web/config', host = 'messages.google.com', args = [], minutes = 10 } = {}) {
  if ((await call('api/state')).step !== 'out') throw Error('the test is already signed in')
  const mint = await call('api/botguard.js')
  const dir = mkdtempSync(join(tmpdir(), 'chat-test-'))
  const chrome = spawn(browser(), ['--remote-debugging-port=0', '--remote-debugging-address=127.0.0.1', `--user-data-dir=${dir}`, '--no-first-run', '--no-default-browser-check', '--disable-sync', '--new-window', ...args, start], { stdio: 'ignore' })
  const ended = new Promise(r => { chrome.on('exit', r); chrome.on('error', r) })
  let dev
  try {
    const file = join(dir, 'DevToolsActivePort')
    for (let i = 0; !existsSync(file) || !readFileSync(file, 'utf8').includes('\n'); i++) { if (i > 60) throw Error('Chrome did not start'); await wait(500) }
    const [port, path] = readFileSync(file, 'utf8').split('\n')
    dev = await socket(`ws://127.0.0.1:${port}${path}`)
    const page = async () => (await dev.ask({ method: 'Target.getTargets' })).targetInfos.find(t => t.type === 'page')
    console.log('Sign in to Google in the new window.')
    let cookies, tab
    for (const end = Date.now() + minutes * 6e4; ; await wait(1000)) {
      if (Date.now() > end) throw Error('nobody signed in')
      tab = await page()
      if (!tab) throw Error('the window was closed')
      if (new URL(tab.url || 'about:blank').hostname !== host) continue
      const all = (await dev.ask({ method: 'Storage.getCookies' })).cookies.filter(c => c.domain === '.google.com' || c.domain.replace(/^\./, '') === host)
      cookies = Object.fromEntries(all.map(c => [c.name, c.value]))
      if (need.every(n => cookies[n])) break
    }
    const { sessionId } = await dev.ask({ method: 'Target.attachToTarget', params: { targetId: tab.targetId, flatten: true } })
    const r = await dev.ask({ sessionId, method: 'Runtime.evaluate', params: { expression: mint, awaitPromise: true, returnByValue: true } })
    const token = r.result?.value?.botguard_token
    if (!token) throw Error('Google\'s browser check gave no answer')
    if (JSON.parse(token).error) throw Error('Google\'s browser check failed: ' + JSON.parse(token).error)
    await call('api/login', { cookies, token })
    console.log('Google sign-in done. Waiting for the emoji.')
    for (let shown = '', end = Date.now() + 5.5 * 6e4; Date.now() < end; await wait(1000)) {
      const s = await call('api/state')
      if (s.emoji && s.emoji !== shown) {
        shown = s.emoji
        console.log('Tap this emoji in Google Messages on the phone:', shown)
        const html = `<meta charset=utf-8><body style="background:#000;color:#F1F4F3;font:500 24px system-ui;text-align:center;padding-top:15vh"><div style="font-size:160px">${shown}</div>Tap this emoji in Google Messages on your phone`
        await dev.ask({ sessionId, method: 'Page.navigate', params: { url: 'data:text/html;charset=utf-8,' + encodeURIComponent(html) } })
      }
      if (s.step === 'pick' || s.step === 'chat') { console.log('Linked.'); return }
      if (s.step === 'out') throw Error('the phone was not linked: ' + s.problem)
    }
    throw Error('the emoji was not tapped in time')
  } finally {
    // The window's profile holds the Google sign-in: close it and delete it, whatever happened.
    await Promise.race([dev?.ask({ method: 'Browser.close' }).catch(() => {}), wait(3000)])
    dev?.close()
    await Promise.race([ended, wait(5000)])
    chrome.kill()
    rmSync(dir, { recursive: true, force: true, maxRetries: 10, retryDelay: 500 })
  }
}

if (process.argv[2] === 'go') {
  login(await addon(process.env.HA_URL.replace(/\/$/, ''), readFileSync(process.env.HA_TOKEN_FILE, 'utf8').trim()))
    .then(() => process.exit(0), e => { console.error('STOPPED:', e.message); process.exit(1) })
}
