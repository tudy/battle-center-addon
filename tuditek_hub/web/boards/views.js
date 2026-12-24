// Kanban lanes and the filter for one board (BD5b). Loaded before table.js and sheet.js; attaches to window.BK.
// Rules 6 and 7 of contract/boards: lanes follow the column's choices, then None when it has rows.
(function () {
  const { show, el, button } = window.BK;

  // The column a Kanban groups by: the board's groupBy when it is a choice column, else its first choice column.
  function kanbanColumn(board, columns) {
    const byId = columns.find(c => c.id === board.groupBy && c.type === 'choice');
    return byId || columns.find(c => c.type === 'choice') || null;
  }

  // A row matches when any shown cell contains the words (case ignored). An empty filter matches everything.
  function matchesFilter(columns, row, q) {
    const s = (q || '').trim().toLowerCase();
    if (!s) return true;
    return columns.some(c => show(c, row.cells[c.id]).toLowerCase().includes(s));
  }

  // One lane per choice in the column's order, then None (empty cells) only when it has rows.
  function lanes(rows, col) {
    const out = col.choices.map(c => ({ lane: c, rows: rows.filter(r => r.cells[col.id] === c) }));
    const none = rows.filter(r => r.cells[col.id] === null || r.cells[col.id] === undefined || r.cells[col.id] === '');
    if (none.length) out.push({ lane: 'None', rows: none });
    return out;
  }

  // The Kanban view. A card opens its row sheet, where its lane (the choice) is changed.
  function kanban(st, rows, col) {
    const { columns } = st;
    const title = columns.find(c => c.type === 'text') || columns[0];
    const sub = columns.filter(c => c !== title && c !== col);
    const wrap = el('div', 'kan');
    for (const l of lanes(rows, col)) {
      const sec = el('section', 'lane');
      const h = el('h3');
      h.append(el('span', null, l.lane), el('span', 'count', String(l.rows.length)));
      sec.append(h);
      for (const r of l.rows) {
        const card = button('', () => window.BK.openSheet(st.board, columns, r));
        card.className = 'card';
        card.dataset.row = r.id;
        card.append(el('b', null, show(title, r.cells[title.id]) || '(no name)'));
        const line = sub.map(c => show(c, r.cells[c.id])).filter(Boolean).join(' · ');
        if (line) card.append(el('small', null, line));
        if (r.source === 'refresh' || r.source === 'share') card.append(el('small', 'from', r.source === 'refresh' ? 'from script' : 'shared'));
        sec.append(card);
      }
      wrap.append(sec);
    }
    return wrap;
  }

  window.BK.kanbanColumn = kanbanColumn;
  window.BK.matchesFilter = matchesFilter;
  window.BK.kanban = kanban;
  window.BK.lanes = lanes;
})();
