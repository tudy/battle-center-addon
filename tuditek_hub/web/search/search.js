// SR2: the one search box in the web header. It draws GET /v1/search (contract/search/README.md); the hub does the
// matching. Every text from the hub goes in through textContent, so hostile text stays text. Loaded by the shared
// navigation (web/ronin/nav.js), so each page gets it with no extra tag. Ctrl+K puts the cursor in the box.
(function () {
  if (document.getElementById('tt-search')) return;
  const KEY = 'hubKey';
  const LABEL = { tasks: 'Tasks', things: 'Things', routines: 'Routines', boards: 'Boards', notes: 'Notes', shares: 'Shared', inbox: 'Messages', log: 'Log', files: 'Files on the PC' };
  const HINT = 'Search tasks, things, routines, boards, notes, messages and the Log.';
  const CSS = `
#tt-search{padding:20px 40px 0}
#tt-search .ts-bar{display:flex;align-items:center;gap:14px}
#tt-search .sbox{flex:1;display:flex;align-items:center;gap:10px;max-width:520px;min-height:36px;padding:0 12px;
  color:var(--rn-text-muted);background:var(--rn-field);border-radius:var(--rn-radius-control)}
#tt-search .sbox:focus-within{outline:2px solid var(--rn-accent-text)}
#tt-search input{flex:1;min-width:0;min-height:34px;padding:0;background:none;border:0;outline:none}
#tt-search kbd{font:400 14px/1 var(--rn-font-body);color:var(--rn-text-muted)}
#tt-search .res{padding:10px 0 4px;display:flex;flex-direction:column;gap:14px;max-width:720px}
#tt-search:not(:focus-within) .msg.hint{display:none} /* board 4 draws the bare box; the hint shows once the cursor is in it */
#tt-search .msg{margin:0;padding:8px 4px;color:var(--rn-text-muted)}
#tt-search .grp h3{display:flex;justify-content:space-between;margin:0;padding:0 12px 4px;font-size:var(--fs-2);font-weight:600;color:var(--rn-text-muted)}
#tt-search .hit{position:relative;display:block;width:100%;min-height:var(--ctl);text-align:left;background:none;border:0;border-radius:var(--rn-radius-control);
  padding:8px 12px;color:var(--rn-text);font:400 var(--fs)/1.3 var(--rn-font-body);cursor:pointer}
#tt-search .hit:hover{background:var(--rn-highlight)}
#tt-search .hit[aria-selected=true]{background:var(--picked)}
#tt-search .hit[aria-selected=true]::before{content:"";position:absolute;left:0;top:calc(50% - 8px);width:3px;height:16px;background:var(--rn-armor-mark)}
#tt-search .hit:focus-visible{outline-offset:-2px}
#tt-search .hit b{font-weight:500;display:block;overflow-wrap:anywhere}
#tt-search .hit mark{background:none;color:var(--rn-accent-text);font-weight:600}
#tt-search .hit small{display:block;font-size:var(--fs-3);color:var(--rn-text-muted);overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
@media (max-width:719px){#tt-search{padding:12px 16px 0}#tt-search kbd{display:none}#tt-search .sbox{min-width:0;min-height:56px}#tt-search input{min-height:54px;font-size:18px}}`;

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
  const box = el('label', 'sbox');
  const glyph = el('span');
  glyph.innerHTML = '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><circle cx="11" cy="11" r="7"/><path d="M20 20l-4-4"/></svg>';
  glyph.setAttribute('aria-hidden', 'true');
  const input = el('input');
  input.type = 'search';
  input.id = 'tt-search-input';
  input.setAttribute('aria-label', 'Search everything');
  input.placeholder = 'Search tasks, routines, boards and the log';
  input.autocomplete = 'off';
  input.setAttribute('enterkeyhint', 'search');
  const kbd = el('kbd', null, 'Ctrl K');
  kbd.setAttribute('aria-hidden', 'true');
  box.append(glyph, input, kbd);
  bar.append(box);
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
    if (state === 'hint') return res.append(el('p', 'msg hint', HINT));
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
  if (/^\/search\/(index\.html)?$/.test(location.pathname)) { // VF19: a page that is only the search; ?q= asks at once
    input.value = new URLSearchParams(location.search).get('q') || '';
    input.focus();
    if (input.value) run(input.value);
  }
})();
