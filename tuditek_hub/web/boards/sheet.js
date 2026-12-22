// The row sheet (BD5b): one field per column, typed by the column. Done saves the row; Delete row takes it away with a
// 6 s Undo. Talks only to POST /v1/changes. Loaded after views.js; attaches window.BK.openSheet.
(function () {
  const { saveChanges, change, el, button } = window.BK;
  const run = write => window.BK.run(write); // table.js loads after this file
  const TYPES = ['text', 'number', 'money', 'date', 'link', 'choice', 'check'];

  // Reads one field back into a cell value (rule 4 for what the form can give). Returns {value} or {error}.
  function readField(col, input) {
    if (col.type === 'check') return { value: input.checked };
    const s = input.value.trim();
    if (s === '') return { value: null };
    if (col.type === 'number') { const n = Number(s.replace(/,/g, '')); return Number.isFinite(n) ? { value: n } : { error: 'Not a number' }; }
    if (col.type === 'money') { const n = Number(s.replace(/[$,]/g, '')); return Number.isFinite(n) ? { value: Math.round(n * 100) } : { error: 'Not an amount' }; }
    if (col.type === 'link') return /^https?:\/\/\S+$/i.test(s) ? { value: s } : { error: 'Links start with https://' };
    return { value: s.slice(0, 2000) };
  }

  // One field for a column, shown in the column's own type.
  function field(col, v) {
    const lab = el('label', 'field');
    lab.append(el('span', null, col.name));
    let input;
    if (col.type === 'check') {
      input = el('input');
      input.type = 'checkbox';
      input.checked = !!v;
      input.className = 'check';
    } else if (col.type === 'choice') {
      input = el('select');
      input.append(new Option('None', ''));
      for (const c of col.choices) input.append(new Option(c, c));
      input.value = v || '';
    } else {
      input = el('input');
      input.type = col.type === 'date' ? 'date' : col.type === 'link' ? 'url' : 'text';
      if (col.type === 'money') input.value = v === null || v === undefined ? '' : (v / 100).toFixed(2);
      else if (col.type === 'number') input.value = v === null || v === undefined ? '' : String(v);
      else input.value = v || '';
      input.inputMode = col.type === 'number' || col.type === 'money' ? 'decimal' : '';
    }
    input.dataset.col = col.id;
    input.dataset.type = col.type;
    lab.append(input);
    const err = el('small', 'bad-text');
    err.setAttribute('role', 'alert');
    lab.append(err);
    return lab;
  }

  // The 6 s Undo bar. Undo runs back, then the bar goes.
  function undoBar(text, onUndo) {
    document.querySelectorAll('.undo').forEach(n => n.remove());
    const bar = el('div', 'undo');
    bar.setAttribute('role', 'status');
    let t = null;
    const done = () => { clearTimeout(t); bar.remove(); };
    bar.append(el('span', null, text), button('Undo', () => { done(); onUndo(); }, 'go'));
    document.querySelector('main').append(bar);
    t = setTimeout(done, 6000);
  }

  function close(scrim) {
    scrim.remove();
    document.removeEventListener('keydown', scrim._esc);
  }

  // The row object as the hub stores it, with its cells replaced.
  const rowData = (board, row, cells) => ({
    id: row.id, boardId: board.id, order: row.order, cells, source: row.source,
    key: row.key, untrusted: row.untrusted, owner: board.owner, shared: board.shared,
  });

  function openSheet(board, columns, row) {
    const scrim = el('div', 'scrim');
    const dialog = el('div', 'sheet');
    dialog.setAttribute('role', 'dialog');
    dialog.setAttribute('aria-modal', 'true');
    dialog.setAttribute('aria-label', 'Edit row');
    const top = el('div', 'row2');
    top.append(el('h2', 'grow', 'Edit row'));
    if (row.source === 'refresh' || row.source === 'share') top.append(el('span', 'tag', row.source === 'refresh' ? 'from its script' : 'shared in'));
    dialog.append(top);

    const fields = columns.map(c => field(c, row.cells[c.id]));
    dialog.append(...fields);
    if (row.source === 'refresh') dialog.append(el('p', 'note', 'Its script updates the columns it fills; what you type in the others stays.'));

    const errors = el('p', 'bad-text');
    errors.setAttribute('role', 'alert');
    const save = button('Done', async () => {
      const cells = { ...row.cells };
      let bad = false;
      fields.forEach((lab, i) => {
        const input = lab.querySelector('input,select');
        const r = readField(columns[i], input);
        lab.querySelector('small').textContent = r.error || '';
        if (r.error) { bad = true; return; }
        cells[columns[i].id] = r.value;
      });
      if (bad) { errors.textContent = 'Fix the marked fields, then press Done.'; return; }
      close(scrim);
      await run(() => saveChanges([change('board_rows', row.id, rowData(board, row, cells))]));
    }, 'go');
    const del = button('Delete row', async () => {
      close(scrim);
      const deletedAt = Date.now();
      try {
        await saveChanges([{ table: 'board_rows', id: row.id, updatedAt: deletedAt, deviceId: window.BK.DEVICE, deleted: true, data: rowData(board, row, row.cells) }]);
      } catch (err) {
        window.BK.alertBox('Could not delete. ' + err.message);
        return;
      }
      await window.BK.reopenBoard();
      undoBar('Row deleted.', async () => {
        try {
          // The newest change wins, so the undo is always newer than the delete, also when the clock was set back.
          const back = change('board_rows', row.id, rowData(board, row, row.cells));
          await saveChanges([{ ...back, updatedAt: Math.max(back.updatedAt, deletedAt + 1) }]);
        } catch (err) {
          window.BK.alertBox('Could not undo. ' + err.message);
        }
        await window.BK.reopenBoard();
      });
    }, 'danger');
    const cancel = button('Cancel', () => close(scrim));
    const row2 = el('div', 'row2');
    row2.append(save, del, cancel);
    dialog.append(errors, row2);

    // Esc, Back and a tap on the scrim cancel; a tap inside the sheet does not.
    scrim._esc = e => { if (e.key === 'Escape') close(scrim); };
    document.addEventListener('keydown', scrim._esc);
    scrim.addEventListener('click', e => { if (e.target === scrim) close(scrim); });
    scrim.append(dialog);
    document.body.append(scrim);
    (fields.map(f => f.querySelector('input,select')).find(Boolean) || save).focus();
  }

  window.BK.openSheet = openSheet;
  window.BK.TYPES = TYPES;
  window.BK.readField = readField;
})();
