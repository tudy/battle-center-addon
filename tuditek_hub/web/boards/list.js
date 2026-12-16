// The boards list, New board and the empty, loading and error states, plus the small rules every screen shares
// (window.BK). Talks only to GET /v1/boards, GET /v1/boards/{id}, POST /v1/boards and POST /v1/changes. Text is set
// with textContent only. Rules follow contract/boards rules 4 and 5 for the cells this view shows.
(function () {
  const KEY = 'hubKey';
  const TPL = {
    blank: { name: 'Board', view: 'table', cols: [['Name', 'text']], hint: 'One text column. Add what you need.' },
    shopping: { name: 'Shopping list', view: 'list', cols: [['Item', 'text'], ['Qty', 'number'], ['Got', 'check']], hint: 'Item, Qty, Got' },
    wishlist: { name: 'Wishlist', view: 'table', cols: [['Name', 'text'], ['Price', 'money'], ['Shop', 'text'], ['Link', 'link'], ['Got', 'check']], hint: 'Name, Price, Shop, Link, Got' },
  };
  const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];

  const el = (tag, cls, text) => {
    const n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text !== undefined && text !== null) n.textContent = text;
    return n;
  };
  const button = (label, onClick, cls) => {
    const b = el('button', cls, label);
    b.type = 'button';
    b.addEventListener('click', onClick);
    return b;
  };

  // The hub call. Adds the device key; a non-2xx answer throws with its status and the hub's words.
  async function api(path, opts = {}) {
    const headers = { Authorization: 'Bearer ' + (localStorage.getItem(KEY) || ''), 'Content-Type': 'application/json' };
    const res = await fetch(path, { ...opts, headers: { ...headers, ...(opts.headers || {}) } });
    const text = await res.text();
    if (!res.ok) {
      const err = new Error(text.trim() || res.statusText);
      err.status = res.status;
      throw err;
    }
    return text ? JSON.parse(text) : null;
  }

  // Rule 5 (showCell): what a screen shows for one cell.
  function show(col, v) {
    if (v === null || v === undefined || v === '') return '';
    if (col.type === 'check') return v ? '✓' : '';
    if (col.type === 'number') return Number(v).toLocaleString('en-US', { maximumFractionDigits: 10 });
    if (col.type === 'money') {
      const cur = col.currency || 'CAD';
      const amt = (Math.abs(v) / 100).toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 });
      const sign = v < 0 ? '-' : '';
      if (cur === 'CAD') return sign + '$' + amt;
      if (cur === 'USD') return sign + 'US$' + amt;
      if (cur === 'EUR') return sign + '€' + amt;
      if (cur === 'GBP') return sign + '£' + amt;
      return sign + cur + ' ' + amt;
    }
    if (col.type === 'date') {
      const [y, m, d] = String(v).split('-').map(Number);
      const thisYear = new Date().getFullYear() === y;
      return `${MONTHS[m - 1]} ${d}${thisYear ? '' : ', ' + y}`;
    }
    return String(v);
  }

  // Rule 6 (sortRows): empty cells always last; text ignores case; check false before true.
  function sortRows(rows, col, dir) {
    const sorted = rows.slice().sort((a, b) => a.order - b.order);
    if (!col) return sorted;
    const k = dir === 'desc' ? -1 : 1;
    const val = r => r.cells[col.id];
    return sorted.sort((a, b) => {
      const x = val(a), y = val(b);
      const ex = x === null || x === undefined || x === '', ey = y === null || y === undefined || y === '';
      if (ex || ey) return ex === ey ? 0 : ex ? 1 : -1;
      let c;
      if (col.type === 'number' || col.type === 'money' || col.type === 'check') c = Number(x) - Number(y);
      else if (col.type === 'date') c = String(x) < String(y) ? -1 : String(x) > String(y) ? 1 : 0;
      else c = String(x).toLowerCase().localeCompare(String(y).toLowerCase());
      return c * k;
    });
  }

  // The hub's "Updated" words for a time in epoch milliseconds (used by later rows too).
  function ago(ms) {
    const m = Math.round((Date.now() - ms) / 60000);
    return m < 60 ? `${m} min ago` : m < 1440 ? `${Math.round(m / 60)} h ago` : `${Math.round(m / 1440)} days ago`;
  }

  // One change for POST /v1/changes. The hub stores each row last write wins; the device id names this browser.
  const DEVICE = 'web';
  const change = (table, id, data) => ({ table, id, updatedAt: Date.now(), deviceId: DEVICE, deleted: false, data });
  const saveChanges = changes => api('/v1/changes', { method: 'POST', body: JSON.stringify({ changes }) });

  const crumbs = parts => {
    const c = document.getElementById("crumbs");
    c.replaceChildren();
    parts.forEach((p, i) => {
      if (i) c.append(" / ");
      c.append(p.href ? linkTo(p.href, p.text) : document.createTextNode(p.text));
    });
  };
  const linkTo = (href, text) => { const a = el('a', null, text); a.href = href; return a; };

  const app = () => document.getElementById('app');
  const show$ = node => app().replaceChildren(node);

  // Shown only after half a second, so a quick answer never flashes a skeleton.
  function loadingAfterHalfSecond() {
    const t = setTimeout(() => show$(skeleton()), 500);
    return () => clearTimeout(t);
  }
  function skeleton() {
    const wrap = el('div', 'tiles');
    wrap.setAttribute('aria-busy', 'true');
    wrap.append(el('div', 'skel'), el('div', 'skel'));
    return wrap;
  }

  function errorBanner(err, retry) {
    const msg = err.status === 401
      ? 'The hub key is wrong or was removed. Set the key again on this device.'
      : 'Can’t reach the hub. Your edits wait and send when it’s back.';
    const b = el('div', 'banner bad');
    b.setAttribute('role', 'alert');
    b.append(el('span', 'grow', msg), button('Try again', retry, 'go'));
    return b;
  }

  // The board list. Empty shows the first-run choice; a page board is marked so it is not opened as a table.
  async function vList() {
    crumbs([{ text: 'Boards' }]);
    const stop = loadingAfterHalfSecond();
    let list;
    try {
      list = await api('/v1/boards');
    } catch (err) {
      stop();
      show$(errorBanner(err, vList));
      return;
    }
    stop();
    const wrap = el('section', 'screen');
    wrap.append(el('div', 'tools', null));
    wrap.firstChild.append(el('h1', 'grow', 'Boards'));
    if (!list.length) {
      const empty = el('div', 'empty');
      empty.append(el('p', null, 'No boards yet. Start from a template, or paste a table from anywhere.'));
      const row = el('div', 'row2');
      row.append(button('New board', () => { location.hash = '#/new'; }, 'go'));
      empty.append(row);
      wrap.append(empty);
    } else {
      const tiles = el('div', 'tiles');
      for (const { board, rowCount } of list) {
        const view = { table: 'Table', list: 'List', kanban: 'Kanban' }[board.view] || 'Table';
        const t = el('button', 'tile');
        t.type = 'button';
        t.dataset.open = board.id;
        const h = el('h3', null, board.name);
        if (board.kind === 'page') h.append(' ', el('span', 'tag', 'Page'));
        t.append(h, el('span', 'ok', board.kind === 'page' ? 'Its own page' : `${rowCount} rows · ${view}`));
        t.addEventListener('click', () => { location.hash = '#/b/' + board.id; });
        tiles.append(t);
      }
      const add = button('+ New board', () => { location.hash = '#/new'; }, 'tile new');
      tiles.append(add);
      wrap.append(tiles);
    }
    show$(wrap);
  }

  // New board: pick a template, name it, make it. The template's columns and view come from the hub.
  function vNew() {
    crumbs([{ text: 'Boards', href: '#/' }, { text: 'New board' }]);
    let pick = 'shopping';
    const name = el('input');
    name.setAttribute('aria-label', 'Name');
    name.maxLength = 60;
    const picks = el('div', 'tpls');
    const error = el('p', 'bad-text');
    error.hidden = true;
    error.setAttribute('role', 'alert');
    const draw = () => {
      picks.replaceChildren(...Object.entries(TPL).map(([k, v]) => {
        const b = el('button', 'tpl');
        b.type = 'button';
        b.setAttribute('aria-pressed', String(pick === k));
        b.append(el('b', null, v.name), el('small', null, v.hint));
        b.addEventListener('click', () => { pick = k; name.value = TPL[k].name; draw(); });
        return b;
      }));
    };
    name.value = TPL[pick].name;
    draw();
    const make = button('Make the board', async () => {
      error.hidden = true;
      try {
        const out = await api('/v1/boards', { method: 'POST', body: JSON.stringify({ name: name.value.trim() || TPL[pick].name, template: pick }) });
        location.hash = '#/b/' + out.board.id;
      } catch (err) {
        error.textContent = err.status === 422 ? 'That name does not fit. Use 1 to 60 characters.' : 'Could not make the board. ' + err.message;
        error.hidden = false;
      }
    }, 'go');
    const cancel = button('Cancel', () => { location.hash = '#/'; });
    const field = el('label', 'field');
    field.append(el('span', null, 'Name'), name);
    const top = el('h1', null, 'New board');
    const row = el('div', 'row2');
    const paste = button('Paste a table', () => { location.hash = '#/paste'; });
    row.append(make, paste, cancel);
    app().replaceChildren(top, el('p', 'ok', 'Pick a start, name it, done. Columns can change any time.'), picks, field, error, row);
  }

  // A tiny router: #/ the list, #/new, #/b/{id} a board (table.js draws it).
  async function route() {
    const h = location.hash || '#/';
    if (h === '#/new') return vNew();
    if (h === '#/paste') return window.BK.openPaste(); // BD5b
    const m = /^#\/b\/(.+)$/.exec(h);
    if (m) return window.BK.openBoard(m[1]);
    return vList();
  }

  window.BK = { api, saveChanges, change, show, sortRows, ago, crumbs, show$, errorBanner, skeleton, loadingAfterHalfSecond, button, el, TPL, DEVICE };
  window.addEventListener('hashchange', route);
  // After every board script has loaded (the last one is paste.js), so a first hash can open any screen.
  document.addEventListener('DOMContentLoaded', route);
})();
