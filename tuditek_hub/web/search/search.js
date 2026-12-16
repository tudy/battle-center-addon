// SR2: the one search box in the web header. It draws GET /v1/search (contract/search/README.md); the hub does the
// matching. Every text from the hub goes in through textContent, so hostile text stays text. Loaded by the shared
// navigation (web/ronin/nav.js), so each page gets it with no extra tag. Ctrl+K puts the cursor in the box.
(function () {
  if (document.getElementById('tt-search')) return;
  const KEY = 'hubKey';
  const LABEL = { tasks: 'Tasks', routines: 'Routines', boards: 'Boards', notes: 'Notes', inbox: 'Messages', log: 'Log' };
  const HINT = 'Search tasks, routines, boards, notes, messages and the Log.';
  const CSS = `
#tt-search{padding:12px 18px;border-bottom:1px solid var(--rn-edge,#252D30);background:var(--rn-void,#000)}
#tt-search .ts-bar{display:flex;align-items:center;gap:14px}
#tt-search .mark{font:700 20px/1 var(--rn-font-display,system-ui,sans-serif);letter-spacing:.5px;color:var(--rn-text,#eee);white-space:nowrap}
#tt-search .mark b{color:var(--rn-accent,#17B886)}
#tt-search .sbox{flex:1;display:flex;align-items:center;gap:10px;max-width:560px;min-height:56px;padding:0 14px;
  background:var(--rn-raised,#0D1112);border:1px solid var(--rn-edge,#252D30);border-radius:8px}
#tt-search .sbox:focus-within{border-color:var(--rn-accent,#17B886)}
#tt-search input{flex:1;min-width:0;min-height:54px;background:none;border:0;color:var(--rn-text,#eee);
  font:400 18px/1.3 var(--rn-font-body,system-ui,sans-serif);outline:none}
#tt-search kbd{font:600 14px/1 var(--rn-font-mono,monospace);color:var(--rn-text-muted,#9aa6a9);
  border:1px solid var(--rn-edge,#252D30);border-radius:6px;padding:6px 8px}
#tt-search .res{padding:10px 0 4px;display:flex;flex-direction:column;gap:14px;max-width:720px}
#tt-search .msg{margin:0;padding:8px 4px;font-size:18px;color:var(--rn-text-muted,#9aa6a9)}
#tt-search .grp h3{display:flex;justify-content:space-between;margin:0;padding-bottom:4px;font:600 16px/1.3 var(--rn-font-body,system-ui,sans-serif);
  color:var(--rn-text-muted,#9aa6a9);border-bottom:1px solid var(--rn-edge,#252D30)}
#tt-search .hit{display:block;width:100%;min-height:56px;text-align:left;background:none;border:0;
  border-bottom:1px solid var(--rn-edge,#252D30);padding:10px 4px;color:var(--rn-text,#eee);font:400 18px/1.3 var(--rn-font-body,system-ui,sans-serif);cursor:pointer}
#tt-search .hit:hover,#tt-search .hit[aria-selected=true]{background:var(--rn-select,#0A3326)}
#tt-search .hit:focus-visible{outline:2px solid var(--rn-accent,#17B886);outline-offset:-2px}
#tt-search .hit b{font-weight:600;display:block;overflow-wrap:anywhere}
#tt-search .hit mark{background:none;color:var(--rn-accent,#17B886);font-weight:700}
#tt-search .hit small{display:block;font-size:15px;color:var(--rn-text-muted,#9aa6a9);overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
@media (max-width:719px){#tt-search .mark,#tt-search kbd{display:none}#tt-search .sbox{min-width:0}}`;

  const norm = s => String(s == null ? '' : s).normalize('NFKD').replace(/[̀-ͯ]/g, '').toLowerCase().replace(/\s+/g, ' ').trim();
  // The same tokens the hub makes: first 200 characters, normalized, split on what is not a letter or digit, at most 8.
  const tokens = q => norm(String(q).slice(0, 200)).split(/[^\p{L}\p{N}]+/u).filter(Boolean).slice(0, 8);
  const el = (tag, cls, text) => { const e = document.createElement(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; };

  // Writes text with each word that starts with a query token wrapped in <mark>. Plain text nodes only.
  function marked(text, toks) {
    const frag = document.createDocumentFragment();
    for (const part of String(text || '').split(/([^\p{L}\p{N}]+)/u)) {
      if (!part) continue;
      const hit = /^[\p{L}\p{N}]/u.test(part) && toks.some(t => norm(part).startsWith(t));
      frag.append(hit ? el('mark', null, part) : part);
    }
    return frag;
  }

  const header = el('div');
  header.id = 'tt-search';
  header.setAttribute('role', 'search');
  const bar = el('div', 'ts-bar');
  const brand = el('span', 'mark', 'TUDI');
  brand.append(el('b', null, 'TEK'));
  const box = el('label', 'sbox');
  const glyph = el('span', null, '⌕');
  glyph.setAttribute('aria-hidden', 'true');
  const input = el('input');
  input.type = 'search';
  input.id = 'tt-search-input';
  input.setAttribute('aria-label', 'Search everything');
  input.autocomplete = 'off';
  input.setAttribute('enterkeyhint', 'search');
  const kbd = el('kbd', null, 'Ctrl K');
  kbd.setAttribute('aria-hidden', 'true');
  box.append(glyph, input, kbd);
  bar.append(brand, box);
  const res = el('div', 'res');
  res.setAttribute('aria-live', 'polite');
  header.append(bar, res);
  document.body.prepend(header);

  let seq = 0, timer = 0, groups = [], flat = [], active = -1, state = 'hint', note = '';

  function setState(s, text) { state = s; note = text || ''; render(); }

  async function run(q) {
    const mine = ++seq;
    if (!tokens(q).length) return setState('hint');
    setState('loading');
    try {
      const url = '/v1/search?' + new URLSearchParams({ q: String(q).slice(0, 200), include: 'inbox' });
      const r = await fetch(url, { headers: { Authorization: 'Bearer ' + (localStorage.getItem(KEY) || '') } });
      if (!r.ok) throw new Error('HTTP ' + r.status);
      const body = await r.json();
      if (mine !== seq) return;
      groups = body.groups || [];
      setState(groups.length ? 'results' : 'none');
    } catch (e) {
      if (mine !== seq) return;
      groups = [];
      setState('error');
    }
  }

  // Opens an item: only a path on this hub (starts with one slash) is followed.
  function open(item) {
    if (item && typeof item.open === 'string' && item.open.startsWith('/') && !item.open.startsWith('//')) location.href = item.open;
  }

  function render() {
    res.replaceChildren();
    res.removeAttribute('role');
    input.setAttribute('aria-expanded', 'false');
    flat = [];
    active = -1;
    const toks = tokens(input.value);
    if (state === 'hint') return res.append(el('p', 'msg', HINT));
    if (state === 'loading') return res.append(el('p', 'msg', 'Searching…'));
    if (state === 'error') return res.append(el('p', 'msg', 'Search is not reachable. Check the hub is running, then type again.'));
    if (state === 'none') return res.append(el('p', 'msg', 'Nothing for “' + input.value.trim().slice(0, 200) + '”'));
    for (const g of groups) {
      const sec = el('section', 'grp');
      const h = el('h3');
      h.append(el('span', null, LABEL[g.group] || g.group), el('span', null, String(g.total)));
      sec.append(h);
      for (const item of g.items || []) {
        const i = flat.length;
        const b = el('button', 'hit');
        b.type = 'button';
        b.id = 'tt-hit-' + i;
        b.setAttribute('role', 'option');
        b.setAttribute('aria-selected', 'false');
        b.append(el('b'));
        b.firstChild.append(marked(item.title, toks));
        if (item.subtitle) b.append(el('small', null, item.subtitle));
        b.addEventListener('click', () => open(item));
        flat.push(item);
        sec.append(b);
      }
      if (window.ttSearchMore) window.ttSearchMore(sec, g, { input, render });
      res.append(sec);
    }
    res.setAttribute('role', 'listbox');
    input.setAttribute('aria-expanded', 'true');
  }

  function select(i) {
    const old = document.getElementById('tt-hit-' + active);
    if (old) old.setAttribute('aria-selected', 'false');
    active = i;
    const now = document.getElementById('tt-hit-' + i);
    if (now) { now.setAttribute('aria-selected', 'true'); now.scrollIntoView({ block: 'nearest' }); input.setAttribute('aria-activedescendant', now.id); }
  }

  input.addEventListener('input', () => {
    clearTimeout(timer);
    timer = setTimeout(() => run(input.value), 150);
  });
  input.addEventListener('keydown', e => {
    if (e.key === 'ArrowDown' && flat.length) { e.preventDefault(); select(Math.min(active + 1, flat.length - 1)); }
    else if (e.key === 'ArrowUp' && flat.length) { e.preventDefault(); select(Math.max(active - 1, 0)); }
    else if (e.key === 'Enter') { e.preventDefault(); open(flat[active >= 0 ? active : 0]); }
    else if (e.key === 'Escape') {
      e.preventDefault();
      clearTimeout(timer);
      seq++;
      input.value = '';
      input.removeAttribute('aria-activedescendant');
      setState('hint');
    }
  });
  document.addEventListener('keydown', e => {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') { e.preventDefault(); input.focus(); input.select(); }
  });

  const style = document.createElement('style');
  style.textContent = CSS;
  document.head.append(style);
  document.head.append(Object.assign(document.createElement('script'), { src: '/search/more.js' }));
  render();
})();
