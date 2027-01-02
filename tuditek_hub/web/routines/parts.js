// The small parts the Routines page is drawn from: an element, a field, a switch, a menu, and when the page is drawn again.
// Words go in as text only (textContent), so a name can never inject markup.
(function () {
  // h('button.q.ico', {onclick, f: 'key'}, ...children). f names the control, so the focus finds it again after a redraw.
  function h(spec, attrs, ...kids) {
    const [tag, ...cls] = spec.split('.'), n = document.createElement(tag || 'div');
    if (cls.length) n.className = cls.join(' ');
    if (n.tagName === 'BUTTON') n.type = 'button';
    for (const [k, v] of Object.entries(attrs || {})) {
      if (v === undefined || v === null || v === false) continue;
      if (typeof v === 'function') n.addEventListener(k.slice(2), v);
      else if (k === 'f') n.dataset.f = v;
      else if (k === 'value') n.value = v;
      else n.setAttribute(k, v === true ? '' : v);
    }
    n.append(...kids.flat(3).filter(k => k !== null && k !== undefined && k !== false));
    return n;
  }
  function icon(name, size = 18) {
    const NS = 'http://www.w3.org/2000/svg', s = document.createElementNS(NS, 'svg');
    for (const [k, v] of [['class', 'ic'], ['width', size], ['height', size], ['viewBox', '0 0 256 256'], ['aria-hidden', 'true']]) s.setAttribute(k, v);
    for (const d of window.RoutineIcons[name]) { const p = document.createElementNS(NS, 'path'); p.setAttribute('d', d); s.append(p); }
    return s;
  }

  // ---- drawing ----
  // A typed value is kept when its field is left, which is also the press on the next button: drawing waits until that press is over, or it would be lost.
  let paint = () => {}, down = false, leaving = false, due = false;
  const soon = () => { due = true; if (!down) setTimeout(() => { if (due && !down) draw(); }); };
  addEventListener('pointerdown', () => { down = true; }, true);
  for (const e of ['pointerup', 'pointercancel', 'dragend']) addEventListener(e, () => { down = false; if (due) soon(); }, true);
  function draw() {
    if (down || leaving) { due = true; return; }
    due = false;
    const a = document.activeElement, key = a && a.dataset && a.dataset.f, tops = [...document.querySelectorAll('[data-scroll]')].map(n => [n, n.scrollTop]);
    paint();
    for (const [n, t] of tops) n.scrollTop = t;
    if (key) focus(key, false);
  }
  function focus(key, pick = true) {
    const n = document.querySelector(`[data-f="${CSS.escape(key)}"]`);
    if (!n) return;
    n.focus({ preventScroll: !pick });
    if (n.select && n.type !== 'time') n.select();
  }
  const typing = () => { const a = document.activeElement; return !!a && a.matches('main input, main select, main textarea') && a.type !== 'checkbox' && a.value !== (a.dataset.was || ''); };
  const busy = () => down || typing() || !!menuOf || !!document.querySelector('.picker:not([hidden]), .dragged');

  // ---- controls ----
  const ico = (name, label, onclick, more) => h('button.rn-btn.quiet.ico', { 'aria-label': label, title: label, onclick, f: 'b.' + label, ...more }, icon(name));
  // save(text) runs when the value was changed and the field is left, or Enter is pressed.
  // tag 'textarea': a name that wraps to a second line instead of being cut.
  function field(label, value, save, { cls = '', f = label, placeholder, mode, max, type, tag = 'input' } = {}) {
    const was = value === null || value === undefined ? '' : String(value);
    const done = () => { if (n.value !== was && n.dataset.was === was) { n.dataset.was = n.value; leaving = true; try { save(n.value); } finally { leaving = false; } soon(); } };
    const n = h(tag + (cls && '.' + cls), { 'aria-label': label, f, value: was, rows: tag === 'input' ? null : 1, type: tag === 'input' ? type || 'text' : null, placeholder, inputmode: mode, maxlength: max, autocomplete: 'off', onblur: done,
      onkeydown: e => { if (e.key === 'Enter') { e.preventDefault(); done(); } }, onfocus: () => { if (type !== 'time') n.select(); } });
    n.dataset.was = was;
    return n;
  }
  const toggle = (label, on, set, more) => h('button.sw', { role: 'switch', 'aria-checked': String(!!on), 'aria-label': label, f: 's.' + label, onclick: () => set(!on), ...more });
  const value = (label, text, items, opts) => h('button.val', { 'aria-label': label + ': ' + text, 'aria-haspopup': 'menu', f: 'v.' + label, onclick: e => menu(e.currentTarget, typeof items === 'function' ? items() : items, opts) }, h('span', null, text), icon('chevd', 13));
  const row = (title, sub, ...controls) => h('div.ln', null, h('span.two', null, h('b', null, title), sub && h('span.s', null, sub)), controls);

  // ---- menus ----
  // items: a string is a heading; else {label, sub, icon, on, danger, go}. opts.find: a search field on top; opts.make(text): offer a new one by that name.
  let menuOf = null;
  function shut() {
    if (!menuOf) return;
    const from = menuOf;
    menuOf = null;
    document.querySelector('.menu')?.remove();
    from.setAttribute('aria-expanded', 'false');
  }
  function menu(from, items, { find, make } = {}) {
    const again = menuOf === from;
    shut();
    if (again) return;
    menuOf = from;
    from.setAttribute('aria-expanded', 'true');
    const box = h('div.menu-list'), m = h('div.menu', { role: 'menu' });
    const fill = text => {
      const t = text.trim().toLowerCase(), words = t.split(/\s+/);
      const hit = t ? items.filter(i => typeof i !== 'string' && words.every(w => (i.label + ' ' + (i.sub || '')).toLowerCase().includes(w))).sort((a, b) => b.label.toLowerCase().startsWith(t) - a.label.toLowerCase().startsWith(t)) : items;
      const shown = hit.slice(0, 80);
      if (t && make && !items.some(i => i.label && i.label.toLowerCase() === t)) shown.push({ icon: 'plus', label: 'Make “' + text.trim() + '”', go: () => make(text.trim()) });
      if (!shown.length) shown.push('Nothing by that name');
      box.replaceChildren(...shown.map(i => (typeof i === 'string' ? h('h4', null, i)
        : h('button.item' + (i.danger ? '.danger' : ''), { role: 'menuitem', onclick: () => { shut(); focus(from.dataset.f || '', false); i.go(); } }, i.icon && icon(i.icon), h('span', null, i.label, i.sub && h('small', null, i.sub)), i.on && icon('check', 15)))));
    };
    fill('');
    if (find) m.append(h('input', { 'aria-label': find, placeholder: find, autocomplete: 'off', oninput: e => fill(e.target.value), onkeydown: e => { if (e.key === 'Enter') { e.preventDefault(); box.querySelector('.item')?.click(); } } }));
    m.append(box);
    document.body.append(m);
    const b = from.getBoundingClientRect();
    m.style.left = Math.max(8, Math.min(b.left, innerWidth - m.offsetWidth - 8)) + 'px';
    m.style.top = Math.max(8, b.bottom + 4 + m.offsetHeight > innerHeight - 8 ? Math.max(8, b.top - 4 - m.offsetHeight) : b.bottom + 4) + 'px';
    m.querySelector('input, button')?.focus({ preventScroll: true });
  }
  addEventListener('pointerdown', e => { if (menuOf && !e.target.closest('.menu') && !menuOf.contains(e.target)) shut(); }, true);
  addEventListener('keydown', e => {
    if (!menuOf) return;
    if (e.key === 'Escape') { const from = menuOf; e.stopImmediatePropagation(); shut(); from.focus(); }
    if (e.key === 'Tab') shut();
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      const l = [...document.querySelectorAll('.menu .item')], i = l.indexOf(document.activeElement);
      l[i < 0 ? 0 : (i + (e.key === 'ArrowUp' ? -1 : 1) + l.length) % l.length]?.focus();
    }
  }, true);
  addEventListener('scroll', e => { if (menuOf && !(e.target.closest && e.target.closest('.menu'))) shut(); }, true);

  // ---- the bar that says what happened ----
  let hide;
  const $ = id => document.getElementById(id);
  function say(text, canUndo) {
    clearTimeout(hide);
    $('undo-text').textContent = text;
    $('undo-btn').hidden = !canUndo;
    $('undo').hidden = false;
    hide = setTimeout(quiet, 6000);
  }
  function quiet() { clearTimeout(hide); $('undo').hidden = true; }

  // ---- words ----
  const pad = n => String(n).padStart(2, '0');
  const mins = s => String(Math.round(s / 0.6) / 100);
  const mmss = s => Math.floor(s / 60) + ':' + pad(s % 60);
  // "90", "1:30" → seconds; null when it is neither
  const seconds = t => { const m = /^(?:(\d+):)?(\d+)$/.exec(String(t).trim()); return m ? Number(m[1] || 0) * 60 + Number(m[2]) : null; };
  const number = (t, lo, hi, step = 1) => { const n = parseFloat(String(t).replace(',', '.')); return Number.isFinite(n) && n >= lo && n <= hi ? Math.round(n / step) * step : null; };
  const clock = m => { m = ((m % 1440) + 1440) % 1440; return (Math.floor(m / 60) % 12 || 12) + ':' + pad(m % 60) + (m < 720 ? ' AM' : ' PM'); };
  const minuteOf = t => { const [a, b] = t.split(':'); return a * 60 + +b; };

  window.RoutineParts = { h, icon, ico, field, toggle, value, row, menu, shut, say, quiet, draw, soon, focus, busy, mins, mmss, seconds, number, clock, minuteOf, pad, onPaint: fn => { paint = fn; } };
})();
