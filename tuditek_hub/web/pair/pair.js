// The pair page (QR1, contract/pair): shows a one-time code as a QR and says which device took it.
import { svg } from '/pair/qr.js';

const KEY = 'hubKey'; // the same sign-in the other hub pages keep
const $ = id => document.getElementById(id);
const auth = () => ({ Authorization: 'Bearer ' + (localStorage.getItem(KEY) || '') });
let timer = 0;

// One panel at a time: status (loading, sign-in, error), show (the QR) or result (paired or expired).
function view(name, text) {
  clearInterval(timer);
  $('status').hidden = name !== 'status' && name !== 'signin' && name !== 'error';
  $('show').hidden = name !== 'show';
  $('result').hidden = name !== 'result';
  $('key-form').hidden = name !== 'signin';
  $('retry').hidden = name !== 'error';
  if (name === 'result') $('result-text').textContent = text;
  else if (name !== 'show') $('status-text').textContent = text;
}

async function start() {
  view('status', 'Making a pairing code…');
  let r;
  try { r = await fetch('/v1/pair/code', { method: 'POST', headers: auth(), cache: 'no-store' }); }
  catch { view('error', 'The hub is not reachable. Check the hub is running, then try again.'); return; }
  if (r.status === 401) { view('signin', 'Sign in as the owner to pair a device.'); return; }
  if (r.status === 403) { view('signin', 'This is a device key. Only the owner can pair a device: sign in with the setup token or Home Assistant.'); return; }
  if (!r.ok) { view('error', 'The hub could not make a code (' + r.status + '). Try again.'); return; }
  const { id, expiresAt, payload } = await r.json();
  $('qr').innerHTML = svg(JSON.stringify(payload)); // drawn here from the hub's answer; no outside text
  view('show');
  const tick = async () => {
    const left = Math.max(0, Math.round((expiresAt - Date.now()) / 1000));
    $('left').textContent = `${Math.floor(left / 60)}:${String(left % 60).padStart(2, '0')} left`;
    if (left === 0) { view('result', 'This code has expired. Show a new one when the device is ready.'); return; }
    if (left % 2) return; // ask the hub every 2 seconds
    try {
      const s = await (await fetch('/v1/pair/code/' + encodeURIComponent(id), { headers: auth(), cache: 'no-store' })).json();
      if (s.state === 'claimed') view('result', `Paired: ${s.device}. It has its own key now; revoke it on the hub if it is ever lost.`);
      else if (s.state === 'gone') view('result', 'This code is no longer valid (a newer one replaced it). Show a new one.');
    } catch { /* a missed poll is retried on the next tick */ }
  };
  tick();
  timer = setInterval(tick, 1000);
}

$('key-form').addEventListener('submit', e => { e.preventDefault(); localStorage.setItem(KEY, $('key-input').value.trim()); $('key-input').value = ''; start(); });
$('retry').addEventListener('click', start);
$('again').addEventListener('click', start);
start();
