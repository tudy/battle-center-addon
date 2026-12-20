// The pair page (QR1, contract/pair): shows a one-time code as a QR and says which device took it. BCX6h: the owner
// first says whose device it makes (a person, a new person or the house), and every paired device has "Belongs to".
import { svg } from '/pair/qr.js';

const KEY = 'hubKey'; // the same sign-in the other hub pages keep
const HOUSE = ''; // a device with no person belongs to the house
const NEW = '+new';
const $ = id => document.getElementById(id);
const auth = () => ({ Authorization: 'Bearer ' + (localStorage.getItem(KEY) || '') });
const json = body => ({ method: 'POST', headers: { ...auth(), 'Content-Type': 'application/json' }, body: JSON.stringify(body), cache: 'no-store' });
let timer = 0;
let who = { owner: false, me: '', people: [], devices: [] };

// One panel at a time: status (loading, sign-in, error), whose (pick a person), show (the QR) or result.
function view(name, text) {
  clearInterval(timer);
  $('status').hidden = name !== 'status' && name !== 'signin' && name !== 'error';
  $('whose').hidden = name !== 'whose';
  $('show').hidden = name !== 'show';
  $('result').hidden = name !== 'result';
  $('key-form').hidden = name !== 'signin';
  $('retry').hidden = name !== 'error';
  if (name === 'result') $('result-text').textContent = text;
  else if (name !== 'show' && name !== 'whose') $('status-text').textContent = text;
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

function drawDevices() {
  const list = $('device-list');
  list.replaceChildren();
  $('devices').hidden = who.devices.length === 0;
  for (const d of who.devices) {
    const li = document.createElement('li');
    li.className = 'row';
    const name = document.createElement('b');
    name.textContent = d.name;
    const sel = document.createElement('select');
    sel.setAttribute('aria-label', `${d.name} belongs to`);
    options(sel, d.person, false);
    const save = document.createElement('button');
    save.className = 'rn-btn';
    save.type = 'button';
    save.textContent = 'Save';
    save.addEventListener('click', () => belongs(d, sel.value));
    li.append(name, sel, save);
    list.append(li);
  }
}

async function belongs(d, person) {
  $('devices-note').textContent = 'Saving…';
  let r;
  try { r = await fetch('/v1/pair/devices/' + encodeURIComponent(d.id), { ...json({ person }), method: 'PUT' }); }
  catch { $('devices-note').textContent = 'The hub is not reachable. Try again.'; return; }
  if (!r.ok) { $('devices-note').textContent = r.status === 403 ? 'Your own device can only be given to the house.' : `Not saved (${r.status}). Try again.`; return; }
  $('devices-note').textContent = `${d.name} belongs to ${nameOf(person)} now.`;
  await load();
}

// load asks who is signed in and what they may see. false means a sign-in or error view is showing.
async function load() {
  let r;
  try { r = await fetch('/v1/pair/devices', { headers: auth(), cache: 'no-store' }); }
  catch { view('error', 'The hub is not reachable. Check the hub is running, then try again.'); return false; }
  if (r.status === 401) { view('signin', 'Sign in as the owner to pair a device.'); return false; }
  if (r.status === 403) { view('signin', 'This device belongs to the house. Sign in with the setup token or Home Assistant, or use a person\'s own device.'); return false; }
  if (!r.ok) { view('error', 'The hub could not answer (' + r.status + '). Try again.'); return false; }
  who = await r.json();
  drawDevices();
  return true;
}

async function start() {
  view('status', 'Loading…');
  if (!await load()) return;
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
      if (s.state === 'claimed') { view('result', `Paired: ${s.device}, for ${nameOf(s.person)}. It has its own key now; revoke it on the hub if it is ever lost.`); load(); }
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
$('retry').addEventListener('click', start);
$('again').addEventListener('click', start);
start();
