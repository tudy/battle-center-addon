// Liftz on the Routines page: one workout day with every set, weight, rep and rest (contract/workouts, version 2), and the defaults a new exercise
// starts with. Nothing changes by itself: what an exercise did last time stands beside its sets, and grey numbers are what a set would start at when
// nothing is typed. Removing writes "removed", so old workouts keep their names.
(function () {
  const B = window.Book, R = window.RoutineRules, P = window.RoutineParts;
  const { h, icon, ico, field, toggle, value, row, menu, say, focus, mmss, seconds, number } = P;
  const page = () => window.RoutinePage;
  const KINDS = [['warmup', 'Warm-up'], ['work', 'Work'], ['drop', 'Drop set'], ['failure', 'To failure']];
  const WHEN = [['line', 'In line'], ['1', 'Mondays'], ['2', 'Tuesdays'], ['3', 'Wednesdays'], ['4', 'Thursdays'], ['5', 'Fridays'], ['6', 'Saturdays'], ['7', 'Sundays'], ['pick', 'When I pick it']];
  const DEFAULTS = { liftzSets: 3, liftzReps: 10, liftzStep: 5, liftzRest: 90, liftzWarmupRest: 60, liftzMove: 120, liftzSetSeconds: 40, liftzBreakStarts: 'auto', liftzBreakEnds: 'buzz' };
  const pref = key => { const p = B.get('prefs', key); return p && p.value !== undefined && p.value !== null ? p.value : DEFAULTS[key]; };
  const whenText = d => (WHEN.find(w => w[0] === (d.when || 'line')) || WHEN[0])[1];
  const exercise = id => B.get('exercises', id);
  const S = () => page().S;
  let library = null; // the lifts to pick from: [id, name, muscles, helps, with], read when first asked for

  // ---- writing: a day is one row ----
  const change = (rows, text) => page().change(rows, text);
  const dayRow = d => ({ table: 'workout_days', id: d.id, data: { ...d, v: 2 } });
  const saveDay = (id, patch, text) => change([dayRow({ ...B.get('workout_days', id), ...patch })], text);
  const where = d => (S().home && d.home ? 'home' : 'exercises');
  const listOf = d => R.list(d[where(d)]);
  const saveList = (id, edit, text, more = []) => { const d = B.get('workout_days', id), l = listOf(d).map(e => ({ ...e })); edit(l); change([dayRow({ ...d, [where(d)]: l }), ...more], text); };
  // The sets of an entry, one by one. An exercise that only has a number of sets gets them with nothing said, so each still starts at last time's numbers.
  const plan = (e, x) => (e.plan ? R.fitted(e).plan : Array.from({ length: e.sets }, () => ({ kind: 'work', weight: null, reps: null, rest: x ? x.restSeconds : 90, short: true })));
  const saveSets = (id, at, edit, text) => saveList(id, l => { const sets = plan(l[at], exercise(l[at].exerciseId)).map(s => ({ ...s })); edit(sets); l[at] = { ...l[at], sets: sets.length, plan: sets }; }, text);
  const saveExercise = (id, patch) => change([{ table: 'exercises', id, data: { ...exercise(id), ...patch, v: 2 } }]);

  function newDay() {
    const line = R.line(B.all('workout_days')), id = B.newId('wd'), d = { id, name: 'New day', order: line.length ? Math.max(...line.map(x => x.order || 0)) + 1 : 0, exercises: [], minutes: 45 };
    const s = S();
    if (!(s.view === 'routine' && s.step && !line.length)) Object.assign(s, { view: 'day', day: id, pane: 'side' }); // the first day made from a Workout step stays in it
    change([dayRow(d)]);
    focus('day.name');
  }
  function copyDay(id) {
    const d = B.get('workout_days', id), to = B.newId('wd'), line = R.line(B.all('workout_days'));
    Object.assign(S(), { view: 'day', day: to, pane: 'side' });
    change([dayRow({ ...d, id: to, name: (d.name + ' copy').slice(0, 60), order: Math.max(...line.map(x => x.order || 0)) + 1 })]);
  }
  function moveDay(id, by) {
    const l = R.line(B.all('workout_days')), i = l.findIndex(d => d.id === id);
    if (!l[i + by]) return;
    l.splice(i + by, 0, l.splice(i, 1)[0]);
    change(l.map((d, order) => ({ d, order })).filter(({ d, order }) => d.order !== order).map(({ d, order }) => dayRow({ ...d, order })));
  }

  // ---- which exercise: yours first, then the library; typing finds one or names a new one ----
  async function pick(anchor, inDay, go) {
    if (!library) library = fetch('/routines/lifts.json').then(r => (r.ok ? r.json() : { lifts: [] })).then(j => j.lifts, () => []);
    const lifts = await library;
    const yours = B.all('exercises').filter(x => !x.removed), names = new Set(yours.map(x => x.name.toLowerCase())), used = new Set(inDay);
    const fresh = (name, lib) => {
      const x = { id: B.newId('ex'), name: name.slice(0, 60), restSeconds: pref('liftzRest'), weightStep: pref('liftzStep'), note: '', v: 2 };
      if (lib) Object.assign(x, { lib: lib[0], muscles: lib[2], helps: lib[3] }, lib[4] === 'body only' ? { load: 'body' } : {});
      return x;
    };
    menu(anchor, [
      ...(yours.length ? ['Yours'] : []),
      ...yours.filter(x => !used.has(x.id)).sort((a, b) => a.name.localeCompare(b.name)).map(x => ({ label: x.name, sub: (x.muscles || []).join(', '), go: () => go(x, false) })),
      'Library',
      ...lifts.filter(l => !names.has(l[1].toLowerCase())).map(l => ({ label: l[1], sub: [...l[2], l[4]].filter(Boolean).join(', '), go: () => go(fresh(l[1], l), true) })),
    ], { find: 'Name, muscle or equipment', make: name => { const have = yours.find(x => x.name.toLowerCase() === name.toLowerCase()); if (have) say(have.name + ' is in this day already.'); else go(fresh(name), true); } });
  }
  const made = (x, isNew) => (isNew ? [{ table: 'exercises', id: x.id, data: x }] : []);
  const addExercise = id => e => pick(e.currentTarget, listOf(B.get('workout_days', id)).map(x => x.exerciseId), (x, isNew) => {
    const last = lastOf(x.id), n = last.length || pref('liftzSets');
    const sets = Array.from({ length: n }, () => ({ kind: 'work', weight: null, reps: last.length ? null : pref('liftzReps'), rest: x.restSeconds, short: true }));
    saveList(id, l => l.push({ exerciseId: x.id, sets: n, plan: sets, move: pref('liftzMove') }), null, made(x, isNew));
  });
  const swapExercise = (id, i) => e => pick(e.currentTarget, listOf(B.get('workout_days', id)).map(x => x.exerciseId), (x, isNew) =>
    saveList(id, l => { l[i] = { ...l[i], exerciseId: x.id }; }, 'Swapped for ' + x.name + '. The sets stayed.', made(x, isNew)));

  // ---- last time ----
  const liveSets = () => { const live = new Set(B.all('workouts').map(w => w.id)); return B.all('sets').filter(s => live.has(s.workoutId)); };
  const lastOf = id => { const h = R.history(id, liveSets(), null, Date.now())[0]; return h ? h.sets : []; };
  const amount = w => (w % 1 ? w.toFixed(1) : String(w));

  // ---- one exercise ----
  function exercisePlate(d, e, i, list) {
    const x = exercise(e.exerciseId) || { name: 'An exercise this Hub does not have', restSeconds: 90 }, sets = plan(e, x), last = lastOf(e.exerciseId), unit = x.unit || 'lb', timed = x.count === 'seconds';
    const warm = sets.filter(s => s.kind === 'warmup').length, short = S().short, weightWord = x.load === 'body' ? '+ ' + unit : x.load === 'helped' ? '− ' + unit : unit;
    let work = 0;
    const more = ev => menu(ev.currentTarget, [
      'It counts', { label: 'Reps', on: !timed, go: () => saveExercise(x.id, { count: 'reps' }) }, { label: 'Seconds', on: timed, go: () => saveExercise(x.id, { count: 'seconds' }) },
      'The weight is', { label: 'On the bar or in hand', on: !x.load || x.load === 'weight', go: () => saveExercise(x.id, { load: 'weight' }) }, { label: 'Added to your body', on: x.load === 'body', go: () => saveExercise(x.id, { load: 'body' }) }, { label: 'Help, taken off', on: x.load === 'helped', go: () => saveExercise(x.id, { load: 'helped' }) },
      ...(liveSets().some(s => s.exerciseId === x.id) ? [] : ['Weighed in', { label: 'lb', on: unit === 'lb', go: () => saveExercise(x.id, { unit: 'lb' }) }, { label: 'kg', on: unit === 'kg', go: () => saveExercise(x.id, { unit: 'kg' }) }]),
      ...(x.note ? [] : ['', { label: 'Add a note', go: () => { noteOf = x.id; P.draw(); focus('note.' + x.id); } }]),
    ]);
    const lines = sets.map((s, j) => {
      const first = R.start(j + 1, [], last, sets), dim = short && !s.short ? '.dim' : '', n = 'Set ' + (j + 1) + ' ', then = s.kind === 'warmup' ? null : last[work++], key = part => 'x.' + e.exerciseId + '.' + j + '.' + part;
      const set = patch => saveSets(d.id, i, l => Object.assign(l[j], patch));
      const typed = (v, lo, hi, step) => (v.trim() === '' ? null : number(v, lo, hi, step));
      const kind = (KINDS.find(k => k[0] === s.kind) || KINDS[1])[1];
      const grey = s.weight === null && !last.length ? '–' : amount(first.weight);
      return h('div.set', { role: 'group', 'aria-label': n.trim() },
        h('span.n' + dim, null, String(j + 1)),
        h('button.val.kind' + (s.kind === 'warmup' ? '.warm' : '') + dim, { 'aria-label': n + 'kind: ' + kind, 'aria-haspopup': 'menu', f: key('k'), onclick: ev => menu(ev.currentTarget, KINDS.map(([id, label]) => ({ label, on: id === s.kind, go: () => set(id === 'warmup' && s.kind !== 'warmup' ? { kind: id, rest: pref('liftzWarmupRest') } : { kind: id }) }))) }, h('span', null, kind), icon('chevd', 12)),
        field(n + 'weight', s.weight === null || s.weight === undefined ? '' : amount(s.weight), v => set({ weight: typed(v, 0, 2000, 0.5) }), { f: key('w'), placeholder: grey, mode: 'decimal', cls: dim.slice(1) }),
        field(n + (timed ? 'seconds' : 'reps'), s.reps, v => set({ reps: typed(v, 1, 999) }), { f: key('r'), placeholder: String(first.reps), mode: 'numeric', cls: dim.slice(1) }),
        field(n + 'rest', mmss(s.rest), v => { const r = seconds(v); if (r !== null && r <= 5999) set({ rest: r }); }, { f: key('rest'), cls: dim.slice(1) }),
        h('span.lt' + dim, null, then ? amount(then.weight) + ' × ' + then.reps : ''),
        h('button.tick', { role: 'checkbox', 'aria-checked': String(!!s.short), 'aria-label': n + 'in the short version', f: key('short'), onclick: () => set({ short: !s.short }) }, h('i', null, icon('check', 13))),
        ico('close', 'Remove set ' + (j + 1) + ' of ' + x.name, () => saveSets(d.id, i, l => l.splice(j, 1), 'Removed a set of ' + x.name + '.'), { disabled: sets.length < 2 }));
    });
    const next = list[i + 1] && exercise(list[i + 1].exerciseId);
    return [
      h('section.ex.rn-panel', { 'aria-label': x.name },
        h('div.exh', null, field('Exercise name', x.name, v => v.trim() && exercise(e.exerciseId) && saveExercise(x.id, { name: v.trim() }), { cls: 'title.small', f: 'x.' + e.exerciseId + '.name', max: 60 }), !last.length && h('span.s', null, 'Not done yet'),
          h('div.icos', null, ico('arrowu', 'Move ' + x.name + ' up', () => saveList(d.id, l => l.splice(i - 1, 0, l.splice(i, 1)[0])), { disabled: i === 0 }), ico('arrowd', 'Move ' + x.name + ' down', () => saveList(d.id, l => l.splice(i + 1, 0, l.splice(i, 1)[0])), { disabled: !next }),
            ico('refresh', 'Swap ' + x.name + ' for another', swapExercise(d.id, i), { 'aria-haspopup': 'menu' }), ico('more', 'More for ' + x.name, more, { 'aria-haspopup': 'menu' }),
            ico('trash', 'Remove ' + x.name, () => saveList(d.id, l => l.splice(i, 1), 'Removed ' + x.name + '.')))),
        (x.note || noteOf === x.id) && field('Note for ' + x.name, x.note, v => saveExercise(x.id, { note: v.trim() }), { cls: 'wide', f: 'note.' + x.id, max: 200, placeholder: 'Note' }),
        h('div.sets', null, h('div.set.hd', { 'aria-hidden': 'true' }, h('span'), h('span.l', null, 'Set'), h('span', null, weightWord), h('span', null, timed ? 'Seconds' : 'Reps'), h('span', null, 'Rest'), h('span.lt', null, 'Last time'), h('span.c', null, 'Short'), h('span')), lines),
        h('button.rn-btn.quiet.leaf.addset', { f: 'x.' + e.exerciseId + '.add', 'aria-label': 'Add a set of ' + x.name, onclick: () => saveSets(d.id, i, l => l.push({ ...l[l.length - 1] })) }, icon('plus', 15), 'Add set')),
      next && h('div.brk' + (e.pair ? '.pair' : ''), null,
        e.pair ? [icon('link', 16), h('span', null, 'Takes turns with ' + next.name)] : [h('span', null, 'Break'), field('Break after ' + x.name, e.move === undefined || e.move === null ? '' : mmss(e.move), v => { const m = v.trim() === '' ? null : seconds(v); if (v.trim() === '' || (m !== null && m <= 5999)) saveList(d.id, l => { if (m === null) delete l[i].move; else l[i].move = m; }); }, { f: 'x.' + e.exerciseId + '.move', placeholder: mmss(sets.length ? sets[sets.length - 1].rest : 0) })],
        h('span.sp'), h('span', { 'aria-hidden': 'true' }, 'Pair them'), toggle('Pair ' + x.name + ' with ' + next.name, e.pair, on => saveList(d.id, l => { if (on) l[i].pair = true; else delete l[i].pair; }))),
    ];
  }
  let noteOf = null;

  // ---- a day: on its own, or as the Workout step that opens it ----
  function day(d, step, undoButton) {
    const s = S(), back = h('button.rn-btn.quiet.back', { onclick: () => page().open(step ? { step: null, pane: 'mid' } : { pane: 'list' }) }, icon('chevl', 16), step ? 'Steps' : 'Back');
    const which = step && (B.get('workout_days', step.workout || '') ? step.workout : 'next'), line = R.line(B.all('workout_days'));
    const opens = to => change([{ table: 'steps', id: step.id, data: { ...B.get('steps', step.id), workout: to } }]);
    const stepIcos = step && [ico('copy', 'Copy this step', () => copyStep(step)), ico('trash', 'Remove this step', () => { Object.assign(s, { step: null, pane: 'mid' }); change([{ table: 'steps', id: step.id, data: null }], 'Removed “' + step.name + '”.'); }), ico('close', 'Close the step', () => page().open({ step: null, pane: 'mid' }))];
    if (!d) return [h('div.head.wrap', null, back, h('h2.sp', null, 'Workout'), h('div.icos', null, stepIcos)), h('p.empty', null, 'No workout day yet. Make the first one, and this step opens it.'), h('div.add', null, h('button.rn-btn', { f: 'first', onclick: newDay }, icon('plus', 16), 'Make a day'))];
    const list = listOf(d), key = s.short ? 'shortMinutes' : 'minutes', own = d[key] || null, gone = B.all('exercises').filter(x => x.removed).map(x => x.id);
    const sum = Math.round(R.addsUp(R.dayList(d, where(d) === 'home' ? 'home' : null, s.short, gone), B.all('exercises'), pref('liftzSetSeconds')) / 60), i = line.findIndex(x => x.id === d.id), lined = !d.when || d.when === 'line';
    const seg = (label, a, b, on, set) => h('div.choices', { role: 'group', 'aria-label': label }, [[a, false], [b, true]].map(([t, v]) => h('button.rn-btn', { 'aria-pressed': String(on === v), f: label + t, onclick: () => set(v) }, t)));
    return [
      h('div.head.wrap', null, back, field('Day name', d.name, v => v.trim() && saveDay(d.id, { name: v.trim() }), { cls: 'title', f: 'day.name', max: 60 }),
        h('div.icos', null, step ? stepIcos : [undoButton(), ico('copy', 'Copy this day', () => copyDay(d.id)), ico('trash', 'Remove this day', () => { Object.assign(s, { view: 'routine', day: null, pane: 'list' }); saveDay(d.id, { removed: true }, 'Removed the day “' + d.name + '”. What you did on it stays.'); })])),
      h('div.top', null,
        step && h('div.f', null, h('span.s', null, 'This step opens'), value('This step opens', which === 'next' ? 'The next day in line' : d.name, [{ label: 'The next day in line', on: which === 'next', go: () => opens('next') }, 'Always the same day', ...line.map(x => ({ label: x.name, on: which === x.id, go: () => opens(x.id) }))])),
        seg('Version', 'Full', 'Short', s.short, v => { s.short = v; P.draw(); }),
        d.home && seg('Place', 'Gym', 'Home', s.home, v => { s.home = v; P.draw(); }),
        h('div.f', null, h('span.s', null, 'Lasts'), field('Length in minutes', own, v => { const n = v.trim() === '' ? null : number(v, 1, 300, 1); if (v.trim() === '') { const { [key]: _, ...rest } = B.get('workout_days', d.id); change([dayRow(rest)]); } else if (n) saveDay(d.id, { [key]: n }); }, { f: 'day.min', mode: 'numeric', cls: 'big-in.narrow', placeholder: step ? P.mins(step.seconds) : '–' }), h('span.s', null, 'min')),
        h('div.f', null, h('span.s', null, 'Comes up'), value('Comes up', whenText(d), () => [...WHEN.map(([id, label]) => ({ label, on: id === (d.when || 'line'), go: () => saveDay(d.id, { when: id }) })),
          ...(lined ? ['Its place in line', i > 0 && { icon: 'arrowu', label: 'Earlier', go: () => moveDay(d.id, -1) }, i < line.length - 1 && { icon: 'arrowd', label: 'Later', go: () => moveDay(d.id, 1) }].filter(Boolean) : [])])),
        h('div.f', null, h('span.s', null, 'At home'), value('At home', d.home ? 'Its own exercises' : 'The same', [{ label: 'The same', on: !d.home, go: () => { const { home, ...rest } = B.get('workout_days', d.id); s.home = false; if (home) change([dayRow(rest)], 'Home has the same exercises again.'); } }, { label: 'Its own exercises', on: !!d.home, go: () => { s.home = true; if (!d.home) saveDay(d.id, { home: R.list(d.exercises) }); else P.draw(); } }])),
        list.length > 0 && h('div.f.sums', null, h('span.s', null, 'Sets and rests add up to ' + sum + ' min'), sum > 0 && sum <= 300 && sum !== own && h('button.rn-btn.quiet.leaf', { f: 'day.use', onclick: () => saveDay(d.id, { [key]: sum }) }, 'Use ' + sum))),
      step && which === 'next' && line.length > 1 && h('p.s.now', null, d.name + ' is next in line. What you change here changes the day itself.'),
      list.map((e, n) => exercisePlate(d, e, n, list)),
      h('div.add', null, h('button.rn-btn', { 'aria-haspopup': 'menu', f: 'addx', disabled: list.length >= 40, onclick: addExercise(d.id) }, icon('plus', 16), 'Add an exercise')),
    ];
  }
  function copyStep(step) {
    const list = page().stepsOf(step.routineId), i = list.findIndex(s => s.id === step.id), c = { ...step, id: B.newId('s') };
    list.splice(i + 1, 0, c);
    S().step = c.id;
    change(list.map((s, order) => ({ table: 'steps', id: s.id, data: { ...s, order } })).slice(i + 1));
  }

  // ---- what a new exercise starts with ----
  function defaults(undoButton) {
    const set = (key, v) => v !== null && change([{ table: 'prefs', id: key, data: { id: key, value: v, shared: true } }]);
    const num = (label, key, lo, hi, step, sub) => row(label, sub, field(label, String(pref(key)), v => set(key, number(v, lo, hi, step)), { mode: 'decimal' }));
    const time = (label, key, sub) => row(label, sub, field(label, mmss(pref(key)), v => { const n = seconds(v); if (n !== null && n <= 5999) set(key, n); }));
    const one = (label, key, all) => row(label, '', value(label, all.find(a => a[0] === pref(key))[1], all.map(([v, text]) => ({ label: text, on: v === pref(key), go: () => set(key, v) }))));
    return [
      h('div.head.wrap', null, h('button.rn-btn.quiet.back', { onclick: () => page().open({ pane: 'list' }) }, icon('chevl', 16), 'Back'), h('h2.sp.big-h', null, 'Liftz defaults'), h('div.icos', null, undoButton())),
      h('p.s.now', null, 'What a new exercise starts with. Changing these never changes a day you already set up.'),
      h('div.stack.narrow-stack', null, num('Sets', 'liftzSets', 1, 99, 1), num('Reps', 'liftzReps', 1, 999, 1), num('One press of + adds', 'liftzStep', 0.5, 100, 0.5, 'lb'),
        time('Rest after a set', 'liftzRest'), time('Rest after a warm-up set', 'liftzWarmupRest'), time('Break before the next exercise', 'liftzMove'), time('One set takes', 'liftzSetSeconds', 'Only for the sum beside the length'),
        one('A break starts', 'liftzBreakStarts', [['auto', 'By itself'], ['press', 'When I press']]), one('A break ends with', 'liftzBreakEnds', [['buzz', 'A buzz'], ['sound', 'A sound'], ['both', 'Both'], ['none', 'Nothing']])),
    ];
  }

  window.RoutineLiftz = { day, defaults, newDay, whenText };
})();
