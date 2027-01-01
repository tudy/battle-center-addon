// The rules of contract/things this page needs, with the names they have there. tests/web/things.spec.js runs every case of
// contract/things/cases.json that belongs to them. Also loaded by the Now page, for its Things row.
(function (out) {
  const ROOMS = ['living', 'kitchen', 'bed', 'bath', 'office'];
  const normalize = s => String(s).normalize('NFKD').replace(/\p{M}/gu, '').toLowerCase().replace(/\s+/g, ' ').trim(); // contract/search rule 1
  const cmp = (a, b) => a < b ? -1 : a > b ? 1 : 0;
  const by = (...keys) => (a, b) => keys.reduce((r, k) => r || cmp(k(a), k(b)), 0);

  // 2
  function clean(s, lines) {
    const t = s.replace(/\r\n?/g, '\n').replace(/[\u0000-\u0008\u000b-\u001f\u007f\u200e\u200f\u202a-\u202e\u2066-\u2069]/g, '');
    return (lines ? t : t.replace(/\s+/g, ' ')).trim();
  }

  // 5 and 6. way: the place and those above it, outermost first
  function way(id, places) {
    const up = [];
    for (let p = places.find(x => x.id === id); p && !up.includes(p); p = places.find(x => x.id === p.parentId)) up.unshift(p);
    return up;
  }
  const placeWords = (id, places) => way(id, places).map(p => p.name).join(', ');
  function placeOrder(places) {
    const live = places.filter(p => !p.removed), rank = p => ROOMS.includes(p.id) ? ROOMS.indexOf(p.id) : 9;
    const walk = parent => live.filter(p => p.parentId === parent).sort(by(rank, p => normalize(p.name), p => p.id)).flatMap(p => [p.id, ...walk(p.id)]);
    return walk(null);
  }
  const byName = things => [...things].sort(by(t => normalize(t.name), t => t.id));

  // 8 and 9. days are calendar days, never hours
  const isDay = v => /^\d{4}-\d\d-\d\d$/.test(v || '');
  const daysLeft = (warranty, today) => isDay(warranty) ? (Date.parse(warranty) - Date.parse(today)) / 86400000 : null;
  const KIND = { warranty: 0, job: 1, lent: 2 };
  const needs = (things, today) => things.filter(t => !t.removed).flatMap(t => [
    ...(daysLeft(t.warranty, today) >= 0 && daysLeft(t.warranty, today) <= 30 && isDay(t.warranty) ? [{ kind: 'warranty', thingId: t.id, date: t.warranty }] : []),
    ...t.jobs.filter(j => j.next && j.next <= today).map(j => ({ kind: 'job', thingId: t.id, jobId: j.id, date: j.next })),
    ...(t.lent && t.lent.askOn && t.lent.askOn <= today ? [{ kind: 'lent', thingId: t.id, date: t.lent.askOn }] : []),
  ]).sort(by(e => e.date, e => KIND[e.kind], e => e.thingId, e => e.jobId || ''));

  // 13. one field of a thing in a form that can be compared; `like` names the files and their fields a change touches
  function part(k, v, like) {
    const plain = f => o => Object.fromEntries(f.map(n => [n, n === 'name' ? clean(o.name) : o[n]]));
    if (k === 'removed') v = !!v;
    else if (k === 'jobs') v = v.map(plain(['id', 'name', 'next', 'every']));
    else if (k === 'files') v = like.map(f => plain(Object.keys(f).sort())({ name: '', ...v.find(x => x.sha256 === f.sha256) }));
    else if (k === 'tags') v = v.map(t => clean(t));
    else if (k === 'lent' && v) v = [clean(v.to), v.since, v.askOn];
    else if (typeof v === 'string') v = clean(v, k === 'note');
    return JSON.stringify(v === undefined ? null : v);
  }
  const clash = (seen, set, now) => Object.keys(set).filter(k => {
    const is = part(k, now[k], set[k]);
    return is !== part(k, seen[k], set[k]) && is !== part(k, set[k], set[k]);
  });

  // What a person sees
  const MONTHS = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December'];
  const day = (d, short) => { const m = MONTHS[d.slice(5, 7) - 1]; return `${Number(d.slice(8))} ${short ? m.slice(0, 3) : m} ${d.slice(0, 4)}`; };
  const dayOf = date => [date.getFullYear(), String(date.getMonth() + 1).padStart(2, '0'), String(date.getDate()).padStart(2, '0')].join('-');
  const left = n => n < 0 ? 'Ended' : n === 0 ? 'Ends today' : n === 1 ? '1 day left' : `${n} days left`;
  function summary(things, today) { // the Boards row: "6 things, 1 warranty ends soon"
    const n = things.filter(t => !t.removed).length, due = needs(things, today);
    const one = { warranty: '1 warranty ends soon', job: '1 job is due', lent: '1 to ask back' };
    return `${n} ${n === 1 ? 'thing' : 'things'}` + (due.length ? ', ' + (due.length === 1 ? one[due[0].kind] : `${due.length} things need you`) : '');
  }

  Object.assign(out, { ROOMS, normalize, clean, way, placeWords, placeOrder, byName, daysLeft, needs, clash, day, dayOf, left, summary });
})(typeof module === 'object' ? module.exports : (window.ThingRules = {}));
