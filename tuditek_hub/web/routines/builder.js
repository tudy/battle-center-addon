// The Routines page: the list, the builder and a 6 s undo for delete. Reads GET /v1/routines and GET /v1/tasks;
// saves whole rows through POST /v1/changes. The rules (fit, eta, ...) live in the hub; this page only edits rows.
// Text is set with textContent only, so a name can never inject markup.
(function () {
  const KEY = 'hubKey';
  const UNDO_MS = 6000;
  const DAYS = ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun']; // ISO weekdays: Monday = 1
  const STATE_TEXT = {
    loading: 'Loading routines…',
    error: 'The hub is not reachable. Check the hub is running, then try again.',
    badKey: 'The hub did not accept this key.',
  };
  const $ = id => document.getElementById(id);
  const el = (tag, cls, text) => {
    const n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text !== undefined && text !== null) n.textContent = text;
    return n;
  };
  const button = (label, onClick, cls) => {
    const b = el('button', 'rn-btn' + (cls ? ' ' + cls : ''), label);
    b.type = 'button';
    b.addEventListener('click', onClick);
    return b;
  };
  const newId = prefix => prefix + '-' + Date.now().toString(36) + Math.random().toString(36).slice(2, 7);
  const deviceId = 'web';

  let routines = []; // [{routine, steps, schedules, lastRun}] from GET /v1/routines
  let tasks = [];    // [{id, title}] from GET /v1/tasks
  let draft = null;  // the routine open in the builder
  let pending = null; // a delete inside its undo window: {entry, timer}
  let catalog = { ok: true, entities: [] }; // GET /v1/actions/catalog; ok false when the hub did not answer

  async function api(path, opts) {
    const headers = { Authorization: 'Bearer ' + (localStorage.getItem(KEY) || ''), 'Content-Type': 'application/json' };
    const res = await fetch(path, Object.assign({ headers }, opts || {}));
    if (res.status === 401) throw Object.assign(new Error('unauthorized'), { kind: 'badKey' });
    if (!res.ok) throw new Error('HTTP ' + res.status);
    return res.json();
  }

  function show(view, kind) {
    $('status').hidden = view !== 'status';
    $('list-view').hidden = view !== 'list';
    $('editor').hidden = view !== 'editor';
    if (view !== 'status') return;
    $('status-text').textContent = STATE_TEXT[kind];
    $('key-form').hidden = kind !== 'badKey';
    $('retry').hidden = kind !== 'error';
  }

  // ---- the list ----

  const totalSeconds = steps => steps.reduce((sum, s) => sum + (s.seconds || 0), 0); // NaN while a field is empty counts as 0
  const minutes = seconds => Math.round(seconds / 60) + ' min';
  const dayName = d => DAYS[d - 1] || '?';

  function scheduleText(schedules) {
    const s = (schedules || [])[0];
    if (!s) return 'No schedule';
    const d = (s.days || []).slice().sort().join('');
    const days = d === '12345' ? 'Weekdays' : d === '1234567' ? 'Every day' : d === '67' ? 'Weekends' : d.length === 1 ? ['Mondays', 'Tuesdays', 'Wednesdays', 'Thursdays', 'Fridays', 'Saturdays', 'Sundays'][d - 1] : (s.days || []).map(dayName).join(' ') || 'no days';
    return days + ' ' + s.time + (s.alarm ? ' · alarm' : '');
  }

  function lastText(run) {
    if (!run) return 'Never run';
    const when = new Date(run.finishedAt || run.startedAt);
    const ago = Math.round((new Date().setHours(0, 0, 0, 0) - new Date(when).setHours(0, 0, 0, 0)) / 864e5);
    if (ago === 0) return 'Last run today';
    if (ago === 1) return 'Last run yesterday';
    if (ago > 1 && ago < 7) return 'Last run ' + ago + ' days ago';
    return 'Last run ' + when.toLocaleDateString(undefined, { day: 'numeric', month: 'short' });
  }

  function renderList() {
    const rows = routines.filter(e => !pending || pending.entry.routine.id !== e.routine.id);
    $('empty').hidden = rows.length > 0;
    const list = $('routines');
    list.replaceChildren();
    for (const e of rows) {
      const name = e.routine.name;
      const li = el('li', 'row');
      const play = el('button', 'rn-btn play');
      play.type = 'button';
      play.setAttribute('aria-label', 'Start'); // the row's heading says which routine
      play.innerHTML = '<svg width="16" height="16" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><path d="M7 4l13 8-13 8z"/></svg>';
      play.addEventListener('click', () => window.RoutinePlayer.start(e)); // RW3: the player (player.js)
      const main = el('div', 'row-main');
      const segs = el('span', 'segs');
      segs.setAttribute('aria-hidden', 'true');
      for (const s of e.steps) { // one bar per step, as long as the step; optional steps are dimmer
        const g = el('span', s.optional ? 'seg opt' : 'seg');
        g.style.width = Math.min(120, Math.max(8, Math.round((s.seconds || 0) / 30))) + 'px';
        segs.append(g);
      }
      const leave = e.routine.leaveBy ? ' · leave by ' + e.routine.leaveBy : '';
      main.append(el('h2', 'name', name), el('p', 'meta', scheduleText(e.schedules) + leave + ' · ' + lastText(e.lastRun)), segs);
      const edit = el('button', 'rn-btn edit', 'Edit');
      edit.type = 'button';
      edit.addEventListener('click', () => openEditor(e));
      const more = el('button', 'rn-btn quiet more', '⋯');
      more.type = 'button';
      more.setAttribute('aria-label', 'More for ' + name);
      more.setAttribute('aria-haspopup', 'menu');
      more.setAttribute('aria-expanded', 'false');
      more.addEventListener('click', ev => { ev.stopPropagation(); openMenu(li, more, e); });
      li.append(play, main, el('span', 'mins', minutes(totalSeconds(e.steps))), edit, more);
      list.append(li);
    }
  }

  // The ⋯ menu of a row (board 4): Schedule…, Duplicate, Delete…. One menu at a time; Esc, a click outside or an item closes it.
  function closeMenu() {
    const m = document.querySelector('.menu');
    if (!m) return;
    const owner = m.parentElement.querySelector('.more');
    m.remove();
    if (owner) owner.setAttribute('aria-expanded', 'false');
  }

  function openMenu(li, more, e) {
    const was = more.getAttribute('aria-expanded') === 'true';
    closeMenu();
    if (was) return;
    more.setAttribute('aria-expanded', 'true');
    const m = el('div', 'menu');
    m.setAttribute('role', 'menu');
    const item = (label, fn, cls) => {
      const b = el('button', 'item' + (cls ? ' ' + cls : ''), label);
      b.type = 'button';
      b.setAttribute('role', 'menuitem');
      b.addEventListener('click', () => { closeMenu(); fn(); });
      m.append(b);
    };
    item('Schedule…', () => { openEditor(e); $('sch-time').focus(); });
    item('Duplicate', () => duplicate(e));
    m.append(el('div', 'sep'));
    item('Delete…', () => remove(e), 'danger');
    li.append(m);
    m.querySelector('.item').focus();
  }
  document.addEventListener('click', closeMenu);

  // Never throws: a catalog that fails only disables the lights picker (its own error state).
  async function loadCatalog() {
    try {
      const c = await api('/v1/actions/catalog');
      catalog = { ok: true, entities: c.entities || [] };
    } catch (err) {
      catalog = { ok: false, entities: [] };
    }
  }

  async function load() {
    show('status', 'loading');
    try {
      const [rs, ts] = await Promise.all([api('/v1/routines'), api('/v1/tasks'), loadCatalog()]);
      routines = rs || [];
      tasks = ts || [];
      renderList();
      show('list');
    } catch (err) {
      show('status', err.kind === 'badKey' ? 'badKey' : 'error');
    }
  }

  // ---- the builder ----

  function openEditor(e) {
    const routine = e ? Object.assign({}, e.routine) : { id: newId('r'), name: '', color: 'accent', mode: 'timed', leaveBy: null, taskId: null, owner: 'tudy', shared: false };
    const schedule = e && (e.schedules || [])[0];
    draft = {
      routine,
      steps: e ? (e.steps || []).map(s => Object.assign({}, s)) : [],
      schedule: schedule ? Object.assign({}, schedule) : null,
      days: schedule ? (schedule.days || []).slice() : [],
      removed: [],
    };
    $('ed-title').textContent = e ? 'Edit routine' : 'New routine';
    $('ed-name').value = routine.name;
    $('sch-time').value = schedule ? schedule.time : '';
    $('sch-alarm').checked = !!(schedule && schedule.alarm);
    $('leave').value = routine.leaveBy || '';
    $('habit').replaceChildren(new Option('No habit', ''));
    for (const t of tasks) $('habit').append(new Option(t.title || t.id, t.id));
    $('habit').value = routine.taskId || '';
    syncDays();
    renderSteps();
    $('form-error').hidden = true;
    show('editor');
    $('ed-name').focus();
  }

  function syncDays() {
    for (const b of $('days').children) {
      b.setAttribute('aria-pressed', String(draft.days.includes(Number(b.dataset.day))));
    }
  }

  function renderSteps() {
    const list = $('steps');
    list.replaceChildren();
    draft.steps.forEach((s, i) => list.append(stepRow(s, i)));
    updateTotal();
  }

  function updateTotal() {
    $('total').textContent = 'Total ' + minutes(totalSeconds(draft.steps));
  }

  function field(label, cls, value, onInput, type) {
    const wrap = el('label', 'field');
    wrap.append(el('span', 'fl', label));
    const input = el('input', cls);
    input.setAttribute('aria-label', label);
    input.type = type || 'text';
    input.value = value === undefined || value === null ? '' : value;
    if (type === 'number') { input.min = '1'; input.step = '1'; input.inputMode = 'numeric'; }
    input.addEventListener('input', () => onInput(type === 'number' ? parseInt(input.value, 10) : input.value));
    wrap.append(input);
    return wrap;
  }

  function stepRow(s, i) {
    const li = el('li', 'rn-panel step');
    const top = el('div', 'step-top');
    const emoji = field('Emoji', '', s.emoji, v => { s.emoji = v; });
    emoji.querySelector('input').maxLength = 4;
    top.append(emoji, field('Step name', 'sname', s.name, v => { s.name = v; }));

    const nums = el('div', 'step-nums');
    nums.append(
      field('Minutes', 'mins-in', s.seconds / 60, v => { s.seconds = v * 60; updateTotal(); }, 'number'),
      field('Minimum minutes', 'min-in', s.minSeconds / 60, v => { s.minSeconds = v * 60; }, 'number'),
    );

    const opt = el('label', 'check');
    const box = el('input');
    box.type = 'checkbox';
    box.checked = !!s.optional;
    box.addEventListener('change', () => { s.optional = box.checked; });
    opt.append(box, ' Optional');

    const moves = el('div', 'moves');
    const up = button('Up', () => move(i, -1));
    up.disabled = i === 0;
    const down = button('Down', () => move(i, 1));
    down.disabled = i === draft.steps.length - 1;
    moves.append(up, down, button('Remove', () => removeStep(i)));

    const actions = RoutineActions.panel(s, actionContext(i === draft.steps.length - 1));
    li.append(top, nums, field('Note', 'note', s.note, v => { s.note = v; }), opt, actions, moves);
    return li;
  }

  // What the action picker of a step needs from the page (see web/routines/actions.js).
  function actionContext(isLast) {
    return {
      isLast,
      selfId: draft.routine.id,
      tasks,
      routines: routines.map(e => e.routine),
      entities: catalog.entities,
      catalogOk: catalog.ok,
      retryCatalog: async () => { await loadCatalog(); renderSteps(); },
    };
  }

  function move(i, dir) {
    const j = i + dir;
    if (j < 0 || j >= draft.steps.length) return;
    [draft.steps[i], draft.steps[j]] = [draft.steps[j], draft.steps[i]];
    renderSteps();
  }

  function removeStep(i) {
    const [s] = draft.steps.splice(i, 1);
    if (!s.fresh) draft.removed.push(s); // a row that was saved before: delete it on save
    renderSteps();
  }

  function addStep() {
    const s = {
      id: newId('s'), routineId: draft.routine.id, order: draft.steps.length, name: '', emoji: '',
      seconds: 300, minSeconds: 300, optional: false, note: '', actions: [], fresh: true,
    };
    draft.steps.push(s);
    renderSteps();
    const names = document.querySelectorAll('.sname');
    names[names.length - 1].focus();
  }

  function validate() {
    if (!$('ed-name').value.trim()) return { msg: 'Give the routine a name.', focus: 'ed-name' };
    if (!draft.steps.length) return { msg: 'Add at least one step.' };
    const actionBad = RoutineActions.check(draft.steps);
    if (actionBad) return actionBad;
    for (const s of draft.steps) {
      if (!s.name.trim()) return { msg: 'Every step needs a name.' };
      if (!Number.isInteger(s.seconds) || s.seconds < 60) return { msg: 'Minutes must be a whole number, 1 or more.' };
      if (!Number.isInteger(s.minSeconds) || s.minSeconds < 60 || s.minSeconds > s.seconds) {
        return { msg: 'Minimum minutes must be a whole number from 1 up to the step’s minutes.' };
      }
    }
    if ($('sch-time').value && !draft.days.length) return { msg: 'Pick at least one day for the schedule.' };
    return null;
  }

  // The rows one save writes: the routine, its steps, its schedule, and the steps and schedule it dropped.
  function saveChanges(now) {
    const r = draft.routine;
    r.name = $('ed-name').value.trim();
    r.leaveBy = $('leave').value || null;
    r.taskId = $('habit').value || null;
    const change = (table, id, data, deleted) => ({ table, id, updatedAt: now, deviceId: deviceId, deleted: !!deleted, data });
    const changes = [change('routines', r.id, r)];
    draft.steps.forEach((s, order) => {
      const { fresh, ...row } = s;
      changes.push(change('steps', s.id, Object.assign(row, { routineId: r.id, order })));
    });
    for (const s of draft.removed) changes.push(change('steps', s.id, s, true));
    const time = $('sch-time').value;
    if (time) {
      const id = draft.schedule ? draft.schedule.id : newId('sch');
      changes.push(change('schedules', id, { id, routineId: r.id, time, days: draft.days.slice().sort(), alarm: $('sch-alarm').checked }));
    } else if (draft.schedule) {
      changes.push(change('schedules', draft.schedule.id, draft.schedule, true));
    }
    return changes;
  }

  async function save() {
    const bad = validate();
    if (bad) {
      $('form-error').textContent = bad.msg;
      $('form-error').hidden = false;
      if (bad.focus) $(bad.focus).focus();
      return;
    }
    try {
      await api('/v1/changes', { method: 'POST', body: JSON.stringify({ changes: saveChanges(Date.now()) }) });
    } catch (err) {
      $('form-error').textContent = err.kind === 'badKey'
        ? STATE_TEXT.badKey
        : 'Not saved. The hub did not answer. Your changes are still here; press Save again.';
      $('form-error').hidden = false;
      return;
    }
    await load();
  }

  // ---- duplicate, delete and undo ----

  async function duplicate(e) {
    const now = Date.now();
    const routineId = newId('r');
    const changes = [{ table: 'routines', id: routineId, updatedAt: now, deviceId, deleted: false,
      data: Object.assign({}, e.routine, { id: routineId, name: e.routine.name + ' copy' }) }];
    for (const s of e.steps) {
      const id = newId('s');
      changes.push({ table: 'steps', id, updatedAt: now, deviceId, deleted: false, data: Object.assign({}, s, { id, routineId }) });
    }
    for (const sc of e.schedules || []) {
      const id = newId('sch');
      changes.push({ table: 'schedules', id, updatedAt: now, deviceId, deleted: false, data: Object.assign({}, sc, { id, routineId }) });
    }
    try {
      await api('/v1/changes', { method: 'POST', body: JSON.stringify({ changes }) });
      await load();
    } catch (err) {
      notice('Could not duplicate. The hub did not answer.');
    }
  }

  function remove(e) {
    commitPending();
    pending = { entry: e, timer: setTimeout(commitPending, UNDO_MS) };
    $('undo-text').textContent = 'Deleted “' + e.routine.name + '”.';
    $('undo').hidden = false;
    renderList();
  }

  function undo() {
    if (!pending) return;
    clearTimeout(pending.timer);
    pending = null;
    $('undo').hidden = true;
    renderList();
  }

  // The delete happens only when the undo window closes: the rows are deleted on the hub then.
  async function commitPending() {
    if (!pending) return;
    const { entry } = pending;
    clearTimeout(pending.timer);
    pending = null;
    $('undo').hidden = true;
    const now = Date.now();
    const gone = (table, data) => ({ table, id: data.id, updatedAt: now, deviceId, deleted: true, data });
    const changes = [gone('routines', entry.routine)]
      .concat(entry.steps.map(s => gone('steps', s)), (entry.schedules || []).map(s => gone('schedules', s)));
    try {
      await api('/v1/changes', { method: 'POST', body: JSON.stringify({ changes }) });
      await load();
    } catch (err) {
      notice('Could not delete “' + entry.routine.name + '”. It is still on the hub.');
      renderList();
    }
  }

  function notice(text) {
    $('notice').textContent = text;
    $('notice').hidden = false;
  }

  // ---- wiring ----

  function buildDays() {
    DAYS.forEach((name, i) => {
      const b = button(name, () => {
        const day = i + 1;
        draft.days = draft.days.includes(day) ? draft.days.filter(d => d !== day) : draft.days.concat(day);
        syncDays();
      });
      b.dataset.day = String(i + 1);
      $('days').append(b);
    });
  }

  $('new').addEventListener('click', () => openEditor(null));
  $('add-step').addEventListener('click', addStep);
  $('save').addEventListener('click', save);
  $('cancel').addEventListener('click', () => { draft = null; renderList(); show('list'); });
  $('undo-btn').addEventListener('click', undo);
  $('retry').addEventListener('click', load);
  $('key-form').addEventListener('submit', e => {
    e.preventDefault();
    localStorage.setItem(KEY, $('key-input').value.trim());
    $('key-input').value = '';
    load();
  });
  window.addEventListener('keydown', e => {
    if (e.key === 'Escape' && document.querySelector('.menu')) { closeMenu(); return; }
    if (e.key === 'Escape' && !$('editor').hidden) { $('cancel').click(); }
  });

  buildDays();
  load();
})();
