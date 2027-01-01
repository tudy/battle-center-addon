// The sheets of the Things page: add or change a thing, what changed elsewhere, what a dropped file is, and a picture in full.
// Every text from a person goes in through textContent or a field's value. Attaches window.ThingSheets.
(function () {
  const R = window.ThingRules, D = window.ThingData;
  const S = window.ThingSheets = {};
  const LABEL = { name: 'Name', placeId: 'Place', warranty: 'Warranty', boughtOn: 'Bought on', price: 'Price', shop: 'Shop', maker: 'Maker', model: 'Model', serial: 'Serial number', tags: 'Tags', note: 'Note', removed: 'Removed', files: 'Papers' };
  const KINDS = { receipt: 'Receipt', manual: 'Manual', photo: 'Photo', paper: 'Other paper' };

  const el = S.el = (tag, cls, text) => { const e = document.createElement(tag); if (cls) e.className = cls; if (text !== undefined && text !== null) e.textContent = text; return e; };
  const button = S.button = (text, onClick, cls) => { const b = el('button', 'rn-btn' + (cls ? ' ' + cls : ''), text); b.type = 'button'; if (onClick) b.addEventListener('click', onClick); return b; };
  S.money = c => '$' + (c / 100).toLocaleString('en-US', { minimumFractionDigits: c % 100 ? 2 : 0, maximumFractionDigits: 2 });
  S.KINDS = KINDS;

  // A modal dialog; the browser keeps the focus in it, closes it with Esc and gives the focus back.
  function sheet(title, cls) {
    const d = el('dialog', 'tsheet' + (cls ? ' ' + cls : ''));
    const h = el('h2', null, title);
    h.id = 'sheet-' + D.newId(); // one sheet can stand on another
    d.setAttribute('aria-labelledby', h.id);
    d.append(h);
    d.addEventListener('close', () => d.remove());
    document.body.append(d);
    return d;
  }
  const actions = (...b) => { const row = el('div', 'sheet-end'); row.append(...b); return row; };

  // Money as typed: 1849, 1,849 or $1,849.50. "12,50" is refused rather than read as 1250.
  S.cents = text => {
    const s = text.trim().replace(/^\$\s*/, '');
    if (!s) return null;
    if (!/^(\d+|\d{1,3}(,\d{3})+)(\.\d{1,2})?$/.test(s)) return undefined;
    return Math.round(Number(s.replace(/,/g, '')) * 100);
  };

  function options(select, none, chosen) {
    select.append(new Option(none, ''));
    const order = R.placeOrder(D.places);
    if (chosen && !order.includes(chosen)) order.push(chosen); // its place was removed: still shown as where it was
    for (const id of order) select.append(new Option(R.placeWords(id, D.places), id));
  }

  // edit opens the sheet: empty to add, filled in to change. done(thing) runs once the hub has it.
  S.edit = (thing, done, focus) => {
    const t = thing || { name: '', placeId: null, warranty: null, boughtOn: null, price: null, shop: '', maker: '', model: '', serial: '', tags: [], note: '' };
    const ids = { thing: D.newId(), place: D.newId() }; // the same ones at every try, so a second press makes nothing twice
    const d = sheet(thing ? 'Change it' : 'Add a thing');
    const form = el('form', 'tform'), F = {}, errors = {};
    form.noValidate = true;
    const field = (key, label, input, wide) => {
      const box = el('label', 'field' + (wide ? ' wide' : '')), bad = el('small', 'bad');
      bad.setAttribute('role', 'alert');
      input.name = key;
      box.append(el('span', null, label), input, bad);
      F[key] = input;
      errors[key] = bad;
      form.append(box);
      return box;
    };
    const text = (value, max) => Object.assign(el('input'), { type: 'text', value, maxLength: max, autocomplete: 'off' });
    const date = value => Object.assign(el('input'), { type: 'date', value: value || '', max: '9999-12-31' });

    field('name', 'What is it?', text(t.name, 80), true);
    const place = el('select');
    options(place, 'Nowhere yet', t.placeId);
    place.append(new Option('New place…', '+'));
    place.value = t.placeId || '';
    field('placeId', 'Where does it live?', place, true);
    const inside = el('select');
    options(inside, 'Not in a room');
    const fresh = [field('newPlace', 'Name of the new place', text('', 40)), field('inside', 'Inside', inside)];
    const warranty = el('select');
    warranty.append(new Option('None', ''), new Option('Until a day', 'day'), new Option('Lifetime', 'lifetime'));
    warranty.value = !t.warranty ? '' : t.warranty === 'lifetime' ? 'lifetime' : 'day';
    field('warranty', 'Warranty', warranty);
    const until = field('until', 'Warranty until', date(warranty.value === 'day' ? t.warranty : ''));
    const follow = () => { fresh.forEach(f => { f.hidden = place.value !== '+'; }); until.hidden = warranty.value !== 'day'; };
    place.addEventListener('change', follow);
    warranty.addEventListener('change', follow);
    follow();
    field('boughtOn', 'Bought on', date(t.boughtOn));
    field('price', 'Price', Object.assign(text(t.price === null ? '' : (t.price / 100).toFixed(2), 14), { inputMode: 'decimal' }));
    for (const k of ['shop', 'maker', 'model', 'serial']) field(k, LABEL[k], text(t[k], 80));
    field('tags', 'Tags, with commas between', text(t.tags.join(', '), 700), true);
    field('note', 'Note', Object.assign(el('textarea'), { value: t.note, maxLength: 2000, rows: 3 }), true);

    const problem = el('p', 'bad wide');
    problem.setAttribute('role', 'alert');
    const save = button('Save', null, 'primary');
    save.type = 'submit';
    form.append(problem, actions(save, button('Cancel', () => d.close())));

    function wrong(key, words) {
      errors[key].textContent = words;
      F[key].focus();
      return null;
    }
    function read() {
      for (const e of Object.values(errors)) e.textContent = '';
      problem.textContent = '';
      const price = S.cents(F.price.value), tags = [], seen = new Set();
      for (const tag of F.tags.value.split(',').map(x => R.clean(x)).filter(Boolean)) if (!seen.has(R.normalize(tag))) { seen.add(R.normalize(tag)); tags.push(tag); }
      if (!R.clean(F.name.value)) return wrong('name', 'Give it a name.');
      if (place.value === '+' && !R.clean(F.newPlace.value)) return wrong('newPlace', 'Give the place a name.');
      if (warranty.value === 'day' && !F.until.value) return wrong('until', 'Choose the last day.');
      if (F.boughtOn.validity.badInput) return wrong('boughtOn', 'This is not a day.');
      if (price === undefined) return wrong('price', 'Write it like 1849 or 1849.50.');
      if (tags.length > 20 || tags.some(x => [...x].length > 30)) return wrong('tags', 'At most 20 tags of 30 letters each.');
      return { name: R.clean(F.name.value), placeId: place.value === '+' ? '+' : place.value || null, warranty: warranty.value === 'day' ? F.until.value : warranty.value || null,
        boughtOn: F.boughtOn.value || null, price, shop: R.clean(F.shop.value), maker: R.clean(F.maker.value), model: R.clean(F.model.value), serial: R.clean(F.serial.value),
        tags, note: R.clean(F.note.value, true) };
    }
    form.addEventListener('input', e => { if (errors[e.target.name]) errors[e.target.name].textContent = ''; });
    form.addEventListener('submit', async e => {
      e.preventDefault();
      const fields = read();
      if (!fields || save.disabled) return;
      save.disabled = true;
      try {
        if (fields.placeId === '+') fields.placeId = await D.place(ids.place, R.clean(F.newPlace.value), inside.value || null);
        const set = thing && D.touched(thing, fields);
        const got = !thing ? await D.add(ids.thing, fields, S.clash) : Object.keys(set).length ? await D.change(thing, set, S.clash) : thing;
        if (!got) return; // both versions were shown and the person went back to the sheet
        d.close();
        done(got);
      } catch (err) {
        const key = err.field === 'warranty' ? 'until' : err.field;
        if (errors[key] && !F[key].closest('.field').hidden) wrong(key, key === 'inside' ? 'Places go five deep at most.' : 'The hub did not take this.');
        else problem.textContent = err.message;
      } finally { save.disabled = false; }
    });
    d.append(form);
    d.showModal();
    F[focus || 'name'].focus();
  };

  // What a field says, for the sheet that shows both.
  const say = (k, v) => k === 'placeId' ? R.placeWords(v, D.places) || 'Nowhere yet' : k === 'removed' ? (v ? 'Removed' : 'Not removed') : k === 'price' && v !== null ? S.money(v)
    : k === 'files' ? 'Papers as they are' : k === 'tags' ? v.join(', ') || 'None' : !v ? 'Nothing' : /^\d{4}-\d\d-\d\d$/.test(v) ? R.day(v) : v === 'lifetime' ? 'Lifetime' : String(v);

  // clash shows both versions of each field that changed elsewhere, and gives the set to send: the person's own where that is picked. Esc: null.
  S.clash = (fields, set, now) => new Promise(ok => {
    const d = sheet('It changed somewhere else too');
    const form = el('form', 'tform');
    form.append(el('p', 'wide', 'Another device changed the same thing in the meantime. Choose what stays.'));
    for (const k of fields) {
      const box = el('fieldset', 'both wide');
      box.append(el('legend', null, LABEL[k] || k));
      for (const [who, v] of [['mine', set[k]], ['theirs', now[k]]]) {
        const line = el('label'), radio = Object.assign(el('input'), { type: 'radio', name: k, value: who, checked: who === 'mine' });
        line.append(radio, el('span', null, (who === 'mine' ? 'Yours: ' : 'The other: ') + say(k, v)));
        box.append(line);
      }
      form.append(box);
    }
    const save = button('Save', null, 'primary');
    save.type = 'submit';
    form.append(actions(save, button('Back', () => d.close())));
    let out = null;
    form.addEventListener('submit', e => {
      e.preventDefault();
      const picks = new FormData(form);
      out = Object.fromEntries(Object.entries(set).filter(([k]) => picks.get(k) !== 'theirs'));
      d.close();
    });
    d.addEventListener('close', () => ok(out));
    d.append(form);
    d.showModal();
  });

  // kind asks what a file is. The likely answer has the focus, so Enter is enough. Esc: null, and the file isn't added.
  S.kind = (thing, file) => new Promise(ok => {
    const pdf = D.isPdf(file), name = R.normalize(file.name);
    const guess = /manual|guide|instruction/.test(name) ? 'manual' : /receipt|invoice|order|bill/.test(name) || pdf || D.photo(thing) ? 'receipt' : 'photo';
    const d = sheet('What is this file?', 'small');
    let out = null;
    d.append(el('p', 'fname', file.name), el('p', 'muted', 'It goes with ' + thing.name + '.'));
    const row = el('div', 'kinds');
    for (const k of Object.keys(KINDS)) if (!(pdf && k === 'photo')) row.append(Object.assign(button(KINDS[k], () => { out = k; d.close(); }, k === guess ? 'primary' : ''), { value: k }));
    d.append(row, actions(button("Don't add it", () => d.close(), 'quiet')));
    d.addEventListener('close', () => ok(out));
    d.showModal();
    row.querySelector('.primary').focus();
  });

  // picture shows one file of a thing in full.
  S.picture = async (thing, file) => {
    const url = URL.createObjectURL(await D.blob(thing, file.sha256));
    const d = sheet(file.kind === 'photo' ? thing.name : KINDS[file.kind], 'full');
    d.append(Object.assign(el('img'), { src: url, alt: file.name }), actions(button('Close', () => d.close())));
    d.addEventListener('close', () => URL.revokeObjectURL(url));
    d.showModal();
  };
})();
