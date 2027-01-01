// The Things page (OW10, board `pc` of docs/boards/things): the list with its columns, the thing beside it, files dropped on a thing.
// Lending, jobs and renaming a place are done on the phone; here they are shown. Text is set with textContent only.
(function () {
  const R = window.ThingRules, D = window.ThingData, S = window.ThingSheets, { el, button } = S;
  const $ = id => document.getElementById(id);
  const COLUMNS = [['name', 'Thing'], ['warranty', 'Warranty until'], ['boughtOn', 'Bought'], ['price', 'Price']];
  const ICONS = { box: 'M4 8l8-4 8 4v9l-8 4-8-4zM4 8l8 4 8-4M12 12v9', paper: 'M6 3h9l4 4v14H6zM9 11h7M9 15h7', pin: 'M12 21c4-5 7-8 7-11a7 7 0 1 0-14 0c0 3 3 6 7 11zM12 8a2 2 0 1 0 0 4 2 2 0 0 0 0-4z' };
  let show = 'all', sort = { key: 'name', down: false }, undoTimer = 0, full = { sha: '', url: '' };

  const today = () => R.dayOf(new Date());
  const pathId = () => decodeURIComponent(location.pathname.replace(/^\/things\/?/, ''));
  const go = (id, replace) => { const to = '/things/' + id + location.search; if (to !== location.pathname + location.search) history[replace ? 'replaceState' : 'pushState'](null, '', to); };

  function icon(name) {
    const box = el('span', 'th');
    const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg'), path = document.createElementNS(svg.namespaceURI, 'path');
    svg.setAttribute('viewBox', '0 0 24 24');
    svg.setAttribute('aria-hidden', 'true');
    path.setAttribute('d', ICONS[name]);
    svg.append(path);
    box.append(svg);
    return box;
  }
  // A small picture is asked for only once its row comes near the screen: the hub makes each one the first time.
  const near = new IntersectionObserver(all => all.filter(e => e.isIntersecting).forEach(e => { near.unobserve(e.target); e.target.load(); }), { rootMargin: '300px' });
  function thumb(thing, file, fallback) {
    const box = icon(fallback);
    if (!file || file.mime === 'application/pdf') return box;
    box.load = () => D.small(thing, file.sha256).then(src => box.replaceChildren(Object.assign(el('img'), { src, alt: '' })), () => {}); // no picture: the icon stays
    near.observe(box);
    return box;
  }

  // ---- the list ----
  const inRoom = t => show === 'all' || R.way(t.placeId, D.places)[0]?.id === show;
  function visible() {
    const words = R.normalize($('find').value).split(' ').filter(Boolean);
    const found = t => { const s = R.normalize([t.name, R.placeWords(t.placeId, D.places), ...t.tags, t.maker, t.model, t.serial].join(' ')); return words.every(w => s.includes(w)); };
    const rows = R.byName(D.things.filter(t => (show === 'removed' ? t.removed : !t.removed && inRoom(t)) && found(t)));
    if (sort.key === 'name') return sort.down ? rows.reverse() : rows;
    const value = t => t[sort.key] === 'lifetime' ? '9999-99-99' : t[sort.key];
    const empty = t => value(t) === null; // nothing known always stands last
    return rows.sort((a, b) => empty(a) - empty(b) || (empty(a) ? 0 : (value(a) < value(b) ? -1 : value(a) > value(b) ? 1 : 0) * (sort.down ? -1 : 1)));
  }

  function drawChips() {
    const others = R.placeOrder(D.places).map(id => D.places.find(p => p.id === id)).filter(p => p.parentId === null && (R.ROOMS.includes(p.id) || D.things.some(t => !t.removed && R.way(t.placeId, D.places)[0] === p)));
    const chips = [['all', 'All'], ...others.map(p => [p.id, p.name]), ['removed', 'Removed']];
    if (!chips.some(([id]) => id === show)) show = 'all';
    const held = document.activeElement?.closest('#chips button')?.dataset.show;
    $('chips').replaceChildren(...chips.map(([id, name]) => {
      const b = button(name, () => { show = id; filtered(); });
      b.dataset.show = id;
      b.setAttribute('aria-pressed', String(id === show));
      return b;
    }));
    if (held) $('chips').querySelector(`[data-show="${CSS.escape(held)}"]`)?.focus();
  }

  function drawHeads() {
    const held = document.activeElement?.closest('#heads button')?.dataset.key;
    $('heads').replaceChildren(...COLUMNS.map(([key, name]) => {
      const head = el('span', 'c-' + key), b = el('button', 'sort', name), on = sort.key === key;
      head.setAttribute('role', 'columnheader');
      head.setAttribute('aria-sort', on ? (sort.down ? 'descending' : 'ascending') : 'none');
      b.type = 'button';
      b.dataset.key = key;
      if (on) { const a = el('span', null, sort.down ? '↓' : '↑'); a.setAttribute('aria-hidden', 'true'); b.append(' ', a); }
      b.addEventListener('click', () => { sort = { key, down: on && !sort.down }; draw(); });
      head.append(b);
      return head;
    }));
    if (held) $('heads').querySelector(`[data-key="${held}"]`).focus();
  }

  function cell(key, label, value, small, due) {
    const c = el('span', 'c-' + key + (due ? ' due' : ''));
    c.setAttribute('role', 'cell');
    c.append(el('span', 'lab', label), el('span', null, value));
    if (small) c.append(el('small', null, small));
    return c;
  }
  function row(t, on) {
    const r = el('div', 'row pick' + (on ? ' on' : '')), first = el('span', 'c-name'), open = el('button', 'open'), words = el('span', 'words');
    r.setAttribute('role', 'row');
    r.dataset.id = t.id;
    first.setAttribute('role', 'cell');
    open.type = 'button';
    open.tabIndex = -1;
    if (on) open.setAttribute('aria-current', 'true');
    const where = [R.placeWords(t.placeId, D.places), t.lent ? 'With ' + t.lent.to : ''].filter(Boolean).join(' · ');
    words.append(el('b', null, t.name), el('small', null, where || 'Nowhere yet'));
    open.append(thumb(t, D.photo(t), 'box'), words);
    first.append(open);
    const n = R.daysLeft(t.warranty, today()), soon = n !== null && n >= 0 && n <= 30;
    r.append(first, cell('warranty', 'Warranty', !t.warranty ? 'None' : t.warranty === 'lifetime' ? 'Lifetime' : n < 0 ? 'Ended' : R.day(t.warranty, true), soon && R.left(n), soon),
      cell('boughtOn', 'Bought', t.boughtOn ? R.day(t.boughtOn, true) : '–'), cell('price', 'Price', t.price === null ? '–' : S.money(t.price)));
    r.addEventListener('click', () => { go(t.id); draw(); enter(); });
    if (!t.removed) dropOn(r, t);
    return r;
  }

  const listed = () => $('list').getClientRects().length > 0;
  const beside = () => listed() && $('thing').getClientRects().length > 0;
  const opens = () => [...$('rows').querySelectorAll('.open')];
  // In a narrow window the thing takes the place of the list, so the focus goes along.
  function enter() { if (!listed()) { window.scrollTo(0, 0); $('thing').querySelector('.back')?.focus(); } }

  function draw() {
    const rows = visible(), id = pathId(), thing = id ? D.find(id) : rows[0];
    const held = document.activeElement?.closest('.row')?.dataset.id;
    drawChips();
    drawHeads();
    $('page').classList.toggle('open', !!id);
    $('rows').replaceChildren(...rows.map(t => row(t, t === thing)));
    (opens().find(b => b.getAttribute('aria-current')) || opens()[0])?.setAttribute('tabindex', '0');
    if (held) opens().find(b => b.closest('.row').dataset.id === held)?.focus({ preventScroll: true });
    drawNone(rows);
    drawThing(thing, id);
  }

  function drawNone(rows) {
    const first = !D.things.some(t => !t.removed) && show !== 'removed' && !$('find').value.trim();
    $('table').hidden = !rows.length;
    $('none').hidden = !!rows.length;
    $('none').classList.toggle('rn-panel', first);
    if (first) $('none').replaceChildren(icon('box'), el('h2', null, 'What do you own?'), el('p', null, 'Start with five things that have a receipt or a warranty.'), button('Add the first one', add, 'primary'));
    else $('none').replaceChildren(el('p', null, $('find').value.trim() ? `Nothing for “${$('find').value.trim()}”.` : show === 'removed' ? 'Nothing is removed.' : 'Nothing here yet.'));
  }

  // A new filter: the thing beside the list stays only while it is in the list.
  function filtered() {
    if (pathId() && !visible().some(t => t.id === pathId())) go('', true);
    draw();
  }

  // ---- one thing ----
  function fact(label, value, small, due) {
    const f = el('div', 'fact'), v = el('dd');
    v.append(typeof value === 'string' ? el('span', null, value) : value);
    if (small) v.append(el('small', due ? 'due' : due === false ? 'leaf' : '', small));
    f.append(el('dt', null, label), v);
    return f;
  }

  function drawThing(t, id) {
    const box = $('thing');
    const held = box.contains(document.activeElement) ? document.activeElement.dataset.act : '';
    box.hidden = !t && !id;
    box.replaceChildren();
    if (!t && !id) return;
    const back = Object.assign(button('Back', () => { go(''); draw(); (opens().find(b => b.closest('.row').dataset.id === id) || $('find')).focus(); }, 'quiet back'));
    box.append(back);
    if (!t) { box.append(el('p', 'muted', "This thing isn't on the hub.")); return; }
    const photo = D.photo(t);
    if (photo) box.append(bigPhoto(t, photo));
    box.append(el('h2', 'tname', t.name));
    const place = button('', () => change('placeId'), 'quiet place'), words = R.placeWords(t.placeId, D.places);
    const pin = icon('pin').firstChild;
    place.append(pin, el('span', null, words || 'Nowhere yet'));
    place.disabled = !!t.removed;
    const change = focus => S.edit(D.find(t.id), got => { go(got.id, true); draw(); }, focus);
    const tools = el('div', 'tools');
    if (t.removed) tools.append(button('Bring it back', () => bringBack(t), 'primary'));
    else tools.append(button('Change', () => change()), button('Remove', () => remove(t), 'danger'), ...(photo ? [button('Remove photo', () => removeFile(t, photo), 'quiet')] : []));
    box.append(place, tools);

    const facts = el('dl', 'stack'), n = R.daysLeft(t.warranty, today());
    if (t.removed) facts.append(fact('Removed', R.day(R.dayOf(new Date(t.removed)))));
    if (t.warranty) facts.append(t.warranty === 'lifetime' ? fact('Warranty', 'Lifetime') : fact('Warranty', 'Until ' + R.day(t.warranty), R.left(n), n >= 0 && n <= 30 ? true : n > 30 ? false : undefined));
    const paid = [t.shop, t.price === null ? '' : S.money(t.price)].filter(Boolean).join(', ');
    if (t.boughtOn || paid) facts.append(t.boughtOn ? fact('Bought', R.day(t.boughtOn), paid) : fact('Bought', paid));
    if (t.maker) facts.append(fact('Maker', t.maker));
    if (t.model) facts.append(fact('Model', t.model));
    if (t.serial) facts.append(fact('Serial number', serial(t.serial)));
    if (t.lent) facts.append(fact('With ' + t.lent.to, 'Since ' + R.day(t.lent.since), t.lent.askOn ? 'Ask for it back on ' + R.day(t.lent.askOn) : '', t.lent.askOn && t.lent.askOn <= today() ? true : undefined));
    for (const j of t.jobs.filter(j => j.next)) facts.append(fact(j.name, R.day(j.next), j.next < today() ? 'Late' : j.next === today() ? 'Today' : '', true));
    if (t.tags.length) facts.append(fact('Tags', t.tags.join(', ')));
    if (facts.children.length) box.append(facts);
    if (t.note) box.append(el('p', 'note', t.note));

    const papers = D.papers(t);
    if (!t.removed || papers.length) box.append(el('h2', null, 'Papers'));
    const stack = el('div', 'stack');
    stack.append(...papers.map(f => paper(t, f)));
    if (!t.removed) {
      const pick = el('button', 'paper add'), say = el('span', 'words');
      pick.type = 'button';
      pick.dataset.act = 'pick';
      say.append(el('b', null, 'Drop a file here'), el('small', null, 'Or pick a receipt, manual or photo'));
      pick.append(icon('paper'), say);
      pick.addEventListener('click', () => { $('files').thing = t.id; $('files').value = ''; $('files').click(); });
      stack.append(pick);
    }
    if (stack.children.length) box.append(stack);
    for (const b of box.querySelectorAll('button:not([data-act])')) b.dataset.act = b.getAttribute('aria-label') || b.textContent;
    if (held) box.querySelector(`[data-act="${CSS.escape(held)}"]`)?.focus({ preventScroll: true });
  }

  function bigPhoto(t, f) {
    const box = el('div', 'big'), open = el('button', 'bigopen'), img = Object.assign(el('img'), { alt: 'Photo of ' + t.name });
    open.type = 'button';
    open.setAttribute('aria-label', 'Show the photo in full');
    open.addEventListener('click', () => S.picture(t, f).catch(e => say(e.message)));
    open.append(img);
    box.append(open);
    if (full.sha === f.sha256) img.src = full.url;
    else D.blob(t, f.sha256).then(b => { URL.revokeObjectURL(full.url); full = { sha: f.sha256, url: URL.createObjectURL(b) }; img.src = full.url; }, e => say(e.message));
    return box;
  }

  function serial(text) {
    const box = el('span', 'serial'), b = button('Copy', async () => {
      try { await navigator.clipboard.writeText(text); } catch (e) { // on http:// there is no clipboard: the old way
        const old = Object.assign(el('textarea'), { value: text });
        box.append(old);
        old.select();
        document.execCommand('copy');
        old.remove();
        b.focus();
      }
      b.textContent = 'Copied';
    }, 'quiet');
    b.setAttribute('aria-label', 'Copy the serial number');
    box.append(el('span', null, text), b);
    return box;
  }

  function paper(t, f) {
    const line = el('div', 'paper'), open = el('button', 'open'), words = el('span', 'words'), pdf = f.mime === 'application/pdf';
    open.type = 'button';
    open.dataset.act = 'open ' + f.sha256;
    words.append(el('b', null, S.KINDS[f.kind]), el('small', null, `${f.name} · ${pdf ? 'PDF' : 'Picture'}, ${R.day(R.dayOf(new Date(f.at)), true)}`));
    open.append(thumb(t, f, 'paper'), words);
    open.addEventListener('click', () => (pdf ? download(t, f) : S.picture(t, f)).catch(e => say(e.message)));
    line.append(open);
    if (!t.removed) {
      const off = button('Remove', () => removeFile(t, f), 'quiet');
      off.setAttribute('aria-label', `Remove ${S.KINDS[f.kind].toLowerCase()} ${f.name}`);
      off.dataset.act = 'remove ' + f.sha256;
      line.append(off);
    }
    return line;
  }
  async function download(t, f) {
    const a = Object.assign(el('a'), { href: URL.createObjectURL(await D.blob(t, f.sha256)), download: f.name });
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 60000);
  }

  // ---- what a person does ----
  function say(text, onUndo) {
    clearTimeout(undoTimer);
    const bar = $('undo'), done = () => { bar.hidden = true; };
    bar.replaceChildren(el('span', null, text));
    if (onUndo) bar.append(button('Undo', () => { done(); onUndo(); }));
    bar.hidden = false;
    undoTimer = setTimeout(done, 8000);
  }
  async function act(work) { try { await work(); } catch (e) { say(e.message); } }

  const add = () => S.edit(null, got => { if (!visible().some(t => t.id === got.id)) { show = 'all'; $('find').value = ''; } go(got.id); draw(); enter(); });
  const remove = t => act(async () => {
    const gone = await D.change(t, { removed: true });
    if (!gone) return;
    go('', true);
    draw();
    (opens()[0] || $('add')).focus();
    say(t.name + ' removed', () => bringBack(gone));
  });
  const bringBack = t => act(async () => {
    const got = await D.change(t, { removed: false }, S.clash);
    if (!got) return;
    if (show === 'removed') show = 'all';
    go(t.id, true);
    draw();
    say(t.name + ' is back');
  });
  const setFile = (t, f, removed) => D.change(t, { files: [{ sha256: f.sha256, removed }] }).then(got => { draw(); return got; });
  const removeFile = (t, f) => act(async () => {
    const got = await setFile(t, f, true);
    $('thing').querySelector('[data-act=pick]')?.focus();
    if (got) say((f.kind === 'photo' ? 'Photo' : S.KINDS[f.kind]) + ' removed', () => act(() => setFile(got, f, false)));
  });

  async function keepFiles(id, files) {
    for (const file of files) {
      const t = D.find(id), kind = await S.kind(t, file);
      if (!kind) continue;
      say(`Adding ${file.name}…`);
      await act(async () => {
        await D.upload(t, file, kind);
        if (pathId() !== id) go(id);
        draw();
        say(`${S.KINDS[kind]} added to ${t.name}`);
      });
    }
  }
  $('files').addEventListener('change', e => keepFiles(e.target.thing, [...e.target.files]));

  const hasFiles = e => e.dataTransfer && [...e.dataTransfer.types].includes('Files');
  const unmark = () => document.querySelectorAll('.drop').forEach(n => n.classList.remove('drop'));
  // dropOn: a file held over node would go with this thing. The nearest node wins; `id` may be a function.
  function dropOn(node, t) {
    node.addEventListener('dragover', e => {
      const thing = typeof t === 'function' ? t() : t;
      if (!hasFiles(e) || !thing) return;
      e.preventDefault();
      e.dataTransfer.dropEffect = 'copy';
      if (!node.classList.contains('drop')) { unmark(); node.classList.add('drop'); }
    });
    node.addEventListener('dragleave', e => { if (!node.contains(e.relatedTarget)) node.classList.remove('drop'); });
    node.addEventListener('drop', e => {
      const thing = typeof t === 'function' ? t() : t;
      if (thing && e.dataTransfer.files.length) keepFiles(thing.id, [...e.dataTransfer.files]);
    });
  }
  dropOn($('thing'), () => { const t = pathId() ? D.find(pathId()) : visible()[0]; return t && !t.removed ? t : null; });
  // A file dropped beside a thing must not make the browser leave the page.
  window.addEventListener('dragover', e => { if (hasFiles(e) && !e.defaultPrevented) { e.preventDefault(); e.dataTransfer.dropEffect = 'none'; } });
  window.addEventListener('drop', e => { if (hasFiles(e)) e.preventDefault(); unmark(); });

  $('add').addEventListener('click', add);
  $('find').addEventListener('input', filtered);
  $('find').addEventListener('keydown', e => { if (e.key === 'ArrowDown' && opens().length) { e.preventDefault(); opens()[0].focus(); } });
  $('rows').addEventListener('keydown', e => {
    const all = opens(), i = all.indexOf(e.target), to = { ArrowDown: i + 1, ArrowUp: i - 1, Home: 0, End: all.length - 1 }[e.key];
    if (i < 0 || to === undefined) return;
    e.preventDefault();
    if (!all[to]) return;
    const id = all[to].closest('.row').dataset.id;
    all[to].focus();
    if (beside()) { go(id, true); draw(); }
  });
  window.addEventListener('popstate', draw);

  // ---- loading ----
  function status(text, what) {
    $('page').hidden = true;
    $('status').hidden = false;
    $('status-text').textContent = text;
    $('key-form').hidden = what !== 'key';
    $('retry').hidden = what !== 'retry';
  }
  async function load() {
    const first = $('page').hidden;
    try {
      const news = await D.load();
      if (!news && !first) return;
      $('status').hidden = true;
      $('page').hidden = false;
      draw();
    } catch (e) {
      if (e.status === 403) status(D.HOUSE);
      else if (e.status === 401) status(e.message, 'key');
      else if (first) status("Can't reach the hub. Check the hub is running, then try again.", 'retry'); // later: the list stays, and a change says it itself
    }
  }
  $('retry').addEventListener('click', load);
  $('key-form').addEventListener('submit', e => { e.preventDefault(); D.saveKey($('key-input').value.trim()); load(); });
  document.addEventListener('visibilitychange', () => { if (!document.hidden) load(); });
  setInterval(() => { if (!document.hidden && !document.querySelector('dialog[open]')) load(); }, 30000);
  load();
})();
