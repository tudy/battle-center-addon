// Draws one card of the four kinds the hub sends (list, control, message, chart). Text is set with textContent only,
// so a card can never inject markup. Actions are shown as labels here; running them needs a device key (a later row).
(function () {
  const el = (tag, cls, text) => {
    const n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text !== undefined && text !== null) n.textContent = text;
    return n;
  };

  function items(card) {
    const list = el('dl', 'facts');
    for (const it of card.items || []) {
      list.append(el('dt', '', it.label), el('dd', '', it.value));
    }
    return list;
  }

  function chart(card) {
    const box = el('div', 'bars');
    const rows = card.items || [];
    const max = Math.max(1, ...rows.map(it => parseFloat(it.value) || 0));
    for (const it of rows) {
      const row = el('div', 'bar');
      const fill = el('i');
      fill.style.width = Math.max(0, Math.min(100, ((parseFloat(it.value) || 0) / max) * 100)) + '%';
      row.append(el('span', '', it.label), el('span', 'track', null), el('b', '', it.value));
      row.querySelector('.track').append(fill);
      box.append(row);
    }
    return box;
  }

  function draw(card, opts) {
    const o = opts || {};
    const art = el('article', 'rn-panel card kind-' + card.kind);
    art.dataset.id = card.id;
    const lane = card.lane === 'now' ? 'Now' : card.lane === 'today' ? 'Today' : 'Log';
    art.append(el('span', 'rn-label', card.source ? lane + ' · ' + card.source : lane));
    if (card.untrusted) art.append(el('p', 'outside', 'From outside the hub'));
    art.append(el('h2', 'rn-title', card.title));
    if (card.kind === 'message' || card.body) art.append(el('p', 'body', card.body));
    if (card.kind === 'chart') art.append(chart(card)); else if (card.items && card.items.length) art.append(items(card));
    if (card.actions && card.actions.length) {
      const row = el('div', 'chips');
      for (const a of card.actions) row.append(el('span', 'rn-chip', a.label));
      art.append(row);
    }
    if (o.onDone) {
      const b = el('button', 'rn-btn done', 'Done');
      b.type = 'button';
      b.addEventListener('click', () => o.onDone(card.id, b));
      art.append(b);
    }
    return art;
  }

  window.TudiCards = { draw };
})();
