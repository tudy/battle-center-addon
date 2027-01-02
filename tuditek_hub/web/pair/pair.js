// The Devices page (contract/pair). It lists every key the caller may see: whose it is, when it was last seen, Remove and
// Undo (VF7). Below, a one-time code as a QR, and which device took it (QR1). The owner first says whose device it makes
// (BCX6h: a person, a new person or the house).
import { svg } from '/pair/qr.js';

const KEY = 'hubKey'; // the same sign-in the other hub pages keep
const HOUSE = ''; // a device with no person belongs to the house
const NEW = '+new';
const $ = id => document.getElementById(id);
const auth = () => ({ Authorization: 'Bearer ' + (localStorage.getItem(KEY) || '') });
const json = body => ({ method: 'POST', headers: { ...auth(), 'Content-Type': 'application/json' }, body: JSON.stringify(body), cache: 'no-store' });
let timer = 0;
let undoTimer = 0;
let who = { owner: false, me: '', self: '', people: [], devices: [] };

// One panel at a time: status (loading, sign-in, error), pair (the button), whose (pick a person), show (the QR) or result.
function view(name, text) {
  clearInterval(timer);
  $('status').hidden = name !== 'status' && name !== 'signin' && name !== 'error';
  $('pair').hidden = name !== 'pair';
  $('whose').hidden = name !== 'whose';
  $('show').hidden = name !== 'show';
  $('result').hidden = name !== 'result';
  $('key-form').hidden = name !== 'signin';
  $('retry').hidden = name !== 'error';
  if (name === 'result') $('result-text').textContent = text;
  else if (name !== 'show' && name !== 'whose' && name !== 'pair') $('status-text').textContent = text;
}

const nameOf = id => id === HOUSE ? 'House' : (who.people.find(p => p.id === id) || { name: 'someone' }).name;

// Options for a "whose" select: the people this caller may pick, then House (and New person on the first step).
function options(sel, current, withNew) {
  sel.replaceChildren();
  const add = (value, text) => { const o = document.createElement('option'); o.value = value; o.textContent = text; sel.append(o); };
  who.people.forEach(p => add(p.id, p.name)); // names are drawn as text, never as markup
  if (withNew) add(NEW, 'New person…');
  add(HOUSE, 'House (wall tablet, TV)');
  sel.value = current;
}

const day = s => new Date(s * 1000).toLocaleDateString([], { day: 'numeric', month: 'short', year: 'numeric' });
const clock = s => new Date(s * 1000).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' });
const when = s => day(s) === day(Date.now() / 1000) ? clock(s) + ' today' : day(s);
const seen = d => d.seen ? `last seen ${when(d.seen)}` : `paired ${when(d.created)}, not seen yet`;

const node = (tag, props, ...kids) => { const n = Object.assign(document.createElement(tag), props); n.append(...kids); return n; }; // every name is drawn as text
const button = (text, label, onclick, cls = '') => { const b = node('button', { type: 'button', className: 'rn-btn ' + cls, textContent: text, onclick }); b.setAttribute('aria-label', label); return b; };

function drawDevices() {
  clearTimeout(undoTimer);
  $('devices').hidden = false;
  const gone = who.devices.filter(d => d.undoUntil);
  if (gone.length) undoTimer = setTimeout(load, Math.max(1, Math.min(...gone.map(d => d.undoUntil)) - Date.now() / 1000 + 1) * 1000); // Undo leaves with its ten minutes
  const rows = who.devices.map(d => {
    const li = node('li', { className: 'row', id: 'device-' + d.id });
    if (d.undoUntil) {
      li.append(node('div', {}, node('b', { textContent: d.name }), node('span', { textContent: `Removed. You can undo this until ${clock(d.undoUntil)}.` })),
        button('Undo', `Undo removing ${d.name}`, () => restore(d)));
      return li;
    }
    const mine = d.id === who.self;
    const kind = d.readOnly ? 'Read-only display' : d.person === HOUSE ? 'House device' : `${nameOf(d.person)}'s device`;
    li.append(node('div', {}, node('b', { textContent: d.name }), node('span', { textContent: `${mine ? 'This device. ' : ''}${kind}, ${seen(d)}` })),
      button('Remove', `Remove ${d.name}`, e => remove(d, e.currentTarget), 'danger'));
    if (!d.readOnly && (who.owner || d.person === who.me)) { // a person's own device hands on only that person's devices
      const sel = node('select', { id: 'to-' + d.id });
      options(sel, d.person, false);
      li.append(node('form', { onsubmit: e => { e.preventDefault(); belongs(d, sel.value); } },
        node('label', { htmlFor: sel.id, textContent: 'Belongs to' }), sel, node('button', { className: 'rn-btn', textContent: 'Save' })));
    }
    return li;
  });
  $('device-list').replaceChildren(...rows.length ? rows : [node('li', { className: 'muted', textContent: 'No device is paired yet.' })]);
}

