// The action picker for one step of the Routines builder: a "When it starts" and a "When it ends" list, a chip per
// action (one tap removes it, the page's bar undoes it), and a picker that adds one of six kinds. The kinds and their shapes
// are contract/routines/README.md "Action". Loaded before builder.js. Text is set with textContent only.
(function () {
  const MODES = ['home', 'away', 'sleep', 'focus', 'gaming'];
  const KINDS = [
    { id: 'lights', label: 'Lights and devices' },
    { id: 'mode', label: 'Mode' },
    { id: 'habit', label: 'Tick a habit' },
    { id: 'timer', label: 'Timer' },
    { id: 'notify', label: 'Notify' },
    { id: 'routine', label: 'Start another routine', endOfLast: true },
  ];
  // What each kind of device can do, for this picker and for the builder's own house steps: [id, words, Home Assistant's service, its number].
  // A number: what it is called, its unit, from, to, step, what a new one starts at, the service's field and how it is written there.
  const same = n => n;
  const TEMPERATURE = { label: 'Warm to', unit: '°', min: 15, max: 26, step: 1, start: 20, key: 'temperature', to: same, from: same };
  const VOLUME = { label: 'Volume', unit: '%', min: 5, max: 100, step: 5, start: 30, key: 'volume_level', to: n => n / 100, from: v => Math.round(v * 100) };
  const SPEED = { label: 'Speed', unit: '%', min: 10, max: 100, step: 10, start: 50, key: 'percentage', to: same, from: same };
  const BRIGHTNESS = { label: 'Brightness %', unit: '%', min: 1, max: 100, step: 1, start: 100, key: 'brightness_pct', to: same, from: same };
  const COLOR = { label: 'Colour', color: true, start: '#ffb46b', key: 'rgb_color', to: hex => [1, 3, 5].map(i => parseInt(hex.slice(i, i + 2), 16)) };
  const ON = ['on', 'Turn it on', 'turn_on'], OFF = ['off', 'Turn it off', 'turn_off'];
  const DOES = {
    light: [ON, OFF, ['brightness', 'Set the brightness', 'turn_on', BRIGHTNESS], ['color', 'Set the colour', 'turn_on', COLOR]],
    scene: [['activate', 'Switch to it', 'turn_on']],
    script: [['run', 'Run it', 'turn_on']],
    button: [['press', 'Press it', 'press']],
    climate: [['warm', 'Warm to a temperature', 'set_temperature', TEMPERATURE], OFF],
    fan: [ON, OFF, ['speed', 'Set the speed', 'set_percentage', SPEED]],
    vacuum: [['clean', 'Start cleaning', 'start'], ['dock', 'Go back to the dock', 'return_to_base']],
    media_player: [OFF, ON, ['pause', 'Pause it', 'media_pause'], ['play', 'Play', 'media_play'], ['volume', 'Set the volume', 'volume_set', VOLUME]],
    cover: [['open', 'Open it', 'open_cover'], ['close', 'Close it', 'close_cover']],
  };
  const does = domain => DOES[domain] || [ON, OFF];
  const SAID = { media_pause: 'pause', media_play: 'play', return_to_base: 'back to the dock', open_cover: 'open', close_cover: 'closed' };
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
      const name = entity ? entity.name : id.split('.').pop().replace(/_/g, ' ');
      const domain = x.domain;
      const pct = x.data && x.data.brightness_pct;
      if (domain === 'scene') return 'Scene ' + name + (x.data && x.data.transition ? ' over ' + Math.round(x.data.transition / 60) + ' min' : '');
      if (x.service === 'set_temperature') return name + ' to ' + (x.data || {}).temperature + '°';
      if (x.service === 'volume_set') return name + ' volume ' + VOLUME.from((x.data || {}).volume_level) + '%';
      if (x.service === 'set_percentage') return name + ' speed ' + (x.data || {}).percentage + '%';
      if (x.data && x.data.rgb_color) return name + ' in a colour';
      if (x.service !== 'turn_on' && x.service !== 'turn_off') return name + ' ' + (SAID[x.service] || String(x.service).replace(/_/g, ' '));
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

  // The lights form: the catalog's entities by room, and what the picked one can do.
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
    const inRooms = ctx.entities.some(e => e.area) ? [...ctx.entities].sort((a, b) => !a.area - !b.area || a.area.localeCompare(b.area) || a.name.localeCompare(b.name)) : ctx.entities;
    for (const e of inRooms) {
      const area = e.area || 'No room';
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
    const number = el('div');
    const byId = id => ctx.entities.find(e => e.entityId === id);
    const picked = () => does((byId(entity.value) || {}).domain).find(d => d[0] === act.value);
    let input = null;
    const drawNumber = () => {
      const n = (picked() || [])[3];
      input = !n ? null : n.color ? el('input') : numberInput(n.label, n.start, n.min, n.max);
      if (n && n.color) { input.type = 'color'; input.value = n.start; input.setAttribute('aria-label', n.label); }
      number.hidden = !n;
      number.replaceChildren(...(n ? [field(n.label + (n.unit === '°' ? ', °' : n.unit && !n.label.endsWith('%') ? ', %' : ''), input)] : []));
    };
    const refresh = () => {
      const e = byId(entity.value);
      act.replaceChildren(...(e ? does(e.domain) : []).map(([v, t]) => new Option(t, v)));
      drawNumber();
    };
    entity.addEventListener('change', refresh);
    act.addEventListener('change', drawNumber);
    refresh();
    return {
      nodes: [field('Light or device', entity), field('Action', act), number],
      build: () => {
        const e = byId(entity.value);
        if (!e) throw new Error('Pick a light or device first.');
        const [, , service, n] = picked(), data = {};
        if (n) {
          const v = n.color ? input.value : Number(input.value);
          if (!n.color && !(Number.isInteger(v) && v >= n.min && v <= n.max)) throw new Error(n.label.replace(' %', '') + ' must be a whole number from ' + n.min + ' to ' + n.max + '.');
          data[n.key] = n.to(v);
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
    // routine: only at the end of the last step (openPicker offers it nowhere else)
    const others = ctx.routines.filter(r => r.id !== ctx.selfId);
    if (!others.length) {
      return { nodes: [el('p', 'empty', 'Make another routine first.')], build: () => { throw new Error('No other routine to start.'); } };
    }
    const r = select('Routine', others.map(x => [x.id, x.name]));
    return { nodes: [field('Routine', r)], build: () => ({ kind: 'routine.start', args: { routineId: r.value } }) };
  }

  // The panel for one step. ctx: {isLast, selfId, tasks: [{id,title}], routines: [{id,name}], entities, catalogOk,
  // retryCatalog(), onChange(actions, removed)}. The page gives a copy of the step's actions and saves what onChange brings.
  function panel(step, ctx) {
    const root = el('div', 'acts');
    const picker = el('div', 'picker');
    picker.hidden = true;
    const lists = {};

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

    // The page saves the new list at once, and its own bar offers the undo.
    function removeAction(index) {
      const [a] = step.actions.splice(index, 1);
      ctx.onChange(step.actions, label(a, ctx));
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
        ctx.onChange(step.actions);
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
    root.append(picker);
    renderAll();
    return root;
  }

  window.RoutineActions = { panel, label, does };
})();
