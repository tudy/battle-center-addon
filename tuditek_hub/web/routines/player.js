// The routine player (Runway): the start sheet, the run with its step countdown, and the done screen.
// The hub owns the fit rule (POST /v1/routines/{id}/plan) and the actions (POST /v1/actions). This page writes the
// run and step rows through POST /v1/changes. The countdown rules are copied from contract/routines/README.md (rules 2,
// 3, 4 and 7) so the page can tick each second; contract/routines/cases.json proves the copy (tests/web/routines-player.spec.js).
// Text is set with textContent only, so a name can never inject markup.
(function () {
  const KEY = 'hubKey';
  const DEVICE = 'web';
  const PHONE_ONLY = new Set(['timer.start', 'routine.start']); // the device plays these; the web view does not
  const $el = (tag, cls, text) => {
    const n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text !== undefined && text !== null) n.textContent = text;
    return n;
  };
  const btn = (label, onClick, cls) => {
    const b = $el('button', 'rn-btn' + (cls ? ' ' + cls : ''), label);
    b.type = 'button';
    b.addEventListener('click', onClick);
    return b;
  };
  const newId = prefix => prefix + '-' + Date.now().toString(36) + Math.random().toString(36).slice(2, 7);
  const pad = n => String(n).padStart(2, '0');
  const secs = ms => Math.trunc(ms / 1000);
  const mmss = s => Math.floor(Math.abs(Math.trunc(s)) / 60) + ':' + pad(Math.abs(Math.trunc(s)) % 60);
  const clock = ms => { const d = new Date(ms); return pad(d.getHours()) + ':' + pad(d.getMinutes()); };
  const localDate = ms => { const d = new Date(ms); return d.getFullYear() + '-' + pad(d.getMonth() + 1) + '-' + pad(d.getDate()); };
  const sumBy = (xs, f) => xs.reduce((a, x) => a + f(x), 0);

  // Contract rules 2 and 3. Inputs are the contract's own field names; seconds are whole numbers.
  const active = c => secs(c.now - c.stepStartedAt) - c.pausedSeconds - (c.pausedAt != null ? secs(c.now - c.pausedAt) : 0);
  const rules = {
    remaining: c => c.planned + c.extra - active(c),
    slack: c => secs(c.leaveByAt - c.now) - Math.max(c.remainingSeconds, 0) - c.restSeconds,
    eta: c => c.now + (Math.max(c.remainingSeconds, 0) + c.restSeconds) * 1000,
    // Rule 7: the run's order, steps in laterIds last.
    order: (steps, laterIds) => {
      const later = [...new Set(laterIds || [])].map(id => steps.find(s => s.id === id)).filter(Boolean);
      return steps.filter(s => !later.includes(s)).concat(later);
    },
    // Rule 4, one event on a run row: {kept, run, closed}. kept is in the run's order; closed is the step_run, or null.
    play: (kept, run, type, at) => {
      const next = Object.assign({}, run);
      const i = kept.findIndex(k => k.id === run.currentStepId);
      const cur = kept[i];
      const begin = id => Object.assign(next, { currentStepId: id, stepStartedAt: at, extraSeconds: 0, pausedSeconds: 0, pausedAt: null });
      let closed = null;
      if (type === 'start') begin(kept[0].id);
      else if (!cur) return { kept, run, closed };
      else if (type === 'add') next.extraSeconds += 120;
      else if (type === 'pause') next.pausedAt = at;
      else if (type === 'resume') { next.pausedSeconds += secs(at - run.pausedAt); next.pausedAt = null; }
      else if (type === 'later') {
        if (i === kept.length - 1) return { kept, run, closed };
        next.laterIds = (run.laterIds || []).filter(id => id !== cur.id).concat(cur.id);
        begin(kept[i + 1].id);
        kept = rules.order(kept, [cur.id]);
      } else {
        closed = { id: run.id + ':' + cur.id, runId: run.id, stepId: cur.id, plannedSeconds: cur.planned, extraSeconds: run.extraSeconds,
          actualSeconds: active(Object.assign({ now: at }, run)), skipped: type === 'skip', at };
        if (kept[i + 1]) begin(kept[i + 1].id);
        else Object.assign(next, { finishedAt: at, currentStepId: null, extraSeconds: 0, pausedSeconds: 0, pausedAt: null });
      }
      return { kept, run: next, closed };
    },
  };

  async function api(path, opts) {
    const headers = { Authorization: 'Bearer ' + (localStorage.getItem(KEY) || ''), 'Content-Type': 'application/json' };
    const res = await fetch(path, Object.assign({ headers }, opts || {}));
    if (!res.ok) throw new Error('HTTP ' + res.status);
    return res.json();
  }
  const plan = (routineId, body) => api('/v1/routines/' + routineId + '/plan', { method: 'POST', body: JSON.stringify(body) });

  // ---- saving: rows wait in a queue until the hub answers, so a dropped connection loses nothing ----
  let queue = [];
  let session = null; // the open run: {routine, byId, kept, i, run, panel, refs, timer, fired, chipKey}

  function runChange(run) {
    return { table: 'runs', id: run.id, updatedAt: Date.now(), deviceId: DEVICE, deleted: false, data: Object.assign({}, run) };
  }

  async function save(changes) {
    for (const c of changes) {
      if (c.table === 'runs') queue = queue.filter(q => !(q.table === 'runs' && q.id === c.id));
      queue.push(c);
    }
    if (!queue.length) return true;
    const batch = queue;
    queue = [];
    try {
      await api('/v1/changes', { method: 'POST', body: JSON.stringify({ changes: batch }) });
      return true;
    } catch (err) {
      queue = batch.concat(queue);
      say('Not saved yet: the hub did not answer. It is sent again with the next step.');
      return false;
    }
  }

  function say(text) {
    if (!session || !session.refs.notice) return;
    session.refs.notice.textContent = text;
    session.refs.notice.hidden = !text;
  }

  // ---- step actions: the hub runs them; the web view shows which fired ----

  function actionLabel(a) {
    const args = a.args || {};
    switch (a.kind) {
      case 'ha.service': return (args.entityId || []).join(', ') + ' ' + (args.service || '');
      case 'mode.set': return 'Mode: ' + args.mode;
      case 'notify': return args.text || 'Notify';
      case 'task.complete': return 'Tick habit';
      case 'timer.start': return 'Timer ' + (args.minutes || '') + ' min';
      case 'routine.start': return 'Start another routine';
      default: return a.kind;
    }
  }

  function fire(step, phase, skipped) {
    (step.actions || []).forEach((a, k) => {
      if (a.phase !== phase || (skipped && a.kind === 'task.complete')) return;
      const run = session.run;
      const key = run.id + ':' + step.id + ':' + phase + ':' + k;
      if (PHONE_ONLY.has(a.kind)) return;
      const args = a.kind === 'task.complete' ? Object.assign({}, a.args, { id: run.id + ':' + step.id + ':task' }) : (a.args || {});
      api('/v1/actions', { method: 'POST', body: JSON.stringify({ key, kind: a.kind, args, issuedAt: Date.now(), device: '' }) })
        .then(res => {
          if (res.status === 'done' || res.status === 'duplicate') session.fired.add(key);
          renderChips();
        })
        .catch(() => {});
    });
  }

  const playStep = (s, p) => ({ id: s.id, planned: p.seconds, name: s.name, emoji: s.emoji, optional: !!s.optional, auto: !!s.auto, actions: s.actions || [] });

  // ---- the start sheet ----

  function open(entry) {
    const root = $el('div', 'pl');
    root.setAttribute('role', 'dialog');
    root.setAttribute('aria-modal', 'true');
    root.setAttribute('aria-label', 'Routine player');
    const panel = $el('div', 'pl-panel');
    root.append(panel);
    document.body.append(root);
    const close = () => {
      if (session && session.timer) clearInterval(session.timer);
      session = null;
      root.remove();
      document.removeEventListener('keydown', onKey);
    };
    const onKey = e => { if (e.key === 'Escape') close(); };
    document.addEventListener('keydown', onKey);
    session = { routine: entry.routine, byId: {}, kept: [], i: 0, run: null, panel, refs: {}, timer: null, fired: new Set(), chipKey: '', close };
    for (const s of entry.steps || []) session.byId[s.id] = s;
    return root;
  }

  function sheetFrame(title, close) {
    const panel = session.panel;
    panel.replaceChildren();
    const top = $el('div', 'pl-top');
    top.append($el('h2', 'rn-title', title), btn('Close', close));
    const notice = $el('p', 'notice', '');
    notice.setAttribute('role', 'alert');
    notice.hidden = true;
    session.refs.notice = notice;
    panel.append(top, notice);
    return panel;
  }

  function startFlow(entry) {
    const close = session.close;
    if (!(entry.steps || []).length) {
      const panel = sheetFrame(entry.routine.name, close);
      panel.append($el('p', 'empty', 'This routine has no steps yet. Add steps with Edit first.'));
      return;
    }
    const total = sumBy(entry.steps, s => s.seconds);
    const fullMinutes = Math.max(1, Math.ceil(total / 60));
    const st = { mode: 'now', minutes: fullMinutes, leaveMs: null, seq: 0, result: null };
    const panel = sheetFrame('Start ' + entry.routine.name, close);
    const body = $el('div', 'pl-sheet');
    const modes = $el('div', 'pl-modes choices');
    modes.setAttribute('role', 'group');
    modes.setAttribute('aria-label', 'How much time you have');
    const modeBtns = {};
    for (const [key, label] of [['now', 'Start now'], ['minutes', 'I have X minutes'], ['leave', 'Leave by']]) {
      const b = btn(label, () => setMode(key));
      b.setAttribute('aria-pressed', 'false');
      modeBtns[key] = b;
      modes.append(b);
    }
    const control = $el('div', 'pl-control');
    const status = $el('p', 'pl-status', 'Checking the plan…');
    status.setAttribute('aria-live', 'polite');
    const list = $el('ol', 'pl-plan');
    const summary = $el('p', 'pl-summary');
    const startBtn = btn('Start', startRun, 'primary');
    startBtn.disabled = true;
    const bottom = $el('div', 'pl-bottom');
    bottom.append(btn('Back', close), startBtn);
    body.append(modes, control, status, list, summary, bottom);
    panel.append(body);

    function setMode(key) {
      const was = modeBtns[st.mode].getBoundingClientRect();
      st.mode = key;
      if (key === 'leave' && st.leaveMs == null) st.leaveMs = Date.now() + total * 1000;
      drawControl();
      if (window.ttSlide) window.ttSlide(was, modeBtns[key]); // nav.js
      refresh();
    }

    function drawControl() {
      for (const k of Object.keys(modeBtns)) modeBtns[k].setAttribute('aria-pressed', String(k === st.mode));
      control.replaceChildren();
      if (st.mode === 'minutes') {
        const label = $el('label', 'pl-field');
        const val = $el('span', 'pl-big-small', 'I have ' + st.minutes + ' minutes');
        const range = $el('input', 'rn-range');
        range.type = 'range';
        range.min = '1';
        range.max = String(fullMinutes);
        range.value = String(st.minutes);
        range.setAttribute('aria-label', 'Minutes available');
        range.addEventListener('input', () => { st.minutes = Number(range.value); val.textContent = 'I have ' + st.minutes + ' minutes'; refresh(); });
        label.append(val, range);
        control.append(label);
      } else if (st.mode === 'leave') {
        const label = $el('label', 'pl-field');
        label.append($el('span', null, 'Leave by'));
        const time = $el('input', 'rn-field');
        time.type = 'time';
        time.setAttribute('aria-label', 'Leave by');
        time.value = clock(st.leaveMs);
        time.addEventListener('change', () => {
          const [h, m] = time.value.split(':').map(Number);
          if (Number.isNaN(h)) return;
          const d = new Date();
          d.setHours(h, m, 0, 0);
          if (d.getTime() <= Date.now()) d.setDate(d.getDate() + 1);
          st.leaveMs = d.getTime();
          refresh();
        });
        label.append(time);
        control.append(label);
      }
    }

    async function refresh() {
      const seq = ++st.seq;
      startBtn.disabled = true;
      status.textContent = 'Checking the plan…';
      let res;
      try {
        if (st.mode === 'leave') res = await plan(entry.routine.id, { leaveByAt: st.leaveMs, now: Date.now() });
        else res = await plan(entry.routine.id, { availableSeconds: st.mode === 'minutes' ? st.minutes * 60 : total });
      } catch (err) {
        if (seq !== st.seq) return;
        status.textContent = 'The hub did not answer the plan. Check the hub is running, then try again.';
        list.replaceChildren();
        summary.textContent = '';
        const retry = btn('Try again', refresh);
        status.append(' ', retry);
        return;
      }
      if (seq !== st.seq) return;
      st.result = res;
      const names = {};
      for (const s of entry.steps) names[s.id] = s;
      list.replaceChildren();
      for (const p of res.steps) {
        const s = names[p.id];
        const cls = p.dropped ? 'drop' : p.seconds < s.seconds ? 'trim' : '';
        const li = $el('li', 'pl-plan-row ' + cls);
        li.append($el('span', null, s.emoji + ' ' + s.name + (s.optional ? ' (optional)' : '')), $el('span', 'mono', p.dropped ? 'dropped' : mmss(p.seconds)));
        list.append(li);
      }
      const kept = res.steps.filter(p => !p.dropped);
      status.textContent = '';
      if (st.mode === 'leave' && st.leaveMs <= Date.now()) {
        summary.textContent = 'That time has passed.';
        return;
      }
      summary.textContent = res.shortSeconds > 0
        ? 'You start ' + mmss(res.shortSeconds) + ' behind: still over at every step’s minimum.'
        : 'Fits in ' + mmss(sumBy(kept, p => p.seconds)) + '.';
      startBtn.disabled = false;
    }

    async function startRun() {
      const res = st.result;
      if (!res) return;
      const now = Date.now();
      const avail = st.mode === 'leave' ? secs(st.leaveMs - now) : st.mode === 'minutes' ? st.minutes * 60 : total;
      const kept = res.steps.filter(p => !p.dropped).map(p => {
        const s = session.byId[p.id];
        return playStep(s, p);
      });
      if (!kept.length) { say('Nothing fits in that time. Give more minutes.'); return; }
      const run = {
        id: newId('run'), routineId: entry.routine.id, date: localDate(now), startedAt: now, finishedAt: null,
        abandoned: false, availableSeconds: avail, leaveByAt: st.mode === 'leave' ? st.leaveMs : null, device: DEVICE,
        currentStepId: kept[0].id, stepStartedAt: now, pausedAt: null, pausedSeconds: 0, extraSeconds: 0,
      };
      session.kept = kept;
      session.run = run;
      session.i = 0;
      save([runChange(run)]);
      fire(kept[0], 'start');
      showRun();
    }

    drawControl();
    refresh();
  }

  // ---- the run ----

  function buildRun() {
    const panel = session.panel;
    panel.replaceChildren();
    const refs = session.refs;
    const top = $el('div', 'pl-top');
    refs.title = $el('span', 'pl-name', session.routine.name);
    refs.pos = $el('span', 'mono');
    refs.pause = btn('Pause', togglePause);
    top.append(refs.title, refs.pos, refs.pause, btn('Close', () => session.close()));
    refs.times = $el('p', 'pl-times mono');
    refs.step = $el('h2', 'pl-step');
    refs.big = $el('div', 'pl-big mono');
    refs.track = $el('div', 'pl-track');
    refs.bar = $el('i');
    refs.track.append(refs.bar);
    refs.slack = $el('p', 'pl-slack');
    refs.chips = $el('div', 'chips');
    refs.list = $el('ol', 'pl-list');
    refs.done = btn('Done', () => closeStep(false), 'primary');
    refs.skip = btn('Skip', () => closeStep(true));
    refs.add = btn('+2 min', addTime);
    refs.notice = $el('p', 'notice', '');
    refs.notice.setAttribute('role', 'alert');
    refs.notice.hidden = true;
    const main = $el('div', 'pl-main');
    main.append(refs.times, refs.step, refs.big, refs.track, refs.slack, refs.chips);
    const side = $el('div', 'pl-side');
    side.append(refs.list);
    const body = $el('div', 'pl-body');
    body.append(main, side);
    const bottom = $el('div', 'pl-bottom');
    bottom.append(refs.add, refs.skip, refs.done);
    panel.append(top, refs.notice, body, bottom);
    session.chipKey = '';
  }

  function showRun() {
    buildRun();
    renderRun();
    session.timer = setInterval(renderRun, 1000);
  }

  function nowCurrent() {
    const s = session;
    const cur = s.kept[s.i];
    const run = s.run;
    const now = Date.now();
    const rem = rules.remaining({ planned: cur.planned, extra: run.extraSeconds, stepStartedAt: run.stepStartedAt, pausedSeconds: run.pausedSeconds, pausedAt: run.pausedAt, now });
    const rest = sumBy(s.kept.slice(s.i + 1), k => k.planned);
    return { cur, run, now, rem, rest };
  }

  function renderRun() {
    const s = session;
    if (!s || !s.run || s.i >= s.kept.length) return;
    const { cur, run, now, rem, rest } = nowCurrent();
    // Rule 2: an auto step moves on at zero, only on the device that plays the run.
    if (cur.auto && rem <= 0 && run.pausedAt == null && run.device === DEVICE) { closeStep(false); return; }
    const refs = s.refs;
    const over = rem < 0;
    refs.pos.textContent = (s.i + 1) + '/' + s.kept.length;
    refs.pause.textContent = run.pausedAt != null ? 'Resume' : 'Pause';
    refs.step.textContent = cur.emoji + ' ' + cur.name;
    refs.big.textContent = over ? '+' + mmss(rem) : mmss(rem);
    refs.big.classList.toggle('over', over);
    refs.bar.style.width = Math.max(0, Math.min(100, 100 - rem / (cur.planned + run.extraSeconds) * 100)) + '%';
    const eta = rules.eta({ now, remainingSeconds: rem, restSeconds: rest });
    refs.times.textContent = 'Started ' + clock(run.startedAt) + ' · ETA ' + clock(eta) + (run.leaveByAt ? ' · Leave ' + clock(run.leaveByAt) : '');
    if (run.leaveByAt) {
      const sl = rules.slack({ leaveByAt: run.leaveByAt, now, remainingSeconds: rem, restSeconds: rest });
      refs.slack.textContent = sl >= 0
        ? 'You are +' + mmss(sl) + ' ahead of leave-by'
        : 'You are -' + mmss(sl) + ' behind leave-by: optional steps will drop';
      refs.slack.className = 'pl-slack ' + (sl >= 0 ? 'ahead' : 'behind');
      refs.slack.hidden = false;
    } else {
      refs.slack.hidden = true;
    }
    refs.list.replaceChildren();
    s.kept.slice(Math.max(0, s.i - 1), s.i + 4).forEach((k, j) => {
      const idx = Math.max(0, s.i - 1) + j;
      const li = $el('li', idx < s.i ? 'gone' : idx === s.i ? 'now' : '');
      li.append($el('span', null, k.emoji + ' ' + k.name + (k.optional ? ' (optional)' : '')), $el('span', 'mono', mmss(k.planned)));
      refs.list.append(li);
    });
    renderChips();
  }

  function renderChips() {
    const s = session;
    if (!s || !s.run || s.i >= s.kept.length) return;
    const cur = s.kept[s.i];
    const key = s.i + ':' + s.fired.size;
    if (key === s.chipKey) return;
    s.chipKey = key;
    s.refs.chips.replaceChildren();
    if (!(cur.actions || []).length) {
      s.refs.chips.append($el('span', 'rn-chip', 'No house actions'));
      return;
    }
    cur.actions.forEach((a, k) => {
      const phone = PHONE_ONLY.has(a.kind);
      const fired = s.fired.has(s.run.id + ':' + cur.id + ':' + a.phase + ':' + k);
      const label = (a.phase === 'start' ? '▶ ' : '■ ') + actionLabel(a) + (phone ? ' (on the phone)' : '');
      s.refs.chips.append($el('span', 'rn-chip' + (fired ? ' on' : ''), label));
    });
  }

  // Applies one event to the open run and returns the step_run it closed, or null.
  function press(type, at) {
    const s = session;
    const res = rules.play(s.kept, s.run, type, at);
    s.kept = res.kept;
    s.run = res.run;
    return res.closed;
  }

  async function togglePause() {
    const s = session;
    press(s.run.pausedAt == null ? 'pause' : 'resume', Date.now());
    await save([runChange(s.run)]);
    renderRun();
  }

  async function addTime() {
    const s = session;
    press('add', Date.now());
    await save([runChange(s.run)]);
    renderRun();
  }

  async function closeStep(skipped) {
    const s = session;
    const { cur, now } = nowCurrent();
    const closed = press(skipped ? 'skip' : 'done', now);
    const run = s.run;
    const changes = [{ table: 'step_runs', id: closed.id, updatedAt: now, deviceId: DEVICE, deleted: false, data: closed }];
    fire(cur, 'end', skipped);
    s.i++;
    const finished = s.i >= s.kept.length;
    if (!finished) fire(s.kept[s.i], 'start');
    changes.push(runChange(run));
    if (finished && s.routine.taskId) {
      changes.push({ table: 'completions', id: run.id + ':' + s.routine.id, updatedAt: now, deviceId: DEVICE, deleted: false,
        data: { taskId: s.routine.taskId, at: now } });
    }
    await save(changes);
    if (finished) showDone(now);
    else renderRun();
  }

  function showDone(at) {
    const s = session;
    clearInterval(s.timer);
    s.timer = null;
    s.panel.replaceChildren();
    const top = $el('div', 'pl-top');
    top.append($el('h2', 'rn-title', 'Out the door.'), btn('Close', () => s.close()));
    const text = 'Finished at ' + clock(at) + '.' + (s.routine.taskId ? ' Habit ticked.' : '');
    s.panel.append(top, $el('p', 'pl-status', text));
  }

  function resumeOrStart(entry, current) {
    // An unfinished run of this routine, started in the last 6 hours, carries on instead of starting a second one.
    const run = current;
    plan(entry.routine.id, run.availableSeconds != null ? { availableSeconds: run.availableSeconds, runId: run.id } : { leaveByAt: run.leaveByAt, now: run.startedAt, runId: run.id })
      .then(res => {
        const kept = res.steps.filter(p => !p.dropped).map(p => {
          const s = session.byId[p.id];
          return playStep(s, p);
        });
        session.kept = rules.order(kept, run.laterIds);
        session.run = Object.assign({}, run);
        if (!session.kept.some(k => k.id === run.currentStepId)) session.run.currentStepId = session.kept[0].id; // its step was deleted
        session.i = Math.max(0, session.kept.findIndex(k => k.id === run.currentStepId));
        showRun();
      })
      .catch(() => showError(entry));
  }

  function showError(entry) {
    const panel = sheetFrame('Start ' + entry.routine.name, session.close);
    panel.append($el('p', 'pl-status', 'The hub did not answer. Check the hub is running, then try again.'), btn('Try again', () => start(entry)));
  }

  function start(given) {
    // A Workout step lasts as long as its day does today (contract/workouts rule 13).
    const entry = { ...given, steps: (given.steps || []).map(s => ({ ...s, seconds: given.lengths?.[s.id] ?? s.seconds })) };
    open(entry);
    const frame = sheetFrame('Start ' + entry.routine.name, session.close);
    frame.append($el('p', 'pl-status', 'Loading…'));
    api('/v1/routines/current')
      .then(current => {
        if (current && current.routineId === entry.routine.id) resumeOrStart(entry, current);
        else startFlow(entry);
      })
      .catch(() => showError(entry));
  }

  window.RoutinePlayer = { start, rules };
})();
