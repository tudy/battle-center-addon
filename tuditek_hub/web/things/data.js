// Talks to /v1/things (contract/things/README.md) and keeps the newest list. Attaches window.ThingData.
(function () {
  const R = window.ThingRules, KEY = 'hubKey';
  const D = window.ThingData = { things: [], places: [], version: '' };

  // An id or the picture of a page on http:// can't use crypto.randomUUID: it needs https.
  D.newId = () => [...crypto.getRandomValues(new Uint8Array(16))].map(b => b.toString(16).padStart(2, '0')).join('');

  // call gives {status, body}; it throws only when the hub gave no usable answer, with words a person can read.
  async function call(method, path, body, headers) {
    const form = body instanceof FormData;
    let r;
    try {
      r = await fetch('/v1/things' + path, { method, cache: 'no-store', body: form ? body : body && JSON.stringify(body),
        headers: { Authorization: 'Bearer ' + (localStorage.getItem(KEY) || ''), ...(body && !form ? { 'Content-Type': 'application/json' } : {}), ...headers } });
    } catch (e) { throw new Error("Can't reach the hub. Nothing was changed here. Try again."); }
    if (r.status >= 500) throw new Error('The hub could not do that. Try again.');
    return { status: r.status, body: await r.json().catch(() => ({})) };
  }
  const WORDS = { 401: 'The hub did not accept this key.', 404: 'This thing is not on the hub any more.', 413: 'This file is too big. 20 MB is the most.', 415: 'Only pictures and PDF files can be kept, and a photo must be a picture.' };
  function refused(r) {
    const e = new Error(r.body.error === 'house' ? D.HOUSE : r.body.field === 'files' ? 'A thing can have 40 files. This one is full.' : WORDS[r.status] || 'The hub did not take this.');
    e.status = r.status;
    e.field = r.body.field;
    return e;
  }
  D.HOUSE = 'This device belongs to the house. Choose whose it is under Paired devices.';

  function keep(thing) {
    const i = D.things.findIndex(t => t.id === thing.id);
    if (i < 0) D.things.push(thing); else if (thing.v >= D.things[i].v) D.things[i] = thing;
    D.version = ''; // the list on the hub is newer than the one read last
    return thing;
  }

  // load reads the list; false: nothing changed since the last time.
  D.load = async () => {
    const r = await call('GET', '', null, D.version ? { 'If-None-Match': `"${D.version}"` } : {});
    if (r.status === 304) return false;
    if (r.status !== 200) throw refused(r);
    Object.assign(D, { things: r.body.things, places: r.body.places, version: r.body.version });
    return true;
  };

  // change sends only the fields in set. Changed elsewhere since: what doesn't clash goes again with the newer version; for the
  // rest `ask(fields, set, now)` gives the set to send, or null to stop (rule 13).
  D.change = async (seen, set, ask) => {
    for (let v = seen.v; ;) {
      const r = await call('PATCH', '/' + seen.id, { v, set });
      if (r.status === 200) return keep(r.body.thing);
      if (r.status !== 409) throw refused(r);
      const now = keep(r.body.thing), fields = R.clash(seen, set, now);
      if (fields.length) set = ask ? await ask(fields, set, now) : null;
      if (!set) return null;
      seen = now;
      v = now.v;
    }
  };

  // add: the same id again makes no second thing. It was stored by a try whose answer got lost: what was typed since is a change.
  D.add = async (id, fields, ask) => {
    const r = await call('PUT', '/' + id, fields);
    if (r.status === 201) return keep(r.body.thing);
    if (r.status !== 200) throw refused(r);
    return D.change(r.body.thing, D.touched(r.body.thing, fields), ask);
  };
  D.touched = (thing, fields) => Object.fromEntries(Object.entries(fields).filter(([k, v]) => JSON.stringify(v) !== JSON.stringify(thing[k])));

  // place gives the id of the place with this name there, made when there is none.
  D.place = async (id, name, parentId) => {
    const held = D.places.find(p => !p.removed && p.parentId === parentId && R.normalize(p.name) === R.normalize(name));
    if (held) return held.id;
    const r = await call('PUT', '/places/' + id, { name, parentId });
    if (r.status > 201) { const e = refused(r); e.field = r.body.field === 'parentId' ? 'inside' : 'newPlace'; throw e; }
    D.places.push(r.body.place);
    return id;
  };

  D.isPdf = file => file.type === 'application/pdf' || /\.pdf$/i.test(file.name);

  // upright: a picture the right way up, without what the camera wrote into it, at most 2,048 px on its long side.
  async function upright(file) {
    const pic = await createImageBitmap(file, { imageOrientation: 'from-image' }).catch(() => { throw new Error(`${file.name} could not be opened as a picture. Use JPEG, PNG or PDF.`); });
    const k = Math.min(1, 2048 / Math.max(pic.width, pic.height));
    const c = Object.assign(document.createElement('canvas'), { width: Math.max(1, Math.round(pic.width * k)), height: Math.max(1, Math.round(pic.height * k)) });
    const g = c.getContext('2d');
    g.fillStyle = 'white'; // clear parts of a PNG
    g.fillRect(0, 0, c.width, c.height);
    g.drawImage(pic, 0, 0, c.width, c.height);
    pic.close();
    return new Promise((ok, no) => c.toBlob(b => b ? ok(b) : no(new Error('This picture could not be made ready.')), 'image/jpeg', 0.88));
  }
  D.upload = async (thing, file, kind) => {
    if (D.isPdf(file) && file.size > 20 * 1024 * 1024) throw new Error(WORDS[413]);
    const form = new FormData();
    form.append('kind', kind);
    form.append('file', D.isPdf(file) ? file : await upright(file), file.name);
    const r = await call('POST', `/${thing.id}/files`, form);
    if (r.status > 201) throw refused(r);
    return keep(r.body.thing);
  };

  // A file needs the key, so a picture is fetched and shown from memory. The small ones are kept for as long as the page is open.
  D.blob = async (thing, sha, small) => {
    const r = await fetch(`/v1/things/${thing.id}/files/${sha}${small ? '?size=small' : ''}`, { headers: { Authorization: 'Bearer ' + (localStorage.getItem(KEY) || '') } });
    if (!r.ok) throw new Error('This file could not be read. Try again.');
    return r.blob();
  };
  const kept = new Map();
  D.small = (thing, sha) => {
    if (!kept.has(sha)) {
      const url = D.blob(thing, sha, true).then(URL.createObjectURL);
      url.catch(() => kept.delete(sha));
      kept.set(sha, url);
    }
    return kept.get(sha);
  };

  D.saveKey = key => localStorage.setItem(KEY, key);
  D.find = id => D.things.find(t => t.id === id);
  D.photo = t => t.files.filter(f => f.kind === 'photo' && !f.removed).at(-1);
  D.papers = t => t.files.filter(f => f.kind !== 'photo' && !f.removed);
})();
