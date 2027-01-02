// The web Home page: the house (alerts, rooms, climate, devices), the mode (chip, switcher) and the stickers. Reads
// GET /v1/home, GET /v1/mode/rules and GET /v1/triggers. Every change goes through POST /v1/actions and gets a 6 s
// Undo where the reverse is known. Stickers are read only here: writing one needs the phone. Every name comes in
// with textContent, so nothing another person wrote can run.
(function () {
  const KEY = 'hubKey';
  const UNDO_MS = 6000;
  const REFRESH_MS = 15000;
  // Entities the house tiles act on (contract/home, "Entities the rules name").
  const ECOBEE = 'climate.ecobee';
  const DYSON_FAN = 'fan.master_bedroom';
  const DYSON_HEAT = 'climate.master_bedroom';
  const TV = 'media_player.living_room_lg_c2_tv';
  const SECTION = { dyson: 'climate', tv: 'devices', plan: 'rooms' };
  // The copy the mock-up shows under each mode; the labels and actions come from the hub (contract/modes).
  const MODES = {
    home: { label: 'Home', does: 'Heat back on its schedule', sound: 'Everything in Now · normal sound' },
    away: { label: 'Away', does: 'Lights, TV, music and Dyson off, heat on Away', sound: 'Everything in Now' },
    sleep: { label: 'Sleep', does: 'Good night: nightlight, the rest off, heat on Sleep, unused PC asleep', sound: 'Nothing buzzes until 7:00' },
    focus: { label: 'Focus', does: 'Living room bright', sound: 'House and routines only · quiet' },
    gaming: { label: 'Gaming', does: 'Computer-night scene, PC builds paused', sound: 'Heat and air alerts only · quiet' },
  };
  const ORDER = ['home', 'away', 'sleep', 'focus', 'gaming'];
  const STATE_TEXT = {
    loading: 'Loading the hub…',
    error: "Can't reach the hub. Check the hub is running, then try again.",
    badKey: 'The hub did not accept this key.',
  };
  const $ = id => document.getElementById(id);
  const el = (tag, cls, text) => {
    const n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text !== undefined && text !== null) n.textContent = text;
    return n;
  };
  const auth = () => ({ Authorization: 'Bearer ' + (localStorage.getItem(KEY) || '') });
  const clock = ms => new Date(ms).toLocaleString(undefined, { day: 'numeric', month: 'short', hour: 'numeric', minute: '2-digit' });
  const hhmm = ms => new Date(ms).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' });
  const deg = v => (v == null ? '–' : (Math.round(v * 10) / 10) + '°');

  let mode = { mode: 'home' };  // GET /v1/mode/rules
  let triggers = [];            // GET /v1/triggers
  let house = null;             // GET /v1/home
  let presence = null;          // GET /v1/home/presence
  let undo = null;              // the command Undo sends, or null
  let timer = null;             // hides the undo bar after 6 s

  async function api(path, opts) {
    const res = await fetch(path, Object.assign({ cache: 'no-store', headers: auth() }, opts || {}));
    if (res.status === 401) throw Object.assign(new Error('unauthorized'), { kind: 'badKey' });
    if (!res.ok) throw new Error('HTTP ' + res.status);
    return res.json();
  }

  function setStatus(kind) {
    $('status').hidden = kind === 'shown';
    $('view').hidden = kind !== 'shown';
    if (kind === 'shown') return;
    $('skel').hidden = kind !== 'loading';
    $('status-text').textContent = STATE_TEXT[kind];
    $('key-form').hidden = kind !== 'badKey';
    $('retry').hidden = kind !== 'error';
  }

  // ---- what a tap sends -------------------------------------------------------------------------------------

  const onOf = id => {
    const l = (house.lights || []).find(x => x.entityId === id);
    if (l) return l.on;
    const d = (house.devices || []).find(x => x.entityId === id);
    return !!d && d.state === 'on';
  };
  const domainOf = id => id.split('.')[0];

  // The reverse of a tap, worked out before it is sent: turn on what was off, off what was on. null when unknown.
  function backFor(kind, args) {
    if (kind === 'mode.set') return { kind: 'mode.undo', args: {} }; // the hub puts the house back too
    if (kind === 'home.presence') return { kind, args: { on: presence.on } };
    if (kind !== 'ha.service') return null;
    const ids = args.entityId || [];
    if (args.service === 'turn_on' || args.service === 'turn_off') {
      const want = args.service === 'turn_on';
      const back = ids.filter(id => onOf(id) !== want);
      const service = want ? 'turn_off' : 'turn_on';
      return back.length ? { kind, args: { domain: args.domain, service, entityId: back, data: {} } } : null;
    }
    if (args.domain === 'vacuum' && house.vacuum) {
      const was = house.vacuum.state;
      if (args.service === 'start' && was === 'docked') return { kind, args: { domain: 'vacuum', service: 'return_to_base', entityId: ids, data: {} } };
      if (args.service === 'return_to_base' && was === 'cleaning') return { kind, args: { domain: 'vacuum', service: 'start', entityId: ids, data: {} } };
      return null;
    }
    if (args.service === 'set_temperature' && ids.length === 1) {
      const prev = { [ECOBEE]: house.climate.ecobee.target, [DYSON_HEAT]: house.climate.dyson.target }[ids[0]];
      return prev == null ? null : { kind, args: { domain: args.domain, service: 'set_temperature', entityId: ids, data: { temperature: prev } } };
    }
    return null;
  }

  async function send(kind, args) {
    const res = await api('/v1/actions', {
      method: 'POST',
      headers: Object.assign({ 'Content-Type': 'application/json' }, auth()),
      body: JSON.stringify({ key: 'web-' + Date.now().toString(36) + Math.random().toString(36).slice(2, 8), kind, args, issuedAt: Date.now(), device: '' }), // the door fills in the key's own device
    });
    if (res.status !== 'done') throw new Error(res.status + ' ' + (res.detail || ''));
    return res;
  }

  // One tap: send it, reload what it changed, then say so with a 6 s Undo when the reverse is known.
  async function command(done, kind, args) {
    const back = backFor(kind, args);
    try {
      if ((await send(kind, args)).detail) done = "Sent. The house hasn't answered yet."; // a slow one goes on without us (core/actions)
    } catch (e) {
      toast(/^unknown/.test(e.message) ? "The house didn't answer. Look before you try again." : "Couldn't do that. Try again.", true, null);
      return;
    }
    await load(true);
    toast(done, false, back ? () => command('Undone', back.kind, back.args) : null);
  }

  // ---- the undo bar -----------------------------------------------------------------------------------------

  function toast(text, bad, onUndo) {
    clearTimeout(timer);
    $('toast').classList.toggle('bad', !!bad);
    $('toast-text').textContent = text;
    $('toast-undo').hidden = !onUndo;
    $('toast').hidden = false;
    undo = onUndo;
    timer = setTimeout(() => { $('toast').hidden = true; undo = null; }, UNDO_MS);
  }

  // ---- drawing ----------------------------------------------------------------------------------------------

  function hbtn(label, onTap, cls) {
    const b = el('button', 'rn-btn' + (cls ? ' ' + cls : ''), label);
    b.type = 'button';
    b.disabled = !!house.stale; // taps wait while Home Assistant is not answering
    b.addEventListener('click', onTap);
    return b;
  }

  function drawBanner() {
    const s = $('stale');
    s.hidden = !house.stale;
    s.textContent = house.at ? "Home Assistant isn't answering. Last seen " + hhmm(house.at) + '; taps wait.' : "Home Assistant isn't answering yet; taps wait.";
  }

  function drawAlerts() {
    const box = $('alerts');
    box.replaceChildren();
    $('alerts-sec').hidden = !(house.alerts || []).length;
    for (const a of house.alerts || []) {
      const card = el('div', 'card alert ' + a.kind);
      card.append(el('div', 'big', a.big), el('div', 'lbl', a.label));
      const body = el('div');
      body.append(el('b', null, a.title), el('small', null, a.sub));
      card.append(body);
      const acts = el('div', 'acts');
      a.actions.forEach((x, i) => acts.append(hbtn(x.text, () => runAlertAction(x), i === 0 && !box.childElementCount ? 'go' : '')));
      card.append(acts);
      box.append(card);
    }
  }

  function runAlertAction(x) {
    if (x.kind === 'open') return jumpTo(x.args.screen);
    command(x.text + ' done', x.kind, x.args);
  }

  function jumpTo(screen) {
    const id = SECTION[screen];
    if (id) document.getElementById(id).scrollIntoView({ block: 'start' });
  }

  function drawRooms() {
    const box = $('rooms-grid');
    box.replaceChildren();
    if (!house.lights.length) {
      box.append(el('p', 'empty', 'The hub is connected to Home Assistant but sees no lights or devices. Add them in Home Assistant and they show here.'));
      return;
    }
    for (const r of house.rooms) {
      const ids = house.lights.filter(l => l.room === r.id && !l.unavailable).map(l => l.entityId);
      const on = r.lit > 0;
      const text = r.total === 0 ? 'No lights' : on ? r.lit + ' of ' + r.total + ' on' : 'All ' + r.total + ' off';
      const b = hbtn('', () => command(r.name + (on ? ' off' : ' on'), 'ha.service', { domain: 'light', service: on ? 'turn_off' : 'turn_on', entityId: ids, data: {} }), 'room' + (on ? ' on' : ''));
      b.disabled = b.disabled || !ids.length;
      b.replaceChildren(el('b', null, r.name), el('span', null, text));
      const track = el('div', 'bar');
      track.append(el('i'));
      track.firstChild.style.width = (r.total ? (r.lit / r.total) * 100 : 0) + '%';
      b.append(track);
      box.append(b);
    }
  }

  function drawTiles() {
    const box = $('tiles');
    box.replaceChildren();
    const c = house.climate;
    const tile = (label, value) => { const t = el('div', 'tile'); t.append(el('span', 'muted', label), el('span', 'v', value)); return t; };
    const ecobee = tile('Ecobee · heat', deg(c.ecobee.target));
    const tgt = c.ecobee.target;
    const row = el('div', 'r');
    row.append(hbtn('−', () => command('Ecobee ' + (tgt - 1) + '°', 'ha.service', { domain: 'climate', service: 'set_temperature', entityId: [ECOBEE], data: { temperature: tgt - 1 } }), 'sm'));
    row.append(hbtn('+', () => command('Ecobee ' + (tgt + 1) + '°', 'ha.service', { domain: 'climate', service: 'set_temperature', entityId: [ECOBEE], data: { temperature: tgt + 1 } }), 'sm'));
    row.firstChild.disabled = row.firstChild.disabled || tgt == null;
    row.lastChild.disabled = row.lastChild.disabled || tgt == null;
    ecobee.append(row);
    const dyson = tile('Dyson · fan', c.pm25 == null ? '–' : 'PM2.5 ' + Math.round(c.pm25));
    dyson.classList.toggle('bad', c.pm25 != null && c.pm25 >= 35);
    const drow = el('div', 'r');
    drow.append(hbtn('Auto', () => command('Dyson on Auto', 'ha.service', { domain: 'fan', service: 'turn_on', entityId: [DYSON_FAN], data: { preset_mode: 'Auto' } }), 'sm'));
    drow.append(hbtn('Off', () => command('Dyson off', 'ha.service', { domain: 'fan', service: 'turn_off', entityId: [DYSON_FAN], data: {} }), 'sm'));
    dyson.append(drow);
    box.append(ecobee, dyson);
    if (house.vacuum) {
      const v = house.vacuum;
      const vt = tile(v.name, v.state + (v.battery == null ? '' : ' · ' + Math.round(v.battery) + '%'));
      const vrow = el('div', 'r');
      vrow.append(hbtn('Clean', () => command(v.name + ' cleaning', 'ha.service', { domain: 'vacuum', service: 'start', entityId: [v.entityId], data: {} }), 'sm'));
      vrow.append(hbtn('Dock', () => command(v.name + ' docking', 'ha.service', { domain: 'vacuum', service: 'return_to_base', entityId: [v.entityId], data: {} }), 'sm'));
      vt.append(vrow);
      box.append(vt);
    }
    const tv = tile('LG TV', house.tv.on ? 'On' : 'Off');
    const trow = el('div', 'r');
    trow.append(hbtn(house.tv.on ? 'Turn off' : 'Turn on', () => command(house.tv.on ? 'TV off' : 'TV on', 'ha.service', { domain: 'media_player', service: house.tv.on ? 'turn_off' : 'turn_on', entityId: [TV], data: {} }), 'sm'));
    tv.append(trow);
    box.append(tv);
  }

  function drawDevices() {
    const box = $('devices-list');
    box.replaceChildren();
    const rows = (house.devices || []).filter(d => ['switch', 'fan', 'media_player', 'cover'].includes(d.domain));
    if (!rows.length) { box.append(el('p', 'empty', 'No switches, fans, TVs or covers.')); return; }
    for (const d of rows) {
      const row = el('div', 'sticker');
      row.append(el('b', null, d.name));
      const line = el('div', 'r');
      line.append(el('small', null, d.state));
      if (d.domain === 'switch' || d.domain === 'fan') {
        const on = d.state === 'on';
        line.append(hbtn(on ? 'Turn off' : 'Turn on', () => command(d.name + (on ? ' off' : ' on'), 'ha.service', { domain: d.domain, service: on ? 'turn_off' : 'turn_on', entityId: [d.entityId], data: {} }), 'sm'));
      }
      row.append(line);
      box.append(row);
    }
  }

  function drawToFix() {
    const box = $('todo');
    box.replaceChildren();
    const items = [];
    for (const b of house.batteries || []) items.push(b.name + ' battery · ' + Math.round(b.percent) + '%' + (b.note ? ' · ' + b.note : ''));
    for (const u of house.updates || []) items.push('Update waiting: ' + u);
    $('todo-sec').hidden = !items.length;
    for (const t of items) box.append(el('div', 'sticker', t));
  }

  function drawMode() {
    const m = MODES[mode.mode] || MODES.home;
    $('chip').textContent = m.label + ' ▾';
    $('mode-does').textContent = m.does;
    $('mode-sound').textContent = m.sound;
  }

  function drawStickers() {
    const box = $('stickers');
    box.replaceChildren();
    if (!triggers.length) {
      box.append(el('p', 'empty', 'No stickers yet. Stickers are set up on the phone: hold the phone to one to write it.'));
      return;
    }
    const actionText = a => {
      if (a.kind === 'mode.set') return 'Set mode ' + ((MODES[a.args && a.args.mode] || {}).label || '?');
      return { 'ha.service': 'Home action', notify: 'Phone notice', 'task.complete': 'Tick a habit', 'timer.start': 'Timer on the phone' }[a.kind] || a.kind;
    };
    for (const t of triggers) {
      const row = el('div', 'sticker');
      row.append(el('b', null, t.name));
      row.append(el('small', null, t.actions.map(actionText).join(' · ')));
      row.append(el('small', null, t.lastRunAt ? 'Last tapped ' + clock(t.lastRunAt) : 'Not tapped yet'));
      box.append(row);
    }
  }

  function drawHouse() {
    drawBanner();
    drawAlerts();
    drawRooms();
    drawTiles();
    drawDevices();
    drawToFix();
  }

  // ---- the mode switcher ------------------------------------------------------------------------------------

  // Esc, the scrim and × cancel. Picking a mode is one change: it gets the same 6 s Undo.
  function openSheet() {
    const box = $('modes');
    box.replaceChildren();
    for (const id of ORDER) {
      const m = MODES[id];
      const b = el('button', 'md pick');
      b.type = 'button';
      b.setAttribute('role', 'radio');
      b.setAttribute('aria-checked', String(id === mode.mode));
      b.append(el('b', null, m.label), el('small', null, m.does), el('small', null, m.sound));
      if (id === mode.mode) b.append(el('em', null, 'Now'));
      b.addEventListener('click', () => { closeSheet(); if (id !== mode.mode) command(m.label + ' set', 'mode.set', { mode: id }); });
      box.append(b);
    }
    if (presence) { // the one rule that sets a mode by itself
      const b = el('button', 'md');
      b.type = 'button';
      b.setAttribute('role', 'switch');
      b.setAttribute('aria-checked', String(presence.on));
      b.append(el('b', null, 'Away when I leave'), el('small', null, 'After ten minutes out with nobody moving at home. Home again when I am back.'),
        el('em', null, !presence.on ? 'Off' : presence.say ? 'Waiting' : 'On'));
      if (presence.on && presence.say) b.insertBefore(el('small', 'why', presence.say), b.lastChild);
      b.addEventListener('click', () => { closeSheet(); command('Away when I leave is ' + (presence.on ? 'off' : 'on'), 'home.presence', { on: !presence.on }); });
      box.append(b);
    }
    $('sheet').hidden = false;
    $('chip').setAttribute('aria-expanded', 'true');
    box.querySelector('[aria-checked=true]').focus();
  }

  function closeSheet() {
    $('sheet').hidden = true;
    $('chip').setAttribute('aria-expanded', 'false');
    $('chip').focus();
  }

  // ---- loading ----------------------------------------------------------------------------------------------

  // quiet: a reload after a tap or on the timer; it keeps the page and only says so when the hub is down.
  async function load(quiet) {
    if (!quiet) setStatus('loading');
    try {
      const [m, t, h, p] = await Promise.all([api('/v1/mode/rules'), api('/v1/triggers'), api('/v1/home'), api('/v1/home/presence')]);
      presence = p;
      mode = m;
      triggers = t;
      house = Object.assign({}, h, { lights: h.lights || [], devices: h.devices || [], rooms: h.rooms || [], alerts: h.alerts || [], batteries: h.batteries || [], updates: h.updates || [] });
      drawHouse();
      drawMode();
      drawStickers();
      setStatus('shown');
    } catch (e) {
      if (quiet) { toast("Can't reach the hub. Try again.", true, null); return; }
      setStatus(e.kind === 'badKey' ? 'badKey' : 'error');
    }
  }

  $('chip').addEventListener('click', openSheet);
  document.querySelectorAll('[data-close]').forEach(n => n.addEventListener('click', closeSheet));
  document.addEventListener('keydown', e => { if (e.key === 'Escape' && !$('sheet').hidden) closeSheet(); });
  $('toast-undo').addEventListener('click', () => { const u = undo; $('toast').hidden = true; undo = null; clearTimeout(timer); if (u) u(); });
  $('key-form').addEventListener('submit', e => {
    e.preventDefault();
    localStorage.setItem(KEY, $('key-input').value.trim());
    load(false);
  });
  $('retry').addEventListener('click', () => load(false));
  load(false);
  // Only while somebody can see it, and at once when it comes into view (VF19).
  const refresh = () => { if (document.visibilityState === 'visible' && !$('view').hidden && $('sheet').hidden) load(true); };
  setInterval(refresh, REFRESH_MS);
  document.addEventListener('visibilitychange', refresh);
})();
