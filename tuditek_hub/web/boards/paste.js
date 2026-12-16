// Paste a table (BD5b): the hub guesses the columns (POST /v1/boards/paste, saves nothing); the owner corrects a column's
// name and type here, and a cell that does not fit its type is marked. Make the board goes to POST
// /v1/boards/from-paste. The type check below is the browser copy of contract/boards rule 4 for the types a paste
// can guess; contract/boards/cases.json is the shared suite. Attaches window.BK.openPaste.
(function () {
  const { api, el, button, crumbs } = window.BK;
  const TYPES = ['text', 'number', 'money', 'date', 'link', 'choice', 'check'];
  const NUM = /^-?\d{1,3}(,\d{3})*(\.\d+)?$|^-?\d+(\.\d+)?$/;
  const TRUE = ['yes', 'y', 'true', 'x', '✓', '✔', 'done'];
  const FALSE = ['no', 'n', 'false'];
  const MON = ['jan', 'feb', 'mar', 'apr', 'may', 'jun', 'jul', 'aug', 'sep', 'oct', 'nov', 'dec'];

  // Rule 4 for one cell: {value} or {error}. Empty is {value: null} for every type.
  function parseCell(type, raw, col = {}) {
    const s = String(raw ?? '').trim();
    if (s === '') return { value: null };
    const bad = error => ({ error });
    if (type === 'text') return s.length <= 2000 ? { value: s } : bad('too long');
    if (type === 'number') { const n = s.replace(/%$/, ''); return NUM.test(n) ? { value: Number(n.replace(/,/g, '')) } : bad('not a number'); }
    if (type === 'money') {
      const m = s.match(/^(\$|CA\$|C\$|US\$|€|£|CAD|USD|EUR|GBP)?\s*(-?[\d,]+(?:\.\d+)?)\s*(CAD|USD|EUR|GBP)?$/i);
      if (!m || !NUM.test(m[2]) || (m[1] && m[3])) return bad('not money');
      if ((m[2].split('.')[1] || '').length > 2) return bad('more than two decimals');
      return { value: Math.round(Number(m[2].replace(/,/g, '')) * 100) };
    }
    if (type === 'date') {
      let m;
      const ymd = (y, mo, d) => {
        const dt = new Date(Date.UTC(y, mo - 1, d));
        return dt.getUTCMonth() === mo - 1 && dt.getUTCDate() === d ? `${y}-${String(mo).padStart(2, '0')}-${String(d).padStart(2, '0')}` : null;
      };
      const mon = w => MON.indexOf(w.slice(0, 3).toLowerCase()) + 1;
      let d = null;
      if ((m = s.match(/^(\d{4})[-/](\d{1,2})[-/](\d{1,2})$/))) d = ymd(+m[1], +m[2], +m[3]);
      else if ((m = s.match(/^(\d{1,2}) ([a-z]+) (\d{4})$/i))) d = mon(m[2]) ? ymd(+m[3], mon(m[2]), +m[1]) : null;
      else if ((m = s.match(/^([a-z]+) (\d{1,2}),? (\d{4})$/i))) d = mon(m[1]) ? ymd(+m[3], mon(m[1]), +m[2]) : null;
      else if ((m = s.match(/^(\d{1,2})\/(\d{1,2})\/(\d{4})$/))) d = +m[1] > 12 ? ymd(+m[3], +m[2], +m[1]) : ymd(+m[3], +m[1], +m[2]);
      return d ? { value: d } : bad('not a date');
    }
    if (type === 'link') {
      if (/\s/.test(s)) return bad('not a link');
      if (/^https?:\/\/\S+$/i.test(s)) return { value: s };
      if (/^www\.\S+$/i.test(s)) return { value: 'https://' + s };
      return bad('not a link');
    }
    if (type === 'choice') {
      const c = (col.choices || []).find(x => x.toLowerCase() === s.toLowerCase());
      return c ? { value: c } : bad('not one of the choices');
    }
    if (type === 'check') {
      const l = s.toLowerCase();
      return TRUE.includes(l) ? { value: true } : FALSE.includes(l) ? { value: false } : bad('not yes or no');
    }
    return bad('unknown type');
  }

  // State of one paste: the hub's guess, and the owner's corrections by column index.
  let guess = null;   // {format, header, columns: [{name, type, choices}], rows: [[raw]]}
  let fix = {};       // {index: {name?, type?}}
  let text = '';
  let nameBox = null;
  let makeBtn = null;
  let timer = null;
  let seq = 0;

  const colsNow = () => guess.columns.map((c, i) => ({
    name: (fix[i] && fix[i].name) ?? c.name,
    type: (fix[i] && fix[i].type) ?? c.type,
    choices: c.choices || [],
    currency: null,
  }));

  // Marks the cells that do not fit their (corrected) column; returns the count.
  function check(cols, out, rows) {
    let n = 0;
    for (const r of rows) {
      const tr = el('tr');
      cols.forEach((c, i) => {
        const res = parseCell(c.type, r[i] ?? '', c);
        if (res.error) n++;
        const td = el('td', res.error ? 'badcell' : null, r[i] ?? '');
        if (res.error) td.title = res.error;
        tr.append(td);
      });
      out.append(tr);
    }
    return n;
  }

  // Draws the preview under the box. Runs again after each correction, never calls the hub.
  function drawPreview(holder) {
    if (makeBtn) makeBtn.disabled = !guess; // Make the board is on only with a table to save
    holder.replaceChildren();
    if (!guess) {
      holder.append(el('p', 'ok', text.trim() ? 'Reading the table…' : 'Paste something to see the columns.'));
      return;
    }
    const cols = colsNow();
    const wrap = el('div', 'scroll');
    const t = el('table', 'guess');
    const head = el('tr');
    cols.forEach((c, i) => {
      const th = el('th');
      const name = el('input');
      name.value = c.name;
      name.setAttribute('aria-label', `Column ${i + 1} name`);
      name.maxLength = 40;
      name.addEventListener('input', () => { (fix[i] ??= {}).name = name.value; });
      const sel = el('select');
      sel.setAttribute('aria-label', `Column ${i + 1} type`);
      for (const ty of TYPES) {
        const label = ty[0].toUpperCase() + ty.slice(1) + (ty === guess.columns[i].type ? ' (guess)' : '');
        const o = new Option(label, ty);
        o.selected = ty === c.type;
        sel.append(o);
      }
      sel.addEventListener('change', () => { (fix[i] ??= {}).type = sel.value; drawPreview(holder); });
      th.append(name, sel);
      head.append(th);
    });
    const thead = el('thead'), tbody = el('tbody');
    thead.append(head);
    t.append(thead, tbody);
    wrap.append(t);
    const probs = check(cols, tbody, guess.rows.slice(0, 8));
    const total = guess.rows.length;
    const note = el('p', probs ? 'warnt' : 'ok');
    note.textContent = `${total} rows${total > 8 ? ' (first 8 shown)' : ''}. ` + (probs
      ? (probs > 1 ? `${probs} marked cells do not fit their column and will be left empty.` : '1 marked cell does not fit its column and will be left empty.')
      : 'Every cell fits.');
    holder.append(wrap, note);
  }

  async function readPaste(holder, err) {
    const my = ++seq;
    if (!text.trim()) { guess = null; drawPreview(holder); return; }
    try {
      const out = await api('/v1/boards/paste', { method: 'POST', body: JSON.stringify({ text }) });
      if (my !== seq) return;
      guess = { format: out.format, header: out.header, columns: out.columns, rows: out.rows };
      fix = {};
      err.hidden = true;
      drawPreview(holder);
    } catch (e) {
      if (my !== seq) return;
      guess = null;
      err.textContent = e.status === 413 ? 'That paste is too big. A board holds up to 5,000 rows; split it in two.' : 'Could not read the paste. ' + e.message;
      err.hidden = false;
      drawPreview(holder);
    }
  }

  function openPaste() {
    crumbs([{ text: 'Boards', href: '#/' }, { text: 'Paste a table' }]);
    guess = null; fix = {}; text = '';
    const area = el('textarea');
    area.setAttribute('aria-label', 'Pasted text');
    area.rows = 6;
    area.placeholder = 'Paste from a spreadsheet, CSV, a Markdown table or a list';
    const err = el('p', 'bad-text');
    err.setAttribute('role', 'alert');
    err.hidden = true;
    const holder = el('div');
    area.addEventListener('input', () => {
      text = area.value;
      clearTimeout(timer);
      timer = setTimeout(() => readPaste(holder, err), 300);
    });
    nameBox = el('input');
    nameBox.value = 'Pasted board';
    nameBox.maxLength = 60;
    nameBox.setAttribute('aria-label', 'Board name');
    const make = button('Make the board', async () => {
      if (!guess) return;
      err.hidden = true;
      const cols = colsNow();
      try {
        const out = await api('/v1/boards/from-paste', {
          method: 'POST',
          body: JSON.stringify({ name: nameBox.value.trim() || 'Pasted board', columns: cols, rows: guess.rows }),
        });
        location.hash = '#/b/' + out.board.id;
      } catch (e) {
        err.textContent = e.status === 413 ? 'That paste is too big. A board holds up to 5,000 rows; split it in two.' : 'Could not make the board. ' + e.message;
        err.hidden = false;
      }
    }, 'go');
    makeBtn = make;
    const cancel = button('Cancel', () => { location.hash = '#/'; });
    const field = el('label', 'field');
    field.append(el('span', null, 'Board name'), nameBox);
    const row = el('div', 'row2');
    row.append(make, cancel);
    document.getElementById('app').replaceChildren(el('h1', null, 'Paste a table'), el('p', 'ok', 'Tabs from a spreadsheet, CSV, a Markdown table or a plain list. Nothing is saved until you make the board.'), area, holder, err, field, row);
    drawPreview(holder);
  }

  window.BK.openPaste = openPaste;
})();
