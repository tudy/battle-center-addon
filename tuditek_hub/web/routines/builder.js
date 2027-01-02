// The Routines page (board: docs/boards/routines/): your routines and Liftz days on the left, the routine as a list of steps in the middle, and on the
// right how it starts, the picked step, or the workout day it opens (liftz.js). Every change is saved at once and can be undone. The data and its rules are
// in book.js, the parts in parts.js. The hub checks every row (modules/routines, modules/workouts).
(function () {
  const B = window.Book, R = window.RoutineRules;
  const { h, icon, ico, field, toggle, value, row, menu, say, quiet, draw, focus, busy, mins, number, clock, minuteOf, pad } = window.RoutineParts;
  const DAYS = ['Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday', 'Sunday'];
  const GROUPS = ['You do it', 'The house does it', 'Pace'], QUICK = ['Timer', 'Checklist', 'Workout', 'Lights scene', 'Music'];
  const STATUS = {
    loading: 'Loading routines…',
    error: 'The hub is not reachable. Check the hub is running, then try again.',
    badKey: 'The hub did not accept this key.',
  };
  const $ = id => document.getElementById(id);
  // What is open. pane is what a narrow page shows of it: the list, the routine, or the picked step.
  const S = { view: 'routine', routine: null, step: null, day: null, pane: 'list', short: false, home: false, more: false };
  let catalog = { ok: true, entities: [] }, sources = { people: [], entities: [], calendars: [], sun: false };

  // ---- reading ----
  const byOrder = (a, b) => (a.order || 0) - (b.order || 0) || (a.id < b.id ? -1 : 1);
  const LIFTZ = 'liftz'; // the routine that Liftz runs by itself: no list shows it
  const routines = () => B.all('routines').filter(r => r.id !== LIFTZ).sort((a, b) => a.name.localeCompare(b.name) || (a.id < b.id ? -1 : 1));
  const routine = () => B.get('routines', S.routine);
  const stepsOf = id => B.all('steps').filter(s => s.routineId === id).sort(byOrder);
  const step = () => B.get('steps', S.step);
  const of = (table, id) => B.all(table).filter(x => x.routineId === id);
  const today = () => { const d = new Date(); return { date: d.getFullYear() + '-' + pad(d.getMonth() + 1) + '-' + pad(d.getDate()), now: Date.now() }; };
  const nextDay = () => R.nextDay(B.all('workout_days'), B.all('workouts'), B.all('workout_plans'), today());
  const dayOf = s => B.get('workout_days', R.dayFor(R.workoutOf(s), B.all('workout_days'), B.all('workouts'), B.all('workout_plans'), today()));
  const secondsOf = s => (R.told(s).kind === 'Workout' ? R.lengthOf(dayOf(s), false, s).seconds : s.seconds);
  const total = id => stepsOf(id).reduce((a, s) => a + secondsOf(s), 0);
  const lastRun = id => of('runs', id).reduce((a, r) => (!a || r.startedAt > a.startedAt ? r : a), null);
  const placeName = id => (sources.entities.concat(sources.people).find(e => e.entityId === id) || {}).name || (id || '').split('.').pop().replace(/_/g, ' ');

  // ---- writing ----
  const change = (rows, text) => { B.write(rows); if (text) say(text, true); draw(); };
  const saveRoutine = (id, patch) => change([{ table: 'routines', id, data: { ...B.get('routines', id), ...patch } }]);
  const put = (s, text) => change([{ table: 'steps', id: s.id, data: s }], text);
  const saveStep = (id, patch) => put({ ...B.get('steps', id), ...patch });
  const inOrder = list => list.map((s, order) => ({ s, order })).filter(({ s, order }) => s.order !== order || !B.get('steps', s.id)).map(({ s, order }) => ({ table: 'steps', id: s.id, data: { ...s, order } }));

  function open(patch) { Object.assign(S, patch); draw(); scrollTo(0, 0); }

  function newRoutine() {
    const id = B.newId('r');
    Object.assign(S, { view: 'routine', routine: id, step: null, pane: 'mid' });
    // it starts only when you tap, so a half-made routine never rings
    change([{ table: 'routines', id, data: { id, name: 'New routine', color: 'accent', mode: 'timed', leaveBy: null, taskId: null, shared: false, start: 'ask' } }]);
    focus('r.name');
  }

  function copyRoutine(id) {
    const r = B.get('routines', id), to = B.newId('r'), rows = [{ table: 'routines', id: to, data: { ...r, id: to, name: (r.name.slice(0, 35) + ' copy'), start: 'ask', taskId: null } }];
    for (const x of of('steps', id)) { const n = B.newId('s'); rows.push({ table: 'steps', id: n, data: { ...x, id: n, routineId: to } }); }
    Object.assign(S, { routine: to, step: null, pane: 'mid' });
    // it starts only when you tap and ticks no habit, so trying a change never disturbs the real one
    change(rows, 'Made “' + rows[0].data.name + '”. It starts only when you tap it.');
    focus('r.name');
  }

  function removeRoutine(id) {
    const r = B.get('routines', id), rows = [{ table: 'routines', id, data: null }];
    for (const table of ['steps', 'schedules', 'routine_starts']) for (const x of of(table, id)) rows.push({ table, id: x.id, data: null });
    Object.assign(S, { routine: null, step: null, pane: 'list' });
    change(rows, 'Deleted “' + r.name + '”.');
  }

  function addStep(kind) {
    const list = stepsOf(S.routine), at = list.findIndex(s => s.id === S.step), house = R.isHouse(kind), id = B.newId('s'), seconds = R.KINDS[kind][3];
    const s = R.asKind({ id, routineId: S.routine, order: -1, name: kind === 'Timer' ? 'New step' : kind, emoji: R.KINDS[kind][2], seconds, minSeconds: seconds, optional: false, note: '', actions: houseAction(kind), auto: house }, kind, '');
    list.splice(at < 0 ? list.length : at + 1, 0, s);
    Object.assign(S, { step: id, pane: 'side' });
    change(inOrder(list));
    focus('step.name');
  }

  function moveStep(from, to) {
    const list = stepsOf(S.routine);
    if (from < 0 || to < 0 || to > list.length || to === from || to === from + 1) return;
    const [s] = list.splice(from, 1);
    list.splice(to > from ? to - 1 : to, 0, s);
    change(inOrder(list));
  }

  // ---- what the house does in a step ----
  const HOUSE = {
    'Lights scene': { domain: 'scene', which: 'Scene' }, Heat: { domain: 'climate', which: 'Thermostat' }, Dyson: { domain: 'fan', which: 'Fan' },
    Vacuum: { domain: 'vacuum', which: 'Vacuum' }, 'TV, Sonos': { domain: 'media_player', which: 'Screen or speaker' },
  };
  const does = k => window.RoutineActions.does(k.domain), startOf = ([, , service, n]) => ({ service, data: n ? { [n.key]: n.to(n.start) } : {} }); // what a choice sets
  const inDomain = d => catalog.entities.filter(e => e.domain === d);
  const makeAction = (domain, service, entityId, data) => ({ phase: 'start', kind: 'ha.service', args: { domain, service, entityId: [entityId], data: data || {} } });
  function houseAction(kind) {
    const k = HOUSE[kind], all = k ? inDomain(k.domain) : [];
    if (!all.length) return [];
    const first = all.find(e => (kind === 'Lights scene' ? /relax/i : /tv/i).test(e.name)) || all[0];
    const { service, data } = startOf(does(k)[0]);
    return [makeAction(k.domain, service, first.entityId, data)];
  }
  const actionsOf = s => R.list(s.actions);
  const ruling = s => { const k = HOUSE[R.told(s).kind]; return k ? actionsOf(s).findIndex(a => a.kind === 'ha.service' && a.args && a.args.domain === k.domain) : -1; };
  function setRuling(id, patch) {
    const s = B.get('steps', id), k = HOUSE[R.told(s).kind], list = actionsOf(s).slice(), i = ruling(s), was = i < 0 ? makeAction(k.domain, does(k)[0][2], '') : list[i];
    const next = { ...was, args: { ...was.args, ...patch } };
    if (i < 0) list.push(next); else list[i] = next;
    saveStep(id, { actions: list });
  }
  function houseRows(s, kind) {
    const k = HOUSE[kind];
    if (!k) return null;
    const all = inDomain(k.domain), a = actionsOf(s)[ruling(s)], x = a ? a.args : { ...startOf(does(k)[0]), entityId: [] }, on = (x.entityId || [])[0], data = x.data || {};
    if (!all.length && !a) return h('div', null, h('p.notice', null, catalog.ok ? 'Home Assistant shows none to pick.' : 'Home Assistant did not answer, so there is nothing to pick right now.'));
    const name = e => (all.find(x => x.entityId === e) || {}).name || (e ? e.split('.')[1].replace(/_/g, ' ') : 'Choose');
    const now = does(k).find(d => d[2] === x.service) || [0, x.service], n = now[3], level = n && data[n.key] !== undefined ? n.from(data[n.key]) : '?', fade = Math.round((data.transition || 0) / 60);
    const withData = (key, v) => { const { [key]: gone, ...rest } = data; setRuling(s.id, { data: v ? { ...rest, [key]: v } : rest }); };
    return [
      row(k.which, '', value(k.which, name(on), () => all.map(e => ({ label: e.name, sub: e.area, on: e.entityId === on, go: () => setRuling(s.id, { ...(a ? {} : { data }), entityId: [e.entityId], service: x.service }) })), all.length > 10 ? { find: 'Search' } : {})),
      does(k).length > 1 && row('Do', '', value('Do', now[1], does(k).map(d => ({ label: d[1], on: d === now, go: () => d !== now && setRuling(s.id, startOf(d)) })))),
      kind === 'Lights scene' && row('Fades over', '', value('Fades over', fade ? fade + ' min' : 'At once', [0, 1, 5, 10, 20, 30].map(m => ({ label: m ? m + ' min' : 'At once', on: m === fade, go: () => withData('transition', m * 60) })))),
      n && row(n.label, '', value(n.label, level + n.unit, Array.from({ length: (n.max - n.min) / n.step + 1 }, (_, i) => n.min + i * n.step).map(t => ({ label: t + n.unit, on: t === level, go: () => withData(n.key, n.to(t)) })))),
    ];
  }

  // ---- how a routine starts ----
  const WAYS = { time: 'At a time', arrive: 'When I get home', leave: 'When I leave', sunset: 'At sunset', sunrise: 'At sunrise', entity: 'When a device changes' };
  const ON_OFF = ['on', 'off'];
  const STATES = { light: ON_OFF, switch: ON_OFF, fan: ON_OFF, binary_sensor: ON_OFF, input_boolean: ON_OFF, remote: ON_OFF, humidifier: ON_OFF, siren: ON_OFF, schedule: ON_OFF,
    media_player: ['playing', 'paused', 'idle', 'on', 'off'], cover: ['open', 'closed'], valve: ['open', 'closed'], lock: ['locked', 'unlocked'], vacuum: ['cleaning', 'returning', 'docked'],
    climate: ['heat', 'cool', 'off'], device_tracker: ['home', 'not_home'] };
  const statesOf = id => STATES[(id || '').split('.')[0]] || [];
  const args = x => (typeof x.args === 'string' ? JSON.parse(x.args) : x.args || {});
  const kindOf = w => (w.table === 'schedules' ? 'time' : w.row.kind === 'sun' ? args(w.row).event : w.row.kind);
  const waysOf = id => ['schedules', 'routine_starts'].flatMap(table => of(table, id).sort((a, b) => (a.id < b.id ? -1 : 1)).map(x => ({ table, row: x })));
  function daysText(days) {
    const d = [...R.list(days)].sort(), k = d.join('');
    return k === '1234567' ? 'Every day' : k === '12345' ? 'Weekdays' : k === '67' ? 'Weekends' : d.length === 1 ? DAYS[d[0] - 1] + 's' : d.map(x => DAYS[x - 1].slice(0, 3)).join(', ') || 'No day picked';
  }
  function wayText(w) {
    const k = kindOf(w), a = w.table === 'schedules' ? {} : args(w.row);
    if (k === 'time') return daysText(w.row.days) + ', ' + clock(minuteOf(w.row.time));
    if (k === 'entity') return placeName(a.entityId) + ' ' + (a.to || '').replace(/_/g, ' ');
    return WAYS[k] || k;
  }
  const startText = id => waysOf(id).map(wayText).join(' · ') || 'Only when I tap';

  function setWay(way, kind, anchor) {
    const rows = way ? [{ table: way.table, id: way.row.id, data: null }] : [], routineId = S.routine;
    const make = (table, data) => { const id = B.newId(table === 'schedules' ? 'sch' : 'st'); change(rows.concat({ table, id, data: { id, routineId, ...data } })); };
    if (!kind) return change(rows);
    if (kind === 'time') return make('schedules', { time: '08:00', days: [1, 2, 3, 4, 5], alarm: false });
    if (kind === 'sunset' || kind === 'sunrise') return make('routine_starts', { kind: 'sun', args: { event: kind } });
    if (kind === 'entity') return menu(anchor, devices(null, d => make('routine_starts', { kind, args: { entityId: d.entityId, to: statesOf(d.entityId)[0] } })), { find: 'Search devices' });
    const who = sources.people[0];
    if (!who) return say('Home Assistant did not say who lives here, so this way is not there yet.');
    make('routine_starts', { kind, args: { person: who.entityId } });
  }
  const devices = (now, go) => { const l = sources.entities.filter(e => statesOf(e.entityId).length).map(e => ({ label: e.name, sub: (e.state || '').replace(/_/g, ' '), on: e.entityId === now, go: () => go(e) })); return l.length ? l : ['Home Assistant did not answer']; };

  function wayRows(w, i, all) {
    const k = kindOf(w), x = w.row, a = w.table === 'schedules' ? {} : args(x), n = all.length > 1 ? ' ' + (i + 1) : '';
    const save = patch => change([{ table: w.table, id: x.id, data: { ...B.get(w.table, x.id), ...patch } }]);
    const pick = h('button.val', { 'aria-label': 'Starts' + n + ': ' + WAYS[k], 'aria-haspopup': 'menu', f: 'v.Starts' + n, onclick: e => { const at = e.currentTarget; menu(at, Object.entries(WAYS).map(([id, label]) => ({ label, on: id === k, go: () => id !== k && setWay(w, id, at) })).concat({ label: all.length > 1 ? 'Take this one away' : 'Only when I tap', go: () => setWay(w, null) })); } }, h('span', null, WAYS[k]), icon('chevd', 13));
    const days = R.list(x.days);
    return [
      row(i ? 'Also starts' : 'Starts', '', pick),
      k === 'time' && h('div.time', null,
        row('Time', '', field('Time' + n, x.time, v => v && save({ time: v }), { type: 'time', cls: 'big-in' })),
        h('div.days', { role: 'group', 'aria-label': 'Days' + n }, DAYS.map((d, j) => h('button', { 'aria-label': d, 'aria-pressed': String(days.includes(j + 1)), f: d + n, onclick: () => { const now = R.list(B.get('schedules', x.id).days); save({ days: (now.includes(j + 1) ? now.filter(q => q !== j + 1) : now.concat(j + 1)).sort() }); } }, d[0]))),
        !days.length && h('p.notice', null, 'Pick a day, or it never starts.')),
      k === 'time' && routine().start !== 'auto' && row('Ring like an alarm', 'Full screen on the phone, not a notification', toggle('Ring like an alarm' + n, x.alarm, alarm => save({ alarm }))),
      (k === 'arrive' || k === 'leave') && sources.people.length > 1 && row('Who', '', value('Who' + n, placeName(a.person), sources.people.map(p => ({ label: p.name, on: p.entityId === a.person, go: () => save({ args: { ...a, person: p.entityId } }) })))),
      k === 'entity' && row('Device', '', value('Device' + n, placeName(a.entityId), () => devices(a.entityId, d => save({ args: { entityId: d.entityId, to: statesOf(d.entityId)[0] } })), { find: 'Search devices' })),
      k === 'entity' && row('Changes to', '', value('Changes to' + n, (a.to || '').replace(/_/g, ' '), [...new Set(statesOf(a.entityId).concat(a.to))].map(t => ({ label: t.replace(/_/g, ' '), on: t === a.to, go: () => save({ args: { ...a, to: t } }) })))),
    ];
  }

  function tellChips(r) {
    const on = r.tellOn === undefined || r.tellOn === null ? [{ to: 'phone' }] : R.list(r.tellOn), has = to => on.some(t => t.to === to);
    const voice = sources.entities.find(e => e.entityId.startsWith('tts.')), speakers = sources.entities.filter(e => e.entityId.startsWith('media_player.'));
    const set = tellOn => saveRoutine(r.id, { tellOn });
    const chip = (to, label) => h('button.rn-btn', { 'aria-pressed': String(has(to)), f: 'tell.' + to, disabled: to === 'sonos' && !has(to) && !(voice && speakers.length), title: to === 'sonos' && !voice ? 'Home Assistant has no voice to read it' : null,
      onclick: e => {
        if (has(to)) return set(on.filter(t => t.to !== to));
        if (to !== 'sonos') return set(on.concat({ to }));
        menu(e.currentTarget, ['Which speaker says it', ...speakers.map(p => ({ label: p.name, go: () => set(on.concat({ to, entityId: p.entityId, tts: voice.entityId })) }))]);
      } }, label);
    return h('section.sec', null, h('h3', null, 'Tell me on'), h('div.chips', null, chip('phone', 'Phone'), chip('tablet', 'Tablet'), chip('watch', 'Watch'), chip('sonos', 'Sonos')));
  }

  function routineSide(r) {
    const ways = waysOf(r.id), auto = r.start === 'auto', holiday = sources.calendars.find(c => /holiday/i.test(c.name));
    const habits = B.all('tasks').filter(t => (t.recurrence && !t.done) || t.id === r.taskId).sort((a, b) => (a.title || '').localeCompare(b.title || '')), habit = habits.find(t => t.id === r.taskId);
    const add = e => { const at = e.currentTarget; menu(at, Object.entries(WAYS).map(([id, label]) => ({ label, go: () => setWay(null, id, at) }))); };
    return [
      h('div.head', null, h('h2.sp', null, 'When and how')),
      h('div.stack', null,
        ways.length ? ways.map((w, i) => wayRows(w, i, ways)) : row('Starts', '', h('button.val', { 'aria-label': 'Starts: Only when I tap', 'aria-haspopup': 'menu', f: 'v.Starts', onclick: add }, h('span', null, 'Only when I tap'), icon('chevd', 13))),
        ways.length > 0 && h('div.ln', null, h('button.rn-btn.quiet.leaf', { 'aria-haspopup': 'menu', f: 'way.add', onclick: add }, icon('plus', 15), 'Another way to start')),
        ways.length > 0 && row('Runs on its own', auto ? 'Your hub starts it' : 'You get a Start button', toggle('Runs on its own', auto, on => saveRoutine(r.id, { start: on ? 'auto' : 'ask' }))),
        ways.length > 0 && row('Skip on holidays', holiday || r.skipCalendar ? '' : 'Home Assistant has no holiday calendar', toggle('Skip on holidays', r.skipCalendar, on => saveRoutine(r.id, { skipCalendar: on ? holiday.entityId : null }), { disabled: !holiday && !r.skipCalendar })),
        row('Leave by', 'Shortens steps when you are late', r.leaveBy && ico('close', 'No leave-by', () => saveRoutine(r.id, { leaveBy: null })), field('Leave by', r.leaveBy, v => saveRoutine(r.id, { leaveBy: v || null }), { type: 'time', cls: 'big-in' })),
        row('Ticks the habit', 'When you finish it', value('Ticks the habit', habit ? habit.title : 'None', [{ label: 'None', on: !habit, go: () => saveRoutine(r.id, { taskId: null }) }, ...habits.map(t => ({ label: t.title || t.id, on: t === habit, go: () => saveRoutine(r.id, { taskId: t.id }) }))], habits.length > 10 ? { find: 'Search habits' } : {}))),
      tellChips(r),
      stepsOf(r.id).length > 0 && h('p.hint', null, 'Pick a step to change it.'),
    ];
  }

  // ---- a step ----
  function subText(s) {
    const { kind, note } = R.told(s), a = [], lasts = secondsOf(s);
    if (kind === 'Workout') {
      const d = dayOf(s);
      a.push(d ? (B.get('workout_days', s.workout || '') === d ? d.name : 'Next in line: ' + d.name) : 'No workout day yet');
      if (d) a.push(R.dayList(d, null, false, gone()).length + ' exercises');
    } else if (R.isHouse(kind)) a.push(actionsOf(s).map(x => window.RoutineActions.label(x, actionContext(s))).join(', ') || 'Nothing picked yet');
    if (note) a.push(note);
    if (kind !== 'Workout' && s.minSeconds < lasts) a.push(mins(s.minSeconds) + ' min when late');
    if (s.optional) a.push('can be skipped');
    if (s.auto) a.push('moves on by itself');
    return a.join(' · ');
  }
  const gone = () => B.all('exercises').filter(x => x.removed).map(x => x.id);
  const sign = (s, size) => { const own = (s.emoji || '').trim(), known = Object.values(R.KINDS).some(k => k[2] === own); return own && !known ? h('span.own', { 'aria-hidden': 'true' }, own) : icon(R.KINDS[R.told(s).kind][0], size); };

  function actionContext(s) {
    const list = stepsOf(s.routineId);
    return { isLast: list.length > 0 && list[list.length - 1].id === s.id, selfId: s.routineId, tasks: B.all('tasks'), routines: routines(), entities: catalog.entities, catalogOk: catalog.ok,
      retryCatalog: async () => { await loadHouse(); draw(); } };
  }
  const housePart = s => window.RoutineActions.panel({ id: s.id, actions: actionsOf(s).slice() }, { ...actionContext(s), onChange: (actions, removed) => { const now = B.get('steps', s.id); if (now) put({ ...now, actions }, removed && 'Removed “' + removed + '”.'); } });

  const kindItems = go => GROUPS.flatMap((g, i) => [g, ...Object.entries(R.KINDS).filter(([, k]) => k[1] === i).map(([label, k]) => ({ label, icon: k[0], go: () => go(label) }))]);
  function toKind(id, kind) {
    const s = B.get('steps', id), was = R.told(s).kind;
    if (kind === was) return;
    let next = R.asKind(s, kind);
    if (R.isHouse(kind) && kind !== 'Any house action' && !actionsOf(s).some(a => a.kind === 'ha.service' && a.args.domain === HOUSE[kind].domain)) next.actions = actionsOf(s).filter(a => !(R.isHouse(was) && a === actionsOf(s)[ruling(s)])).concat(houseAction(kind));
    if (kind === 'Workout' && s.seconds === 300) next = R.lasting(next, 2700);
    put(next);
  }
  const lasts = (id, seconds) => put(R.lasting(B.get('steps', id), Math.min(36000, Math.max(5, seconds))));
  function removeStep(id) { const s = B.get('steps', id); Object.assign(S, { step: null, pane: 'mid' }); change([{ table: 'steps', id, data: null }], 'Removed “' + s.name + '”.'); }
  function copyStep(id) {
    const list = stepsOf(S.routine), i = list.findIndex(s => s.id === id), c = { ...list[i], id: B.newId('s'), order: -1 };
    list.splice(i + 1, 0, c);
    S.step = c.id;
    change(inOrder(list));
  }
  const nameField = s => field('Step name', s.name, v => v.trim() && saveStep(s.id, { name: v.trim() }), { cls: 'title.small', f: 'step.name', max: 60 });
  function stepButtons(s) {
    const i = stepsOf(s.routineId).findIndex(x => x.id === s.id), n = stepsOf(s.routineId).length;
    return h('div.icos', null, ico('arrowu', 'Move the step up', () => moveStep(i, i - 1), { disabled: i === 0 }), ico('arrowd', 'Move the step down', () => moveStep(i, i + 2), { disabled: i === n - 1 }),
      ico('copy', 'Copy this step', () => copyStep(s.id)), ico('trash', 'Remove this step', () => removeStep(s.id)), ico('close', 'Close the step', () => open({ step: null, pane: 'mid' })));
  }
  const shortest = s => row('Shortest it can be', 'When you are running late', h('span.s', null, 'min'), field('Shortest it can be', mins(s.minSeconds), v => { const n = number(v, 0.08, 600, 0.01); if (n) saveStep(s.id, { minSeconds: Math.min(B.get('steps', s.id).seconds, Math.round(n * 60)) }); }, { mode: 'decimal' }));
  const common = (s, kind) => [
    kind !== 'Workout' && row('Move on by itself', '', toggle('Move on by itself', s.auto, auto => saveStep(s.id, { auto }))),
    row('Can be skipped', 'First to go when you are late', toggle('Can be skipped', s.optional, optional => saveStep(s.id, { optional }))),
    row('Say it out loud', '', toggle('Say it out loud', s.say, say => saveStep(s.id, { say }))),
    row('Your own emoji', 'Instead of the icon', field('Your own emoji', Object.values(R.KINDS).some(k => k[2] === (s.emoji || '').trim()) ? '' : s.emoji, v => put(R.asKind({ ...B.get('steps', s.id), emoji: v.trim() }, kind)), { max: 8 })),
    kind !== 'Checklist' && h('div', null, field('Note', R.told(s).note, v => put(R.asKind(B.get('steps', s.id), kind, v.trim())), { cls: 'wide', placeholder: 'Note', max: 200 })),
  ];

  function checklist(s) {
    const lines = R.told(s).note.split(', ').filter(Boolean);
    const save = (i, v) => { const l = lines.slice(); l[i] = v.replace(/,\s*/g, ' ').trim(); put(R.asKind(B.get('steps', s.id), 'Checklist', l.filter(Boolean).join(', '))); };
    return h('div.lines', null, h('b', null, 'To tick off'), lines.concat(lines.length < 12 ? '' : []).map((x, i) => field('Line ' + (i + 1), x, v => save(i, v), { cls: 'wide', placeholder: 'Add a line', max: 60 })));
  }

  function usual(s) {
    const runs = B.all('step_runs').filter(r => r.stepId === s.id).sort((a, b) => b.at - a.at), n = R.learn(s.seconds, runs);
    return n && h('p.tip', null, 'You usually take ' + mins(n) + ' min.', h('button.rn-btn.quiet.leaf', { onclick: () => lasts(s.id, n) }, 'Use ' + mins(n)));
  }

  function stepSide(s) {
    const { kind } = R.told(s), house = R.isHouse(kind), nudge = by => () => { const now = B.get('steps', s.id).seconds; lasts(s.id, by < 0 ? Math.max(30, now <= 120 ? now - 30 : now - 60) : now < 120 ? now + 30 : now + 60); };
    const acts = h('details.acts-box', { open: kind === 'Any house action' || S.more, ontoggle: e => { S.more = e.currentTarget.open; } }, h('summary', null, 'The house does', h('span.s', null, house ? 'More than one thing' : actionsOf(s).length ? actionsOf(s).length + ' set' : 'Nothing yet')), housePart(s));
    return [
      h('div.head.wrap', null, h('button.rn-btn.quiet.back', { onclick: () => open({ step: null, pane: 'mid' }) }, icon('chevl', 16), 'Steps'), sign(s, 24), nameField(s), stepButtons(s)),
      h('div.big', null, h('button.rn-btn', { 'aria-label': 'Shorter', f: 'less', onclick: nudge(-1) }, icon('minus')),
        h('div', null, field('Minutes', mins(s.seconds), v => { const n = number(v, 0.08, 600, 0.01); if (n) lasts(s.id, Math.round(n * 60)); }, { mode: 'decimal', f: 'step.min' }), h('div.s', null, 'minutes')),
        h('button.rn-btn', { 'aria-label': 'Longer', f: 'more', onclick: nudge(1) }, icon('plus'))),
      usual(s),
      h('div.stack', null, row('Kind of step', '', value('Kind of step', kind, kindItems(k => toKind(s.id, k)))), houseRows(s, kind), kind === 'Checklist' && checklist(s), !house && shortest(s), common(s, kind)),
      acts,
    ];
  }
  // A workout step is its day (liftz.js); what it shares with other steps is folded under it.
  const workoutExtras = s => h('details.acts-box', { open: S.more, ontoggle: e => { S.more = e.currentTarget.open; } }, h('summary', null, 'The step itself', h('span.s', null, s.name + (s.optional ? ', can be skipped' : ''))),
    h('div.stack', null, row('Name', '', nameField(s)), row('Kind of step', '', value('Kind of step', 'Workout', kindItems(k => toKind(s.id, k)))), shortest(s), common(s, 'Workout')), h('p.hint', null, 'The house does'), housePart(s));

  // ---- the three columns ----
  const newButton = h('button.rn-btn', { id: 'new', f: 'new', onclick: newRoutine }, 'New routine'); // one for good: the light of its press crosses it while the page redraws
  function list() {
    const all = routines(), days = R.line(B.all('workout_days')), next = nextDay();
    newButton.classList.toggle('primary', !all.length);
    const item = (on, name, sub, seconds, go) => h('li.it' + (on ? '.on' : ''), null, h('div', null, h('h2.name', null, name), h('p.s', null, sub)), seconds !== null && h('span.t', null, mins(seconds), h('small', null, ' min')),
      h('button.cover', { 'aria-label': 'Open ' + name, 'aria-current': on ? 'true' : null, f: 'open.' + name, onclick: go }));
    return [
      h('div.grp', null, h('h1.rn-title', null, 'Routines'), newButton),
      all.length ? h('ul', { id: 'routines' }, all.map(r => item(S.view === 'routine' && r.id === S.routine, r.name, startText(r.id), Math.round(total(r.id) / 60) * 60, () => open({ view: 'routine', routine: r.id, step: null, pane: 'mid' })))) : h('p.empty', null, 'No routines yet.'),
      h('div.grp', null, h('h2', null, 'Liftz days'), h('button.rn-btn', { f: 'newday', onclick: () => window.RoutineLiftz.newDay() }, 'New day')),
      days.length ? h('ul', { id: 'days' }, days.map(d => item(S.view === 'day' && d.id === S.day, d.name, window.RoutineLiftz.whenText(d) + (d.id === next ? ', next up' : ''), d.minutes ? d.minutes * 60 : null, () => open({ view: 'day', day: d.id, pane: 'side' })))) : h('p.empty', null, 'No workout days yet.'),
      h('ul', null, item(S.view === 'defaults', 'Liftz defaults', 'For a new exercise', null, () => open({ view: 'defaults', pane: 'side' }))),
    ];
  }

  function lastText(run) {
    if (!run) return 'Never run';
    const d = new Date(run.finishedAt || run.startedAt), ago = Math.round((new Date().setHours(0, 0, 0, 0) - new Date(d).setHours(0, 0, 0, 0)) / 864e5);
    return 'Last run ' + (ago === 0 ? 'today' : ago === 1 ? 'yesterday' : ago > 1 && ago < 7 ? ago + ' days ago' : d.toLocaleDateString(undefined, { day: 'numeric', month: 'short' }));
  }

  function play(r) {
    const steps = stepsOf(r.id).map(s => ({ ...s, actions: actionsOf(s) })), lengths = {};
    for (const s of steps) if (R.told(s).kind === 'Workout') lengths[s.id] = secondsOf(s);
    window.RoutinePlayer.start({ routine: r, steps, schedules: of('schedules', r.id), lastRun: lastRun(r.id), lengths });
  }

  function mid(r) {
    const steps = stepsOf(r.id), T = Math.round(total(r.id) / 60), time = of('schedules', r.id).map(s => s.time).sort()[0], from = time ? minuteOf(time) : null;
    const when = r.leaveBy ? 'Start by ' + clock(minuteOf(r.leaveBy) - T) + ' to leave at ' + clock(minuteOf(r.leaveBy)) : from !== null ? clock(from) + ' to ' + clock(from + T) : 'Starts when you tap it';
    let at = from === null ? null : from * 60;
    const more = e => menu(e.currentTarget, [{ icon: 'copy', label: 'Make a copy', go: () => copyRoutine(r.id) }, { icon: 'trash', label: 'Delete this routine', danger: true, go: () => removeRoutine(r.id) }]);
    return [
      h('div.head.wrap', null, h('button.rn-btn.quiet.back', { onclick: () => open({ pane: 'list' }) }, icon('chevl', 16), 'Back'),
        field('Routine name', r.name, v => v.trim() && saveRoutine(r.id, { name: v.trim() }), { cls: 'title', f: 'r.name', max: 40, tag: 'textarea' }),
        h('div.icos', null, undoButton(), h('button.rn-btn.quiet.ico', { 'aria-label': 'More for ' + r.name, 'aria-haspopup': 'menu', f: 'r.more', onclick: more }, icon('more')),
          h('button.rn-btn.primary', { f: 'start', onclick: () => play(r) }, icon('play', 15), 'Start'))),
      h('div.sum', null, h('span.t', null, String(T), h('small', null, ' min')), h('span.s', null, (r.leaveBy || from !== null || !waysOf(r.id).length ? when : startText(r.id)) + ' · ' + lastText(lastRun(r.id)))),
      steps.length ? h('div.tl', { 'aria-hidden': 'true' }, steps.map(s => h('i' + (s.id === S.step ? '.me' : '') + (s.optional ? '.opt' : ''), { title: s.name, style: 'flex:' + Math.max(secondsOf(s), 30) + ' 1 0', onclick: () => open({ step: s.id, pane: 'side' }) }))) : h('p.empty', null, 'No steps yet. Add the first one below.'),
      h('ol.stack', { id: 'steps' }, steps.map((s, i) => {
        const lasts = secondsOf(s), begins = at, sub = subText(s);
        if (at !== null) at += lasts;
        return h('li.step' + (s.id === S.step ? '.on' : ''), { draggable: 'true', 'data-i': i }, h('span.grip', { 'aria-hidden': 'true' }, icon('grip')), begins !== null && h('span.at', null, clock(Math.round(begins / 60))), sign(s, 20),
          h('span.nm', null, h('b', null, s.name), sub && h('span.s', null, sub)), h('span.t', null, mins(lasts), h('small', null, ' min')),
          h('button.cover', { 'aria-label': s.name + ', ' + mins(lasts) + ' min', 'aria-current': s.id === S.step ? 'true' : null, 'aria-keyshortcuts': 'Alt+ArrowUp Alt+ArrowDown', f: 'step.' + s.id, onclick: () => open({ step: s.id === S.step ? null : s.id, pane: s.id === S.step ? 'mid' : 'side' }),
            onkeydown: e => { if (e.altKey && (e.key === 'ArrowUp' || e.key === 'ArrowDown')) { e.preventDefault(); moveStep(i, i + (e.key === 'ArrowUp' ? -1 : 2)); } } }));
      })),
      h('div.add', null, h('button.rn-btn', { 'aria-haspopup': 'menu', f: 'add', onclick: e => menu(e.currentTarget, kindItems(addStep)) }, icon('plus', 16), 'Add a step'),
        QUICK.map(k => h('button.rn-btn.quiet.quick', { 'aria-label': 'Add: ' + k, f: 'add.' + k, onclick: () => addStep(k) }, icon(R.KINDS[k][0], 16), k))),
    ];
  }
  const undoButton = () => ico('undo', 'Undo, Ctrl+Z', undo, { disabled: !B.canUndo });
  function undo() { quiet(); if (B.undo()) draw(); }

  // A wide page opens on the routine you ran last, else the first.
  const latest = () => { const l = routines().map(r => r.id), ran = id => (lastRun(id) || { startedAt: 0 }).startedAt; return l.sort((a, b) => ran(b) - ran(a))[0] || null; };
  function paint() {
    if (S.view === 'routine' && !routine()) Object.assign(S, { routine: wide() ? latest() : null, step: null, pane: 'list' });
    if (S.step && (!step() || step().routineId !== S.routine)) Object.assign(S, { step: null, pane: S.pane === 'side' ? 'mid' : S.pane });
    if (S.view === 'day' && !(B.get('workout_days', S.day) && !B.get('workout_days', S.day).removed)) { Object.assign(S, { view: 'routine', day: null, pane: 'list' }); return paint(); }
    const r = S.view === 'routine' && routine(), s = r && step(), lift = s && R.told(s).kind === 'Workout', L = window.RoutineLiftz;
    $('page').className = ['at-' + S.pane, lift ? 'lift' : S.view !== 'routine' ? 'day' : '', r || S.view !== 'routine' ? '' : 'bare'].join(' ').trim();
    const fill = (id, kids) => $(id).replaceChildren(...[kids].flat(3).filter(Boolean));
    fill('list', list());
    fill('mid', r ? mid(r) : []);
    fill('side', S.view === 'defaults' ? L.defaults(undoButton) : S.view === 'day' ? L.day(B.get('workout_days', S.day), null, undoButton) : lift ? L.day(dayOf(s), s, undoButton).concat(workoutExtras(s)) : s ? stepSide(s) : r ? routineSide(r) : []);
  }
  const wide = () => $('page').clientWidth > 860;

  // ---- drag a step: a line shows where it lands ----
  let drag = null;
  const spot = e => { const l = [...document.querySelectorAll('#steps .step')], i = l.findIndex(x => { const b = x.getBoundingClientRect(); return e.clientY < b.top + b.height / 2; }); return i < 0 ? l.length : i; };
  const lineAt = i => { const l = [...document.querySelectorAll('#steps .step')]; l.forEach((x, j) => { x.classList.toggle('drop', j === i); x.classList.toggle('drop-end', i === l.length && j === i - 1); }); };
  document.addEventListener('dragstart', e => { const s = e.target.closest && e.target.closest('.step'); if (s) { drag = +s.dataset.i; e.dataTransfer.effectAllowed = 'move'; e.dataTransfer.setData('text/plain', ''); s.classList.add('dragged'); } });
  document.addEventListener('dragover', e => { if (drag !== null && e.target.closest('#mid')) { e.preventDefault(); lineAt(spot(e)); } });
  document.addEventListener('drop', e => { if (drag !== null) { e.preventDefault(); const a = drag; drag = null; moveStep(a, spot(e)); } });
  document.addEventListener('dragend', () => { drag = null; lineAt(-1); document.querySelector('.dragged')?.classList.remove('dragged'); });

  // ---- start ----
  function show(kind) {
    $('status').hidden = !kind;
    $('page').hidden = !!kind;
    if (!kind) return;
    $('status-text').textContent = STATUS[kind];
    $('key-form').hidden = kind !== 'badKey';
    $('retry').hidden = kind !== 'error';
  }
  // Never throws: a house that does not answer only leaves its pickers empty.
  async function loadHouse() {
    const [c, s] = await Promise.all([B.api('/v1/actions/catalog').catch(() => null), B.api('/v1/routines/sources').catch(() => null)]);
    catalog = { ok: !!c, entities: (c && c.entities) || [] };
    if (s) sources = s;
  }
  async function load() {
    show('loading');
    try {
      await B.look();
      show(null);
      draw();
      followed();
    } catch (e) { return show(e.kind === 'badKey' ? 'badKey' : 'error'); }
    await loadHouse();
    if (!busy()) draw();
  }

  window.RoutineParts.onPaint(paint);
  const followed = () => window.RoutinePlayer.watch(B.all('runs').filter(r => r.routineId !== LIFTZ)); // a run that goes on stands in the bar on top
  window.RoutinePage = { S, open, change, dayOf, stepsOf };
  B.onState((state, text) => {
    $('notice').hidden = state === 'back' || state === 'refused';
    $('notice-text').textContent = state === 'badKey' ? STATUS.badKey : 'Not saved yet: the hub does not answer. Your changes are kept here while this page is open, and are sent when it does.';
    if (state === 'refused') { say('The hub did not take that: ' + (text || 'no reason given')); draw(); }
  });
  $('undo-btn').addEventListener('click', undo);
  $('send').addEventListener('click', () => B.send());
  $('retry').addEventListener('click', load);
  $('key-form').addEventListener('submit', e => { e.preventDefault(); localStorage.setItem('hubKey', $('key-input').value.trim()); $('key-input').value = ''; load(); });
  addEventListener('keydown', e => {
    if (document.querySelector('.pl')) return; // the player is open
    if ((e.ctrlKey || e.metaKey) && !e.shiftKey && e.key.toLowerCase() === 'z' && !(e.target.matches('input, textarea') && e.target.value !== e.target.dataset.was)) { e.preventDefault(); undo(); }
    if (e.key === 'Escape' && S.step) open({ step: null, pane: 'mid' });
  });
  addEventListener('beforeunload', e => { if (B.unsent) e.preventDefault(); });
  load().then(() => B.watch(() => { followed(); if (!busy()) draw(); }));
})();
