// The data of the Routines page. It holds every row the page needs from the change log (GET /v1/changes), writes a change at once
// (POST /v1/changes), takes in what the phone writes, and keeps the list for Undo. A row is written back with every field it came with.
// RoutineRules are copies of contract/workouts (rules 1, 2, 5, 6, 12 to 15) and contract/routines (rule 5), and of how Battle Center
// keeps a step's kind in its note; tests/web/routines-liftz.spec.js runs the contracts' own cases on them.
(function () {
  // ---- rules ----
  const cmp = (a, b) => (a < b ? -1 : a > b ? 1 : 0);
  const top = (a, ...keys) => a.reduce((m, x) => (m === undefined || (keys.map(k => cmp(k(x), k(m))).find(Boolean) || 0) > 0 ? x : m), undefined);
  const sorted = (a, ...keys) => [...a].sort((x, y) => keys.map(k => cmp(k(x), k(y))).find(Boolean) || 0);
  const DOT = ' · ';

  const workoutOf = s => s.workout || ((s.note || '').split(DOT)[0].trim() === 'Workout' ? 'next' : null);
  function weekOf(plans, date) {
    const p = date && top(plans.filter(p => !p.removed && p.start && p.start <= date), p => p.start, p => p.id);
    const week = p && Math.floor((Date.parse(date) - Date.parse(p.start)) / 864e5 / 7) + 1;
    return p && week <= p.weeks.length ? { planId: p.id, week } : null;
  }
  const line = days => sorted(days.filter(d => !d.removed), d => d.order, d => d.id);
  function nextDay(days, workouts, plans = [], on = {}) {
    const w = weekOf(plans, on.date), named = w && plans.find(p => p.id === w.planId).weeks[w.week - 1].days;
    const live = line(days), all = named ? named.map(id => live.find(d => d.id === id)).filter(Boolean) : live;
    const done = workouts.filter(w => w.finishedAt != null), of = d => done.filter(w => w.dayId === d.id);
    // Days since the last weekday of it: 0 is today. One that was missed waits, the one missed longest ago first.
    const since = d => (new Date(on.date).getUTCDay() - d.when + 7) % 7;
    const known = d => since(d) === 0 || (w ? Date.parse(plans.find(p => p.id === w.planId).start) <= Date.parse(on.date) - since(d) * 864e5 : of(d).length > 0);
    const due = sorted(!on.date ? [] : all.filter(d => /^[1-7]$/.test(d.when) && known(d) && !of(d).some(w => on.now - w.finishedAt < (since(d) + 1) * 864e5)), d => (7 - since(d)) % 7)[0];
    if (due) return due.id;
    const ids = all.filter(d => !d.when || d.when === 'line' || (named && d.when === 'pick')).map(d => d.id);
    const last = top(done.filter(w => ids.includes(w.dayId)), w => w.finishedAt, w => w.id);
    return ids.length ? ids[last ? (ids.indexOf(last.dayId) + 1) % ids.length : 0] : null;
  }
  const dayFor = (which, days, workouts, plans, on) => (days.some(d => d.id === which && !d.removed) ? which : nextDay(days, workouts, plans, on));
  const fitted = e => (e.plan ? { ...e, plan: Array.from({ length: e.sets }, (_, i) => e.plan[Math.min(i, e.plan.length - 1)]) } : e);
  const alone = ({ pair, ...e }) => e;
  function dayList(day, place, short, removed) {
    const out = [];
    for (let e of (place === 'home' && day.home) || day.exercises || []) {
      e = fitted(e);
      if (short && e.plan) { const plan = e.plan.filter(s => s.short); e = { ...e, sets: plan.length, plan }; }
      if (e.sets > 0 && !removed.includes(e.exerciseId)) out.push(e);
      else if (!e.pair && out.length) out.push(alone(out.pop())); // its partner is gone
    }
    if (out.length) out.push(alone(out.pop()));
    return out;
  }
  const groupAt = (l, i) => { while (i > 0 && l[i - 1].pair) i--; return i; };
  const groupEnd = (l, i) => { while (i < l.length - 1 && l[i].pair) i++; return i; };
  function upNext(exercises, sets) {
    const place = s => exercises.findIndex(e => e.exerciseId === s.exerciseId);
    const l = top(sets, s => s.at, place, s => s.number), from = l ? groupAt(exercises, Math.max(0, place(l))) : 0;
    let best = null, group;
    for (let k = 0; k < exercises.length; k++) {
      const i = (from + k) % exercises.length, e = exercises[i];
      if (best && groupAt(exercises, i) !== group) break;
      for (let n = 1; n <= e.sets && !e.skipped; n++) {
        if (sets.some(s => s.exerciseId === e.exerciseId && s.number === n)) continue;
        if (!best || n < best.number) { best = { exerciseId: e.exerciseId, number: n }; group = groupAt(exercises, i); }
        break;
      }
    }
    return best;
  }
  function restAfter(exerciseId, number, exercises, sets, restSeconds) {
    const next = upNext(exercises, sets), at = id => exercises.findIndex(e => e.exerciseId === id), i = at(exerciseId);
    if (!next) return 0;
    const end = groupEnd(exercises, i);
    if (groupEnd(exercises, at(next.exerciseId)) !== end && exercises[end].move != null) return exercises[end].move;
    const { plan } = exercises[i];
    return plan ? plan[Math.min(number, plan.length) - 1].rest : restSeconds;
  }
  function addsUp(exercises, known, setSeconds) {
    const sets = [];
    let total = 0;
    for (let n; (n = upNext(exercises, sets));) {
      const x = known.find(k => k.id === n.exerciseId) || {}, e = exercises.find(e => e.exerciseId === n.exerciseId);
      sets.push({ ...n, at: sets.length + 1 });
      total += ((x.count === 'seconds' && e.plan && e.plan[n.number - 1].reps) || setSeconds) + restAfter(n.exerciseId, n.number, exercises, sets, x.restSeconds || 0);
    }
    return total;
  }
  const isWarmup = s => s.kind === 'warmup', counted = sets => sets.filter(s => !isWarmup(s));
  function history(exerciseId, sets, workoutId, before) {
    const mine = counted(sets).filter(s => s.exerciseId === exerciseId && s.workoutId !== workoutId);
    const all = [...new Set(mine.map(s => s.workoutId))].map(id => {
      const own = sorted(mine.filter(s => s.workoutId === id), s => s.number);
      return { workoutId: id, at: Math.min(...own.map(s => s.at)), sets: own };
    });
    return sorted(all.filter(h => h.at < before), h => h.at, h => h.workoutId).reverse();
  }
  function start(number, today, last, plan) {
    const p = plan && plan[Math.min(number, plan.length) - 1];
    if (p && p.kind === 'warmup') { today = today.filter(isWarmup); last = []; } else { today = counted(today); last = counted(last); }
    const l = top(last.filter(s => s.number <= number), s => s.number) || sorted(last, s => s.number)[0];
    const t = top(today, s => s.at, s => s.number);
    const before = top(today.filter(s => s.number < number), s => s.number);
    const same = before && p && (before.kind || 'work') === p.kind && plan[Math.min(before.number, plan.length) - 1].weight === p.weight;
    return { weight: same ? before.weight : p?.weight ?? (t || l)?.weight ?? 0, reps: p?.reps ?? (l || t)?.reps ?? 10 };
  }
  function lengthOf(day, short, step) {
    const minutes = day && (short ? day.shortMinutes : day.minutes), seconds = minutes ? minutes * 60 : step.seconds;
    return { seconds, minSeconds: step.minSeconds >= step.seconds ? seconds : Math.min(step.minSeconds, seconds) };
  }
  function learn(planned, runs) {
    const a = runs.filter(r => !r.skipped).slice(0, 5).map(r => r.actualSeconds).sort((x, y) => x - y), n = a.length;
    if (n < 3) return null;
    const mid = n % 2 ? a[(n - 1) / 2] : Math.floor((a[n / 2 - 1] + a[n / 2]) / 2), s = Math.floor((2 * mid + 30) / 60) * 30;
    return Math.abs(s - planned) >= Math.max(60, planned / 5) ? s : null;
  }

  // The kinds of step, as Battle Center has them: [icon, group, the sign in the emoji, seconds of a new one]. The person's own kinds stand as the first
  // words of the note ("Checklist · Keys, Wallet"); a house step is known by its sign or by what its action switches.
  const KINDS = {
    Timer: ['clock', 0, '◷', 300], Checklist: ['list', 0, '☑', 180], Reminder: ['info', 0, '!', 60], Workout: ['bar', 0, '⇅', 2700],
    'Lights scene': ['sun', 1, '◐', 60], Heat: ['sliders', 1, '℃', 60], Dyson: ['fan', 1, '≋', 60], Vacuum: ['refresh', 1, '◎', 60],
    'TV, Sonos': ['display', 1, '▭', 60], 'Any house action': ['house', 1, '⌂', 60],
    Wait: ['pause', 2, '…', 300], Breathe: ['cloud', 2, '~', 180], Music: ['music', 2, '♪', 300],
  };
  const NAMES = Object.keys(KINDS), isHouse = k => KINDS[k][1] === 1;
  const DOMAIN = { scene: 'Lights scene', climate: 'Heat', fan: 'Dyson', vacuum: 'Vacuum', media_player: 'TV, Sonos' };
  const byGlyph = emoji => NAMES.find(k => KINDS[k][2] === (emoji || '').trim());
  const list = v => { if (typeof v === 'string') try { v = JSON.parse(v); } catch (e) { v = []; } return Array.isArray(v) ? v : []; }; // an older app sends a list as text
  function told(s) {
    const note = s.note || '', [word, ...rest] = note.split(DOT), mine = NAMES.find(k => !isHouse(k) && k === word.trim());
    if (mine) return { kind: mine, note: rest.join(DOT) === 'chime at the end' ? '' : rest.join(DOT) };
    if (workoutOf(s)) return { kind: 'Workout', note };
    const sign = byGlyph(s.emoji), does = list(s.actions).find(a => a.kind === 'ha.service');
    return { kind: sign || (does ? DOMAIN[does.args && does.args.domain] || 'Any house action' : list(s.actions).length ? 'Any house action' : 'Timer'), note };
  }
  function asKind(s, kind = told(s).kind, note = told(s).note) {
    const { workout, ...rest } = s, out = { ...rest, note, emoji: !(s.emoji || '').trim() || byGlyph(s.emoji) ? KINDS[kind][2] : s.emoji };
    const worded = { ...out, note: note.trim() ? kind + DOT + note : kind };
    if (kind === 'Workout') return { ...worded, workout: workoutOf(s) || 'next' };
    if (isHouse(kind)) return out;
    const read = told(out);
    return read.kind === kind && read.note === note ? out : worded;
  }
  // A new length keeps "never shorter" as it was.
  const lasting = (s, seconds) => ({ ...s, seconds, minSeconds: s.minSeconds >= s.seconds ? seconds : Math.min(s.minSeconds, seconds) });

  window.RoutineRules = { workoutOf, weekOf, line, nextDay, dayFor, dayList, fitted, addsUp, history, start, lengthOf, learn, KINDS, isHouse, told, asKind, lasting, list };

  // ---- rows ----
  const KEY = 'hubKey', DEVICE = 'web', UNDOS = 60, LOOK_MS = 10000;
  const MINE = ['routines', 'steps', 'schedules', 'routine_starts', 'runs', 'step_runs', 'tasks', 'workout_days', 'exercises', 'workouts', 'sets', 'workout_plans', 'prefs'];
  const rows = {}; // table -> Map(id -> {data, at, device, deleted})
  let seq = 0, hub = null, past = [], waiting = new Map(), sending = false, offline = false, tell = () => {};
  const empty = () => { for (const t of MINE) rows[t] = new Map(); };
  empty();

  async function api(path, body) {
    const headers = { Authorization: 'Bearer ' + (localStorage.getItem(KEY) || ''), 'Content-Type': 'application/json' };
    const res = await fetch(path, body ? { method: 'POST', headers, body: JSON.stringify(body) } : { headers });
    if (res.status === 401) throw Object.assign(new Error('unauthorized'), { kind: 'badKey' });
    if (!res.ok) throw Object.assign(new Error('HTTP ' + res.status), { kind: res.status < 500 ? 'refused' : 'down', text: (await res.text()).trim() });
    return res.json();
  }

  const wins = (c, held) => !held || c.updatedAt > held.at || (c.updatedAt === held.at && c.deviceId > held.device);
  // Takes in what the hub has since the last look; true when another device changed something this page shows.
  async function look() {
    let got = await api('/v1/changes?since=' + seq);
    if (hub && (got.hub !== hub || got.seq < seq)) { empty(); past = []; seq = 0; got = await api('/v1/changes?since=0'); }
    hub = got.hub; seq = got.seq;
    let news = false;
    for (const c of got.changes || []) {
      const held = rows[c.table] && rows[c.table].get(c.id);
      if (!rows[c.table] || !wins(c, held)) continue;
      rows[c.table].set(c.id, { data: c.data || (held && held.data) || {}, at: c.updatedAt, device: c.deviceId, deleted: c.deleted });
      news = true;
      past = past.filter(u => !u.rows.some(r => r.table === c.table && r.id === c.id)); // Undo never takes back what another device wrote
    }
    return news;
  }

  async function send() {
    if (sending || !waiting.size) return;
    sending = true;
    const batch = [...waiting.values()];
    try {
      await api('/v1/changes', { changes: batch });
      for (const c of batch) if (waiting.get(c.table + c.id) === c) waiting.delete(c.table + c.id);
      if (offline) { offline = false; tell('back'); }
    } catch (e) {
      if (e.kind === 'refused') { // the hub's rule said no: show what the hub holds, not what it refused
        waiting = new Map(); past = []; empty(); seq = 0;
        try { await look(); } catch (again) { /* the next look gets it */ }
        tell('refused', e.text);
      } else { offline = true; tell(e.kind === 'badKey' ? 'badKey' : 'offline'); }
    } finally { sending = false; }
    if (waiting.size && !offline) send();
  }

  // Writes rows: [{table, id, data}], data null = delete. remember false = the undo itself.
  function write(changes, remember = true) {
    const before = [];
    for (const { table, id, data } of changes) {
      const held = rows[table].get(id), at = Math.max(Date.now(), held ? held.at + 1 : 0);
      before.push({ table, id, data: held && !held.deleted ? held.data : null });
      const row = { data: data || (held && held.data) || {}, at, device: DEVICE, deleted: !data };
      rows[table].set(id, row);
      waiting.set(table + id, { table, id, updatedAt: at, deviceId: DEVICE, deleted: row.deleted, data: row.data });
    }
    if (remember) { past.push({ rows: before }); if (past.length > UNDOS) past.shift(); }
    send();
  }

  window.Book = {
    api, look, send, write,
    onState: fn => { tell = fn; },
    all: table => [...rows[table].values()].filter(r => !r.deleted).map(r => r.data),
    get: (table, id) => { const r = rows[table].get(id); return r && !r.deleted ? r.data : null; },
    newId: prefix => prefix + '-' + Date.now().toString(36) + Math.random().toString(36).slice(2, 7),
    undo: () => { const u = past.pop(); if (u) write(u.rows, false); return !!u; },
    get canUndo() { return past.length > 0; },
    get unsent() { return waiting.size > 0 && offline; },
    // Every 10 seconds while the page is in view: what the phone wrote, and what could not be sent.
    watch(onNews) {
      const tick = async () => {
        if (document.hidden) return;
        try { if (waiting.size) await send(); if (await look()) onNews(); } catch (e) { /* the next tick tries again */ }
      };
      setInterval(tick, LOOK_MS);
      document.addEventListener('visibilitychange', tick);
    },
  };
})();
