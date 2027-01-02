// The routine player (Runway): the start sheet, the run with its step countdown, and the done screen.
// The hub plays the run (contract/routines, "Presses"): this page sends each press, draws the run the hub answers, and reads it
// again every two seconds, so a press on another device shows here too. What is pressed shows at once: the page has copies of the
// contract's rules 2, 3 and 7 and of press, and contract/routines/cases.json proves them (tests/web/routines-player.spec.js).
// Text is set with textContent only, so a name can never inject markup.
(function () {
  const KEY = 'hubKey';
  const LOOK_MS = 2000;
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
    // One press: what it makes of a run, or null when it changes nothing. steps is the run's order, over its step_runs.
    press: ({ steps, run, over, press: p }) => {
      if (run.finishedAt != null || run.abandoned) return null;
      const answer = (change, stepRun = null, reopened = null) => ({ run: { ...run, ...change }, stepRun, reopened });
      if (p.type === 'stop') return answer({ abandoned: true });
      const cur = steps.findIndex(s => s.id === run.currentStepId), st = steps[cur], open = s => !over.some(o => o.stepId === s.id);
      if (!st) return null;
      const at = Math.max(p.at, run.stepStartedAt, run.pausedAt ?? 0);
      const fresh = s => ({ currentStepId: s.id, stepStartedAt: at, pausedAt: null, pausedSeconds: 0, extraSeconds: 0 });
      const close = (s, skipped, extraSeconds, actualSeconds) => ({ stepId: s.id, plannedSeconds: s.seconds, extraSeconds, actualSeconds, skipped, at });
      if (p.stepId !== st.id) {
        const ahead = steps.slice(cur + 1).find(s => s.id === p.stepId && open(s));
        return p.type === 'skip' && ahead ? answer({}, close(ahead, true, 0, ahead.seconds)) : null;
      }
      const spent = active({ ...run, now: at }), rest = steps.slice(cur + 1).filter(open);
      switch (p.type) {
        case 'add': return answer({ extraSeconds: run.extraSeconds + 120 });
        case 'less': return answer({ extraSeconds: Math.min(run.extraSeconds, Math.max(st.seconds + run.extraSeconds - 120, spent, 15) - st.seconds) });
        case 'pause': return run.pausedAt == null ? answer({ pausedAt: at }) : null;
        case 'resume': return run.pausedAt == null ? null : answer({ pausedAt: null, pausedSeconds: run.pausedSeconds + secs(at - run.pausedAt) });
        case 'later': {
          const to = p.to ? rest.findIndex(s => s.id === p.to) : 0;
          if (!rest[to]) return null;
          const off = [st, ...rest.slice(0, to)].map(s => s.id);
          return answer({ ...fresh(rest[to]), laterIds: [...(run.laterIds ?? []).filter(id => !off.includes(id)), ...off] });
        }
        case 'back': {
          const before = steps[cur - 1], was = before && over.find(o => o.stepId === before.id);
          if (!before) return null;
          return answer({ ...fresh(before), ...(was && !was.skipped ? { stepStartedAt: at - was.actualSeconds * 1000, extraSeconds: was.extraSeconds } : {}) }, null, was ? before.id : null);
        }
        case 'done': case 'skip':
          return answer(rest.length ? fresh(rest[0]) : { ...fresh({ id: null }), stepStartedAt: run.stepStartedAt, finishedAt: at }, close(st, p.type === 'skip', run.extraSeconds, spent));
        default: return null; // "again" is the hub's alone
      }
    },
  };

  async function api(path, opts) {
    const headers = { Authorization: 'Bearer ' + (localStorage.getItem(KEY) || ''), 'Content-Type': 'application/json' };
    const res = await fetch(path, Object.assign({ headers }, opts || {}));
    if (!res.ok) throw Object.assign(new Error('HTTP ' + res.status), { status: res.status });
    return res.json();
  }
  const post = (path, body) => api(path, { method: 'POST', body: JSON.stringify(body) });
  const plan = (routineId, body) => post('/v1/routines/' + routineId + '/plan', body);

  // ---- the run: what the hub last said of it, and the presses it has not answered yet ----
  let session = null; // the open dialog: {panel, refs, run (it shows the run, not a start sheet), shown, close}
  let live = null; // {view, queue, sent}: the run that is followed, open or only in the bar on the page
  let sending = false;

  // The run as it is once the hub has taken every press.
  function shown() {
    return live.queue.reduce((view, p) => {
      const over = view.steps.filter(s => s.over).map(s => ({ stepId: s.id, skipped: s.over === 'skipped', actualSeconds: s.spent || 0, extraSeconds: s.extra || 0 }));
      const res = rules.press({ steps: view.steps, run: view.run, over, press: p });
      if (!res) return view;
      const c = res.stepRun;
      const steps = view.steps.map(s => (c && s.id === c.stepId ? { ...s, over: c.skipped ? 'skipped' : 'done', spent: c.actualSeconds, extra: c.extraSeconds } : s.id === res.reopened ? { ...s, over: undefined } : s));
      return { ...view, run: res.run, steps: rules.order(steps, res.run.laterIds) };
    }, live.view);
  }
  const over = view => view.run.finishedAt != null || view.run.abandoned;

  function follow(view) {
    live = { view, queue: [], sent: 0 };
    return live;
  }

  function say(text) {
    if (!session || !session.refs.notice) return;
    session.refs.notice.textContent = text;
    session.refs.notice.hidden = !text;
  }

  const tell = text => { if (session && session.run) say(text); };

  function press(type, more) {
    const { run } = shown();
    live.queue.push({ id: newId('press'), type, stepId: run.currentStepId || '', at: Date.now(), ...more });
    draw();
    send();
  }

  // Sends what was pressed, in its order. A press keeps its id, so one that is sent twice counts once.
  async function send() {
    if (sending || !live) return;
    sending = true;
    const mine = live;
    try {
      while (mine.queue.length) {
        const p = mine.queue[0];
        try {
          mine.view = await post('/v1/routines/runs/' + mine.view.run.id + '/press', { ...p, late: Date.now() - p.at });
          tell('');
        } catch (e) {
          if (e.status !== 404) throw e;
          if (live !== mine) return;
          live = null; // the run was deleted
          if (session && session.run) session.close();
          document.getElementById('running').hidden = true;
          return window.RoutineParts.say('This run is not there any more.');
        }
        mine.queue.shift();
        mine.sent++;
        draw();
      }
    } catch (e) {
      tell('Not sent yet: the hub does not answer. What you pressed is kept here and sent when it does.');
    } finally { sending = false; }
  }

  // Every two seconds: what was not sent, or else what changed on another device.
  async function look() {
    const mine = live;
    if (!mine || sending) return;
    if (mine.queue.length) return send();
    if (over(mine.view) && !session) return;
    const { sent } = mine;
    try {
      const view = await api('/v1/routines/runs/' + mine.view.run.id);
      if (mine.sent !== sent || mine.queue.length) return; // read before the last press
      mine.view = view;
      tell('');
      draw();
    } catch (e) { tell('The hub does not answer. The countdown goes on here.'); }
  }

  // ---- step actions: the hub does them; the page shows what came of each ----

  function actionLabel(a) {
    const args = a.args || {};
    switch (a.kind) {
      case 'ha.service': return (args.entityId || []).join(', ') + ' ' + (args.service || '');
      case 'mode.set': return 'Mode: ' + args.mode;
      case 'notify': return args.text || 'Notify';
      case 'task.complete': return 'Tick habit';
      case 'timer.start': return (args.label || 'Timer') + ' ' + (args.minutes || '') + ' min';
      case 'routine.start': return 'Start another routine';
      default: return a.kind;
    }
  }

  // ---- the start sheet ----

  function open() {
    const root = $el('div', 'pl');
    root.setAttribute('role', 'dialog');
    root.setAttribute('aria-modal', 'true');
    root.setAttribute('aria-label', 'Routine player');
    const panel = $el('div', 'pl-panel');
    root.append(panel);
    document.body.append(root);
    const close = () => {
      session = null;
      root.remove();
      document.removeEventListener('keydown', onKey);
      draw();
    };
    const onKey = e => { if (e.key === 'Escape') close(); };
    document.addEventListener('keydown', onKey);
    session = { panel, refs: {}, shown: '', close };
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

  // The routine's own "Leave by", while it is still ahead today.
  function leaveBy(time) {
    if (!time) return null;
    const [h, m] = time.split(':').map(Number), at = new Date().setHours(h, m, 0, 0);
    return at > Date.now() ? at : null;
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
    const st = { mode: 'now', minutes: fullMinutes, leaveMs: leaveBy(entry.routine.leaveBy), seq: 0, result: null };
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
      if (!res.steps.some(p => !p.dropped)) { say('Nothing fits in that time. Give more minutes.'); return; }
      startBtn.disabled = true;
      const mine = session;
      let view;
      try {
        view = await post('/v1/routines/' + entry.routine.id + '/start', { at: now, availableSeconds: avail, leaveByAt: st.mode === 'leave' ? st.leaveMs : null });
      } catch (e) {
        if (session !== mine) return;
        startBtn.disabled = false;
        say('Not started: the hub did not answer. Try again.');
        return;
      }
      follow(view);
      session.run = true;
      draw();
    }

    drawControl();
    refresh();
  }

  // ---- the run ----

  function notice() {
    const n = $el('p', 'notice', session.refs.notice ? session.refs.notice.textContent : '');
    n.setAttribute('role', 'alert');
    n.hidden = !n.textContent;
    session.refs.notice = n;
    return n;
  }

  function buildRun() {
    const refs = session.refs, panel = session.panel;
    const top = $el('div', 'pl-top');
    refs.title = $el('span', 'pl-name');
    refs.pos = $el('span', 'mono');
    top.append(refs.title, refs.pos, $el('span', 'sp'), btn('Stop', () => press('stop'), 'danger'), btn('Close', session.close));
    refs.times = $el('p', 'pl-times mono');
    refs.step = $el('h2', 'pl-step');
    refs.big = $el('div', 'pl-big mono');
    refs.track = $el('div', 'pl-track');
    refs.bar = $el('i');
    refs.track.append(refs.bar);
    refs.slack = $el('p', 'pl-slack');
    refs.chips = $el('div', 'chips');
    refs.list = $el('ol', 'pl-list');
    const main = $el('div', 'pl-main');
    main.append(refs.times, refs.step, refs.big, refs.track, refs.slack, refs.chips, toldBoxes());
    const side = $el('div', 'pl-side');
    side.append(refs.list);
    const body = $el('div', 'pl-body');
    body.append(main, side);
    const bottom = $el('div', 'pl-bottom pl-keys');
    refs.back = btn('Back a step', () => press('back'));
    refs.later = btn('Do later', () => press('later'));
    refs.pause = btn('Pause', () => press(shown().run.pausedAt == null ? 'pause' : 'resume'));
    bottom.append(refs.back, refs.later, btn('\u22122 min', () => press('less')), btn('+2 min', () => press('add')), refs.pause, btn('Skip', () => press('skip')), btn('Done', () => press('done'), 'primary'));
    panel.replaceChildren(top, notice(), body, bottom);
  }

  // What is running at now: the step, its seconds left and those of the steps after it.
  function clockOf(view, now) {
    const { run, steps } = view, i = steps.findIndex(s => s.id === run.currentStepId), cur = steps[i];
    if (!cur) return null;
    return { i, cur, rem: rules.remaining({ ...run, planned: cur.seconds, extra: run.extraSeconds, now }), rest: sumBy(steps.slice(i + 1).filter(s => !s.over), s => s.seconds) };
  }
  const countdown = rem => (rem < 0 ? '+' : '') + mmss(rem);

  // Draws what is followed, in the dialog or in the bar of the page. An auto step moves on at zero (rule 2): the page says so at
  // the second, the hub by itself within a minute when no page is open.
  function draw() {
    if (!live) return;
    const view = shown(), now = Date.now(), c = over(view) ? null : clockOf(view, now);
    if (c && c.cur.auto && c.rem <= 0 && view.run.pausedAt == null && ['web', 'hub'].includes(view.run.device)) return press('done', { at: now + c.rem * 1000 });
    if (view.nextRun && live.view === view) return goOn(view.nextRun);
    if (session && session.run) c ? drawRun(view, now, c) : drawEnd(view);
    drawBar(view, c);
  }

  function drawRun(view, now, { i, cur, rem, rest }) {
    const { run, steps } = view;
    if (session.shown !== 'run') { session.shown = 'run'; buildRun(); }
    const refs = session.refs;
    refs.title.textContent = view.name;
    refs.pos.textContent = (i + 1) + '/' + steps.length;
    refs.pause.textContent = run.pausedAt != null ? 'Resume' : 'Pause';
    refs.back.disabled = i === 0;
    refs.later.disabled = !steps.slice(i + 1).some(s => !s.over);
    refs.step.textContent = (cur.emoji + ' ' + cur.name).trim();
    refs.big.textContent = countdown(rem);
    refs.big.classList.toggle('over', rem < 0);
    refs.bar.style.width = Math.max(0, Math.min(100, 100 - rem / (cur.seconds + run.extraSeconds) * 100)) + '%';
    const eta = rules.eta({ now, remainingSeconds: rem, restSeconds: rest });
    refs.times.textContent = 'Started ' + clock(run.startedAt) + ' · ETA ' + clock(eta) + (run.leaveByAt ? ' · Leave ' + clock(run.leaveByAt) : '');
    refs.slack.hidden = !run.leaveByAt;
    if (run.leaveByAt) {
      const sl = rules.slack({ leaveByAt: run.leaveByAt, now, remainingSeconds: rem, restSeconds: rest });
      refs.slack.textContent = sl >= 0
        ? 'You are +' + mmss(sl) + ' ahead of leave-by'
        : 'You are -' + mmss(sl) + ' behind leave-by: optional steps will drop';
      refs.slack.className = 'pl-slack ' + (sl >= 0 ? 'ahead' : 'behind');
    }
    const from = Math.max(0, i - 1);
    refs.list.replaceChildren(...steps.slice(from, i + 4).map((s, j) => {
      const li = $el('li', s.over ? 'gone' : from + j === i ? 'now' : '');
      li.append($el('span', null, s.emoji + ' ' + s.name + (s.optional ? ' (optional)' : '')), $el('span', 'mono', mmss(s.seconds)));
      return li;
    }));
    const house = run.house || {};
    refs.chips.replaceChildren(...(cur.actions.length ? cur.actions.map((a, k) => {
      const state = house[cur.id + ':' + a.phase + ':' + k] || (a.phase === 'start' && a.kind === 'timer.start' ? 'done' : '');
      return $el('span', 'rn-chip' + (state === 'done' ? ' on' : state === 'failed' ? ' failed' : ''), (a.phase === 'start' ? '▶ ' : '■ ') + actionLabel(a));
    }) : [$el('span', 'rn-chip', 'No house actions')]));
    drawTold(view, now);
  }

  // The timers of the run, and what the house did not do.
  function toldBoxes() {
    const { refs } = session, box = $el('div', 'pl-told');
    refs.timers = $el('div');
    refs.failed = $el('div');
    refs.failed.setAttribute('role', 'status');
    box.append(refs.timers, refs.failed);
    return box;
  }
  function line(kind, text, more) {
    const p = $el('div', 'pl-line ' + kind);
    p.append($el('span', null, text), more);
    return p;
  }
  function drawTold(view, now) {
    const { timers, failed } = session.refs;
    timers.replaceChildren(...(view.run.timers || []).map(t => {
      const left = Math.ceil((t.endsAt - now) / 1000);
      return line(left > 0 ? 'timer' : 'timer up', t.label, $el('span', 'mono', left > 0 ? mmss(left) : 'Time is up'));
    }));
    const asked = live.queue.filter(p => p.type === 'again').map(p => p.house), key = JSON.stringify([view.failed, asked]);
    if (failed.dataset.key === key) return; // a button that is drawn again every second can't be pressed
    failed.dataset.key = key;
    failed.replaceChildren(...view.failed.map(f => {
      const text = f.what + ' didn\u2019t answer.', b = btn(asked.includes(f.key) ? 'Asking…' : 'Try again', () => press('again', { house: f.key }));
      b.disabled = asked.includes(f.key);
      b.setAttribute('aria-label', b.textContent + ': ' + f.what);
      return line('failed', text, b);
    }));
  }

  function drawEnd(view) {
    const { run } = view, ahead = !run.abandoned && view.steps.some(s => s.actions.some(a => a.kind === 'routine.start' && a.phase === 'end'));
    const title = run.abandoned ? 'Stopped.' : ahead && !live.view.run.finishedAt ? 'Starting the next routine…' : 'Out the door.';
    if (session.shown !== 'end') {
      session.shown = 'end';
      const top = $el('div', 'pl-top'), refs = session.refs;
      refs.head = $el('h2', 'rn-title');
      refs.text = $el('p', 'pl-status');
      top.append(refs.head, btn('Close', session.close));
      session.panel.replaceChildren(top, notice(), refs.text, toldBoxes());
    }
    const did = view.steps.filter(s => s.over === 'done').length;
    session.refs.head.textContent = title;
    session.refs.text.textContent = run.abandoned ? did + ' of ' + view.steps.length + ' steps done.' : 'Finished at ' + clock(run.finishedAt) + '.' + (view.ticked ? ' Habit ticked.' : '');
    drawTold(view, Date.now());
  }

  async function goOn(id) {
    const mine = live;
    if (mine.going) return;
    mine.going = true;
    try {
      const view = await api('/v1/routines/runs/' + id);
      if (live !== mine) return;
      follow(view);
      draw();
    } catch (e) { mine.going = false; } // the next look tries again
  }

  // ---- the bar on the Routines page: a run that goes on while its player is closed, whichever device started it ----
  function drawBar(view, c) {
    const bar = document.getElementById('running');
    if (!bar) return;
    bar.hidden = !c;
    if (!c) return;
    if (!bar.firstChild) {
      const text = $el('p', 'run-text'), name = $el('b'), step = $el('span'), time = $el('span', 'run-time');
      text.append(name, step);
      bar.append(text, time, btn('Stop', () => { const { name: was } = shown(); press('stop'); if (!session) window.RoutineParts.say('Stopped “' + was + '”.'); }, 'danger'), btn('Open', () => { open(); session.run = true; draw(); }, 'primary'));
      bar.parts = { name, step, time };
    }
    bar.parts.name.textContent = view.name;
    bar.parts.step.textContent = c.cur.name + (view.run.pausedAt != null ? ', paused' : '');
    bar.parts.time.textContent = countdown(c.rem);
    bar.parts.time.classList.toggle('over', c.rem < 0);
  }

  // runs are the page's rows. The newest one that goes on is followed, unless one is already.
  let looking = false;
  async function watch(runs) {
    if (looking || session || live && (live.queue.length || !over(live.view))) return;
    const now = Date.now(), run = runs.filter(r => r.finishedAt == null && !r.abandoned && r.startedAt > now - 6 * 3600e3).sort((a, b) => b.startedAt - a.startedAt)[0];
    if (!run || live && live.view.run.id === run.id) return;
    looking = true;
    try {
      const view = await api('/v1/routines/runs/' + run.id);
      if (!session) { follow(view); draw(); }
    } catch (e) { /* the page looks again with its next news */ } finally { looking = false; }
  }

  function showError(entry) {
    const panel = sheetFrame('Start ' + entry.routine.name, session.close);
    panel.append($el('p', 'pl-status', 'The hub did not answer. Check the hub is running, then try again.'), btn('Try again', () => { session.close(); start(entry); }));
  }

  function start(given) {
    // A Workout step lasts as long as its day does today (contract/workouts rule 13).
    const entry = { ...given, steps: (given.steps || []).map(s => ({ ...s, seconds: given.lengths?.[s.id] ?? s.seconds })) };
    open();
    const mine = session;
    sheetFrame('Start ' + entry.routine.name, mine.close).append($el('p', 'pl-status', 'Loading…'));
    api('/v1/routines/current')
      // An unfinished run of this routine, started in the last 6 hours, carries on instead of starting a second one.
      .then(current => (current && current.routineId === entry.routine.id ? api('/v1/routines/runs/' + current.id) : null))
      .then(view => {
        if (session !== mine) return;
        if (!view) return startFlow(entry);
        if (!live || live.view.run.id !== view.run.id) follow(view);
        session.run = true;
        draw();
      })
      .catch(() => { if (session === mine) showError(entry); });
  }

  addEventListener('beforeunload', e => { if (live && live.queue.length) e.preventDefault(); });
  setInterval(draw, 1000);
  setInterval(look, LOOK_MS);
  window.RoutinePlayer = { start, rules, watch };
})();
