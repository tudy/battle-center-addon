// The action picker for one step of the Routines builder: a "When it starts" and a "When it ends" list, a chip per
// action (one tap removes it, with a 6 s undo), and a picker that adds one of six kinds. The kinds and their shapes
// are contract/routines/README.md "Action". Loaded before builder.js. Text is set with textContent only.
(function () {
  const UNDO_MS = 6000;
  const MODES = ['home', 'away', 'sleep', 'focus', 'gaming'];
  const KINDS = [
    { id: 'lights', label: 'Lights and devices' },
    { id: 'mode', label: 'Mode' },
    { id: 'habit', label: 'Tick a habit' },
    { id: 'timer', label: 'Timer' },
    { id: 'notify', label: 'Notify' },
    { id: 'routine', label: 'Start another routine', endOfLast: true },
  ];
  const PHASES = [['start', 'When it starts'], ['end', 'When it ends']];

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
  const field = (label, control) => {
    const wrap = el('label', 'field');
    wrap.append(el('span', 'fl', label), control);
    return wrap;
  };
  const select = (label, options) => {
    const s = el('select');
    s.setAttribute('aria-label', label);
    for (const [value, text] of options) s.append(new Option(text, value));
    return s;
  };
  const numberInput = (label, value, min, max) => {
    const n = el('input');
    n.type = 'number';
    n.inputMode = 'numeric';
    n.min = String(min);
    n.max = String(max);
    n.step = '1';
    n.value = String(value);
    n.setAttribute('aria-label', label);
    return n;
  };
  const textInput = (label, value, max) => {
    const t = el('input');
    t.type = 'text';
    t.value = value || '';
    t.maxLength = max;
    t.setAttribute('aria-label', label);
    return t;
  };

  // What a chip says, e.g. "Bathroom lights 100%".
  function label(a, ctx) {
    const x = a.args || {};
    if (a.kind === 'ha.service') {
      const id = (x.entityId || [])[0] || '';
      const entity = ctx.entities.find(e => e.entityId === id);
      const name = entity ? entity.name : id;
      const domain = x.domain;
      const pct = x.data && x.data.brightness_pct;
      if (domain === 'scene') return 'Scene ' + name;
      if (pct) return name + ' ' + pct + '%';
      return name + (x.service === 'turn_off' ? ' off' : ' on');
    }
    if (a.kind === 'mode.set') return 'Mode ' + x.mode;
    if (a.kind === 'task.complete') {
      const t = ctx.tasks.find(t => t.id === x.taskId);
      return 'Tick ' + (t ? t.title || t.id : x.taskId);
    }
    if (a.kind === 'timer.start') return (x.label || 'Timer') + ' ' + x.minutes + ' min';
    if (a.kind === 'notify') return 'Notify: ' + x.text;
    if (a.kind === 'routine.start') {
      const r = ctx.routines.find(r => r.id === x.routineId);
      return 'Start ' + (r ? r.name : 'a routine');
    }
    return a.kind;
  }

  // The lights form: the catalog's entities grouped by area, On / Off / Brightness (or Activate for a scene).
  function lightsForm(ctx) {
    if (!ctx.catalogOk) {
      const retry = button('Try again', () => ctx.retryCatalog(), '');
      return {
        nodes: [el('p', 'notice', 'Home Assistant did not answer, so lights cannot be picked right now.'), retry],
        build: () => { throw new Error('Home Assistant did not answer. Try again first.'); },
      };
    }
    if (!ctx.entities.length) {
      return {
        nodes: [el('p', 'empty', 'No lights or devices found in Home Assistant.')],
        build: () => { throw new Error('No lights or devices to pick.'); },
      };
    }
    const groups = new Map();
    for (const e of ctx.entities) {
      const area = e.area || 'No area';
      if (!groups.has(area)) groups.set(area, []);
      groups.get(area).push(e);
    }
    const entity = el('select');
    entity.setAttribute('aria-label', 'Light or device');
    for (const [area, list] of groups) {
      const og = el('optgroup');
      og.label = area;
      for (const e of list) og.append(new Option(e.name, e.entityId));
      entity.append(og);
    }
    const act = el('select');
    act.setAttribute('aria-label', 'Action');
    const pct = numberInput('Brightness %', 100, 1, 100);
    const pctWrap = field('Brightness %', pct);
    const byId = id => ctx.entities.find(e => e.entityId === id);
    const refresh = () => {
      const e = byId(entity.value);
      const opts = !e ? [] : e.domain === 'scene' ? [['activate', 'Activate']]
        : e.domain === 'light' ? [['on', 'On'], ['off', 'Off'], ['brightness', 'Brightness']]
        : [['on', 'On'], ['off', 'Off']];
      act.replaceChildren(...opts.map(([v, t]) => new Option(t, v)));
      pctWrap.hidden = act.value !== 'brightness';
    };
    entity.addEventListener('change', refresh);
    act.addEventListener('change', () => { pctWrap.hidden = act.value !== 'brightness'; });
    refresh();
    return {
      nodes: [field('Light or device', entity), field('Action', act), pctWrap],
      build: () => {
        const e = byId(entity.value);
        if (!e) throw new Error('Pick a light or device first.');
        let service = act.value === 'off' ? 'turn_off' : 'turn_on';
        let data = {};
        if (act.value === 'brightness') {
          const n = Number(pct.value);
          if (!Number.isInteger(n) || n < 1 || n > 100) throw new Error('Brightness must be a whole number from 1 to 100.');
          data = { brightness_pct: n };
        }
        return { kind: 'ha.service', args: { domain: e.domain, service, entityId: [e.entityId], data } };
      },
    };
  }

  function formFor(kind, ctx, phase) {
    if (kind === 'lights') return lightsForm(ctx);
    if (kind === 'mode') {
      const m = select('Mode', MODES.map(x => [x, x]));
      return { nodes: [field('Mode', m)], build: () => ({ kind: 'mode.set', args: { mode: m.value } }) };
    }
    if (kind === 'habit') {
      if (!ctx.tasks.length) {
        return { nodes: [el('p', 'empty', 'No habits yet. Add one on the hub first.')], build: () => { throw new Error('No habits to tick.'); } };
      }
      const h = select('Habit', ctx.tasks.map(t => [t.id, t.title || t.id]));
      return { nodes: [field('Habit', h)], build: () => ({ kind: 'task.complete', args: { taskId: h.value } }) };
    }
    if (kind === 'timer') {
      const name = textInput('Timer name', 'Timer', 40);
      const min = numberInput('Minutes', 5, 1, 600);
      return {
        nodes: [field('Timer name', name), field('Minutes', min)],
        build: () => {
          const n = Number(min.value);
          if (!Number.isInteger(n) || n < 1 || n > 600) throw new Error('Minutes must be a whole number from 1 to 600.');
          return { kind: 'timer.start', args: { label: name.value.trim() || 'Timer', minutes: n } };
        },
      };
    }
    if (kind === 'notify') {
      const text = textInput('Message', '', 120);
      const lane = select('Shown in', [['now', 'Now (alerts you)'], ['today', 'Today (quiet)']]);
      return {
        nodes: [field('Message', text), field('Shown in', lane)],
        build: () => {
          if (!text.value.trim()) throw new Error('Write the message first.');
          return { kind: 'notify', args: { text: text.value.trim(), lane: lane.value } };
        },
      };
    }
    // routine: only at the end of the last step (check() refuses it anywhere else)
    const others = ctx.routines.filter(r => r.id !== ctx.selfId);
    if (!others.length) {
      return { nodes: [el('p', 'empty', 'Make another routine first.')], build: () => { throw new Error('No other routine to start.'); } };
    }
    const r = select('Routine', others.map(x => [x.id, x.name]));
    return { nodes: [field('Routine', r)], build: () => ({ kind: 'routine.start', args: { routineId: r.value } }) };
  }

  // The panel for one step. ctx: {isLast, selfId, tasks: [{id,title}], routines: [{id,name}], entities, catalogOk,
  // retryCatalog()}. The step's actions array is changed in place; the builder saves it.
  function panel(step, ctx) {
    const root = el('div', 'acts');
    const notice = el('p', 'notice acts-undo');
    notice.setAttribute('role', 'status');
    notice.hidden = true;
    const picker = el('div', 'picker');
    picker.hidden = true;
    const lists = {};
    let undo = null; // {action, index, timer}: the last removed action, back for UNDO_MS

    function renderAll() {
      for (const [phase] of PHASES) {
        const ul = lists[phase];
        ul.replaceChildren();
        const items = step.actions.map((a, index) => ({ a, index })).filter(x => x.a.phase === phase);
        if (!items.length) ul.append(el('li', 'acts-none', 'Nothing yet.'));
        for (const { a, index } of items) {
          const text = label(a, ctx);
          const chip = el('button', 'chip-btn', text);
          chip.type = 'button';
          chip.setAttribute('aria-label', 'Remove ' + text);
          chip.addEventListener('click', () => removeAction(index));
          const li = el('li');
          li.append(chip);
          ul.append(li);
        }
      }
    }

    function removeAction(index) {
      if (undo) clearTimeout(undo.timer); // the earlier removal stays removed
      const [a] = step.actions.splice(index, 1);
      undo = { action: a, index, timer: setTimeout(() => { undo = null; notice.hidden = true; }, UNDO_MS) };
      notice.replaceChildren(el('span', '', 'Removed “' + label(a, ctx) + '”.'), button('Undo', restore, 'acts-undo-btn'));
      notice.hidden = false;
      renderAll();
    }

    function restore() {
      if (!undo) return;
      clearTimeout(undo.timer);
      step.actions.splice(undo.index, 0, undo.action);
      undo = null;
      notice.hidden = true;
      renderAll();
    }

    function closePicker() {
      picker.hidden = true;
      picker.replaceChildren();
    }

    function openPicker(phase) {
      picker.replaceChildren();
      const kinds = el('div', 'kinds');
      kinds.setAttribute('role', 'group');
      kinds.setAttribute('aria-label', 'What to add');
      for (const k of KINDS) {
        if (k.endOfLast && !(phase === 'end' && ctx.isLast)) continue;
        kinds.append(button(k.label, () => showForm(phase, k.id)));
      }
      picker.append(el('h3', 'acts-h', 'Add ' + (phase === 'start' ? 'when it starts' : 'when it ends')), kinds, button('Cancel', closePicker));
      picker.hidden = false;
    }

    function showForm(phase, kind) {
      const k = KINDS.find(x => x.id === kind);
      const form = formFor(kind, ctx, phase);
      const err = el('p', 'notice');
      err.setAttribute('role', 'alert');
      err.hidden = true;
      const add = button('Add', () => {
        let made;
        try { made = form.build(); } catch (e) { err.textContent = e.message; err.hidden = false; return; }
        step.actions.push({ phase, kind: made.kind, args: made.args });
        closePicker();
        renderAll();
      }, 'primary');
      const body = el('div', 'form');
      body.append(...form.nodes);
      const foot = el('div', 'picker-foot');
      foot.append(button('Back', () => openPicker(phase)), add);
      picker.replaceChildren(
        el('h3', 'acts-h', k.label + ' · ' + (phase === 'start' ? 'when it starts' : 'when it ends')),
        body, err, foot,
      );
    }

    for (const [phase, title] of PHASES) {
      const sec = el('section', 'acts-phase');
      const h = el('h3', 'acts-h', title);
      h.id = 'acts-' + phase + '-' + step.id;
      sec.setAttribute('aria-labelledby', h.id);
      const ul = el('ul', 'acts-list');
      lists[phase] = ul;
      sec.append(h, ul, button('+ Add action', () => openPicker(phase), 'acts-add'));
      root.append(sec);
    }
    root.append(notice, picker);
    renderAll();
    return root;
  }

  // The rule the hub also needs: Start another routine is only the last step's "When it ends" action.
  function check(steps) {
    const last = steps.length - 1;
    for (let i = 0; i < steps.length; i++) {
      for (const a of steps[i].actions || []) {
        if (a.kind === 'routine.start' && (i !== last || a.phase !== 'end')) {
          return { msg: 'Start another routine can only be the last step’s “When it ends” action.' };
        }
      }
    }
    return null;
  }

  window.RoutineActions = { panel, check };
})();