// change sends one change to a device and says how it went. false: nothing changed.
async function change(d, path, init, said) {
  const note = $('devices-note');
  note.textContent = 'Saving…';
  let r;
  try { r = await fetch(path, { headers: auth(), cache: 'no-store', ...init }); }
  catch { note.textContent = 'The hub is not reachable. Nothing was changed. Try again.'; return false; }
  const text = said[r.status] || (r.ok ? said.ok : `Not saved (${r.status}). Try again.`);
  if (await load()) {
    note.textContent = text;
    document.getElementById('device-' + d.id)?.querySelector('button').focus(); // the list was drawn again: a keyboard stays where it was
  }
  return r.ok;
}

async function remove(d, b) {
  if (d.id === who.self && !b.dataset.sure) { // it signs this page out, and the Undo is then on another device
    b.dataset.sure = '1';
    b.textContent = 'Sign this device out?';
    b.setAttribute('aria-label', 'Sign this device out?');
    return;
  }
  await change(d, '/v1/devices/' + encodeURIComponent(d.id), { method: 'DELETE' }, { ok: `${d.name} can't open the Hub any more.`, 403: 'Only your own devices can remove it.' });
}

async function restore(d) {
  await change(d, '/v1/devices/' + encodeURIComponent(d.id) + '/restore', { method: 'POST' }, {
    ok: `${d.name} can open the Hub again.`, 409: `Another device is called ${d.name} now. Remove that one first.`, 410: 'The 10 minutes are over. Pair the device again.' });
}

async function belongs(d, person) {
  await change(d, '/v1/pair/devices/' + encodeURIComponent(d.id), { ...json({ person }), method: 'PUT' }, {
    ok: `${d.name} belongs to ${nameOf(person)} now.`, 403: 'Your own device can only be given to the house.' });
}

// load asks who is signed in and what they may see. false means a sign-in or error view is showing.
async function load() {
  let r;
  const out = (name, text) => { $('devices').hidden = true; view(name, text); return false; };
  try { r = await fetch('/v1/pair/devices', { headers: auth(), cache: 'no-store' }); }
  catch { return out('error', 'The hub is not reachable. Check the hub is running, then try again.'); }
  if (r.status === 401) return out('signin', 'Sign in to see and pair devices.');
  if (r.status === 403) return out('signin', 'This device belongs to the house. Sign in with the setup token or Home Assistant, or use a person\'s own device.');
  if (!r.ok) return out('error', 'The hub could not answer (' + r.status + '). Try again.');
  who = await r.json();
  drawDevices();
  return true;
}

// The keys for Home Assistant (contract/live part 6). Only the owner sees the panel; on takes their Home Assistant sign-in.
let house = { on: false, person: '', signedIn: false };

async function loadHouse() {
  $('house').hidden = true;
  if (!who.owner) return;
  let r;
  try { r = await fetch('/v1/pair/house', { headers: auth(), cache: 'no-store' }); } catch { return; }
  if (!r.ok) return;
  house = await r.json();
  const pick = !house.on && house.signedIn && who.people.length > 1;
  $('house-person').hidden = $('house-form').querySelector('label').hidden = !pick;
  $('house-person').replaceChildren(...who.people.map(p => node('option', { value: p.id, textContent: p.name })));
  const owner = house.on ? nameOf(house.person) : who.people.length === 1 ? who.people[0].name : '';
  $('house-text').textContent = house.on
    ? `On for ${owner}. Each of ${owner}'s devices gets its own Home Assistant key when it pairs, and loses it when you remove the device.`
    : `Give ${owner ? owner + "'s" : "one person's"} devices their own Home Assistant key when they pair, so a closed phone still hears an alert. ${house.signedIn
      ? 'The key can do what your Home Assistant account can do.' : 'Sign in with Home Assistant to switch this on.'}`;
  $('house-go').textContent = house.on ? 'Switch off' : house.signedIn ? 'Switch on' : 'Sign in with Home Assistant';
  $('house-go').hidden = !house.on && house.signedIn && !who.people.length;
  $('house').hidden = false;
}

