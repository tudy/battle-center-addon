// One board: Table, List and Kanban views, filter, sort by tapping a column name, add a row, tick a row, open a row in
// the sheet (sheet.js). Loaded after list.js (uses window.BK). Writes go through POST /v1/changes; after each write the
// board is read again, so the screen shows the hub's copy. Kanban lanes and the filter are in views.js (BD5b).
(function () {
  const { api, saveChanges, change, show, sortRows, backButton, show$, errorBanner, skeleton, loadingAfterHalfSecond, button, el } = window.BK;

  const isBlank = v => v === null || v === undefined || v === '';
  const maxOrder = rows => rows.reduce((m, r) => Math.max(m, r.order), -1);

  // Tapping a column name: first tap ascending, second descending, third back to the row order.
  async function sortBy(board, col) {
    const cur = board.sortBy && board.sortBy.column === col.id ? board.sortBy.dir : null;
    const next = cur === null ? { column: col.id, dir: 'asc' } : cur === 'asc' ? { column: col.id, dir: 'desc' } : null;
    await saveChanges([change('boards', board.id, { ...board, sortBy: next })]);
  }

  async function addRow(board, columns, rows, text) {
    const first = columns.find(c => c.type === 'text') || columns[0];
    const cells = {};
    if (first && text.trim()) cells[first.id] = text.trim().slice(0, 2000);
    const id = 'r' + Date.now().toString(36) + Math.random().toString(36).slice(2, 7);
    await saveChanges([change('board_rows', id, {
      id, boardId: board.id, order: maxOrder(rows) + 1, cells, source: 'hand', key: null, untrusted: false,
      owner: board.owner, shared: board.shared,
    })]);
  }

  async function setCheck(board, row, col, value) {
    await saveChanges([change('board_rows', row.id, {
      id: row.id, boardId: board.id, order: row.order, cells: { ...row.cells, [col.id]: value }, source: row.source,
      key: row.key, untrusted: row.untrusted, owner: board.owner, shared: board.shared,
    })]);
  }

  const cellNode = (col, v) => {
    if (col.type === 'link' && !isBlank(v)) {
      const a = el('a', null, 'Open');
      a.href = v;
      a.rel = 'noopener';
      return a;
    }
    return document.createTextNode(show(col, v));
  };

  // A row opens its sheet on a tap; the link inside a cell still opens only on its own tap.
  function openRow(st, row) {
    window.BK.openSheet(st.board, st.columns, row);
  }

  function table(st, rows) {
    const { board, columns } = st;
    const wrap = el('div', 'scroll');
    const t = el('table');
    const head = el('tr');
    for (const col of columns) {
      const th = el('th');
      if (col.type === 'money' || col.type === 'number') th.className = 'num';
      const b = button(col.name + (board.sortBy && board.sortBy.column === col.id ? (board.sortBy.dir === 'asc' ? ' ↑' : ' ↓') : ''),
        () => run(() => sortBy(board, col)));
      b.dataset.sort = col.id;
      if (board.sortBy && board.sortBy.column === col.id) b.setAttribute('aria-sort', board.sortBy.dir === 'asc' ? 'ascending' : 'descending');
      th.append(b);
      head.append(th);
    }
    const thead = el('thead'), body = el('tbody');
    thead.append(head);
    t.append(thead, body);
    for (const r of rows) {
      const tr = el('tr');
      tr.dataset.row = r.id;
      tr.tabIndex = 0;
      tr.addEventListener('click', e => { if (e.target.closest('a')) return; openRow(st, r); });
      columns.forEach((col, i) => {
        const td = el('td');
        if (col.type === 'money' || col.type === 'number') td.className = 'num';
        td.append(cellNode(col, r.cells[col.id]));
        if (i === 0 && (r.source === 'refresh' || r.source === 'share')) td.append(el('span', 'from', r.source === 'refresh' ? 'from script' : 'shared'));
        tr.append(td);
      });
      body.append(tr);
    }
    wrap.append(t);
    return wrap;
  }

  function list(st, rows) {
    const { board, columns } = st;
    const check = columns.find(c => c.type === 'check');
    const title = columns.find(c => c.type === 'text') || columns[0];
    const rest = columns.filter(c => c !== check && c !== title);
    const box = el('div', 'list');
    for (const r of rows) {
      const done = !!(check && r.cells[check.id]);
      const item = el('div', 'li' + (done ? ' done' : ''));
      if (check) {
        const tick = button('', () => run(() => setCheck(board, r, check, !done)), 'ghost');
        tick.dataset.tick = r.id;
        tick.setAttribute('aria-label', (done ? 'Untick ' : 'Tick ') + (show(title, r.cells[title.id]) || 'row'));
        const b = el('span', 'box' + (done ? ' on' : ''), null);
        tick.append(b);
        item.append(tick);
      } else {
        item.append(el('span'));
      }
      const open = el('div', 'open');
      open.dataset.row = r.id;
      open.tabIndex = 0;
      open.addEventListener('click', () => openRow(st, r));
      open.append(el('span', 't', show(title, r.cells[title.id]) || '(no name)'));
      const sub = rest.map(c => show(c, r.cells[c.id])).filter(Boolean).join(' · ');
      if (sub) open.append(el('small', null, sub));
      item.append(open);
      box.append(item);
    }
    return box;
  }

  // Runs a write, then reads the board again. A failed write shows the hub's words, not a silent reset.
  async function run(write) {
    try {
      await write();
    } catch (err) {
      alertBox(err.status === 422 ? 'The hub refused that change: ' + err.message : 'Could not save. ' + err.message);
      return;
    }
    await openBoard(current);
  }
  function alertBox(msg) {
    const b = el('p', 'bad-text', msg);
    b.setAttribute('role', 'alert');
    document.querySelector('main').prepend(b);
  }

  let current = null;
  let filterText = '';

  async function openBoard(id) {
    if (id !== current) filterText = '';
    current = id;
    const stop = loadingAfterHalfSecond();
    let data;
    try {
      data = await api('/v1/boards/' + encodeURIComponent(id));
    } catch (err) {
      stop();
      if (err.status === 404) {
        const gone = el('div', 'tools');
        gone.append(backButton(), el('p', 'ok', 'That board is gone. Back to the list.'));
        show$(gone);
        return;
      }
      show$(errorBanner(err, () => openBoard(id)));
      return;
    }
    stop();
    const { board, columns, rows } = data;
    const st = { board, columns, rows, view: board.view };
    window.BK.boardState = st;
    const kanbanCol = window.BK.kanbanColumn(board, columns);

    const head = el('div', 'tools');
    head.append(backButton(), el('h2', null, board.name));
    const seg = el('div', 'seg choices');
    seg.setAttribute('role', 'group');
    seg.setAttribute('aria-label', 'View');
    for (const [v, label] of [['table', 'Table'], ['list', 'List'], ['kanban', 'Kanban']]) {
      const b = button(label, async () => {
        const was = seg.querySelector('[aria-pressed=true]').getBoundingClientRect();
        await run(() => saveChanges([change('boards', board.id, { ...board, view: v })]));
        if (window.ttSlide) window.ttSlide(was, document.querySelector('.seg [aria-pressed=true]')); // the board was drawn again (nav.js)
      });
      b.setAttribute('aria-pressed', String(st.view === v));
      if (v === 'kanban' && !kanbanCol) {
        b.disabled = true;
        b.title = 'Needs a choice column';
        b.append(el('small', 'why', 'Needs a choice column'));
      }
      seg.append(b);
    }
    head.append(seg);

    const body = el('div', 'screen');
    body.append(head);

    const filter = el('input', 'filter');
    filter.type = 'search';
    filter.placeholder = 'Filter rows';
    filter.setAttribute('aria-label', 'Filter rows');
    filter.value = filterText;
    const holder = el('div');
    const draw = () => {
      const sorted = sortRows(rows, columns.find(c => board.sortBy && c.id === board.sortBy.column), board.sortBy && board.sortBy.dir);
      const shown = sorted.filter(r => window.BK.matchesFilter(columns, r, filterText));
      holder.replaceChildren();
      if (!rows.length) holder.append(el('p', 'ok', 'No rows yet. Add the first one below.'));
      else if (!shown.length) holder.append(el('div', 'empty', `Nothing matches “${filterText}”.`));
      else if (st.view === 'kanban' && kanbanCol) holder.append(window.BK.kanban(st, shown, kanbanCol));
      else holder.append(st.view === 'list' ? list(st, shown) : table(st, shown));
    };
    filter.addEventListener('input', () => { filterText = filter.value; draw(); });
    body.append(filter);
    body.append(holder);
    draw();

    const add = el('form', 'addrow');
    const input = el('input');
    input.setAttribute('aria-label', 'New row');
    input.maxLength = 2000;
    input.placeholder = 'Add a row';
    const addBtn = button('Add', () => {}, 'go');
    addBtn.type = 'submit';
    add.append(input, addBtn);
    add.addEventListener('submit', e => {
      e.preventDefault();
      run(() => addRow(board, columns, rows, input.value));
    });
    body.append(add);

    show$(body);
  }

  window.BK.openBoard = openBoard;
  window.BK.reopenBoard = () => openBoard(current);
  window.BK.run = run;
  window.BK.alertBox = alertBox;
  window.BK.setCheck = setCheck;
})();