async function switchHouse() {
  if (!house.on && !house.signedIn) { $('house').hidden = $('devices').hidden = true; view('signin', 'Sign in with a Home Assistant token from your profile there.'); $('key-input').focus(); return; }
  const note = $('house-note'), on = !house.on;
  note.textContent = 'Saving…';
  let r;
  try { r = await fetch('/v1/pair/house', { ...json(on ? { on, person: $('house-person').value } : { on }), method: 'PUT' }); }
  catch { note.textContent = 'The hub is not reachable. Nothing was changed. Try again.'; return; }
  note.textContent = r.ok ? (on ? 'Switched on.' : 'Switched off.')
    : r.status === 502 ? 'Home Assistant did not answer. Try again.' : `Not saved: ${(await r.text()).trim()}.`;
  await loadHouse();
}

async function start() {
  view('status', 'Loading…');
  $('house').hidden = true;
  $('house-note').textContent = '';
  if (await load()) { view('pair'); loadHouse(); }
}

function pairNew() {
  if (!who.owner) { make({}); return; } // a person's own device always pairs for that person
  options($('whose-select'), who.people.length ? who.people[0].id : NEW, true);
  $('whose-name').hidden = $('whose-select').value !== NEW;
  view('whose');
}

async function make(body) {
  view('status', 'Making a pairing code…');
  let r;
  try { r = await fetch('/v1/pair/code', json(body)); }
  catch { view('error', 'The hub is not reachable. Check the hub is running, then try again.'); return; }
  if (r.status === 401 || r.status === 403) { start(); return; }
  if (r.status === 422) { view('error', 'A name is 1 to 80 characters. Try again.'); return; }
  if (!r.ok) { view('error', 'The hub could not make a code (' + r.status + '). Try again.'); return; }
  const { id, expiresAt, person, payload } = await r.json();
  if (person && !who.people.some(p => p.id === person)) await load(); // a new person: learn their name
  $('show-whose').textContent = `Belongs to ${nameOf(person)}`;
  $('qr').innerHTML = svg(JSON.stringify(payload)); // drawn here from the hub's answer; no outside text
  view('show');
  const tick = async () => {
    const left = Math.max(0, Math.round((expiresAt - Date.now()) / 1000));
    $('left').textContent = `${Math.floor(left / 60)}:${String(left % 60).padStart(2, '0')} left`;
    if (left === 0) { view('result', 'This code has expired. Show a new one when the device is ready.'); return; }
    if (left % 2) return; // ask the hub every 2 seconds
    try {
      const s = await (await fetch('/v1/pair/code/' + encodeURIComponent(id), { headers: auth(), cache: 'no-store' })).json();
      if (s.state === 'claimed') { view('result', `Paired: ${s.device}, for ${nameOf(s.person)}. It has its own key now. If it is ever lost, remove it in the list above.`); load(); }
      else if (s.state === 'gone') view('result', 'This code is no longer valid (a newer one replaced it). Show a new one.');
    } catch { /* a missed poll is retried on the next tick */ }
  };
  tick();
  timer = setInterval(tick, 1000);
}

$('whose-select').addEventListener('change', () => { $('whose-name').hidden = $('whose-select').value !== NEW; });
$('whose-form').addEventListener('submit', e => {
  e.preventDefault();
  const v = $('whose-select').value;
  if (v === NEW) {
    const name = $('whose-name').value.trim();
    if (!name) { $('whose-name').focus(); return; }
    make({ name });
  } else make(v === HOUSE ? {} : { person: v });
});
$('key-form').addEventListener('submit', e => { e.preventDefault(); localStorage.setItem(KEY, $('key-input').value.trim()); $('key-input').value = ''; start(); });
$('house-form').addEventListener('submit', e => { e.preventDefault(); switchHouse(); });
$('retry').addEventListener('click', start);
$('pair-go').addEventListener('click', pairNew);
$('again').addEventListener('click', pairNew);
start();
