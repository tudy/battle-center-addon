// SR2b: "More {group} (n)" under a web search group whose total is above what is shown. It asks the hub for that one
// group (GET /v1/search with group and limit 50, contract/search) and repaints the box, so the arrows, Enter and Esc of
// SR2 work on the longer list. Text from the hub goes in through textContent only.
// shortcut: a group over 50 items shows its first 50 with no paging, upgrade with a cursor in contract/search.
(function () {
  const KEY = 'hubKey';
  const LABEL = { tasks: 'Tasks', things: 'Things', routines: 'Routines', boards: 'Boards', notes: 'Notes', inbox: 'Messages', log: 'Log', files: 'Files on the PC' };
  const CSS = `
#tt-search .more{display:block;width:100%;min-height:var(--ctl);text-align:left;background:none;border:0;border-radius:var(--rn-radius-control);padding:8px 12px;
  color:var(--rn-accent-text);font:500 var(--fs)/1.3 var(--rn-font-body);cursor:pointer}
#tt-search .more:hover{background:var(--rn-highlight)}
#tt-search .more:focus-visible{outline-offset:-2px}
#tt-search .more:disabled{color:var(--rn-text-muted);cursor:default}
#tt-search .more-note{margin:0;padding:8px 12px;color:var(--rn-text-muted)}`;

  const style = document.createElement('style');
  style.textContent = CSS;
  document.head.append(style);

  function note(sec, text) {
    const p = document.createElement('p');
    p.className = 'more-note';
    p.textContent = text;
    sec.append(p);
  }

  // Called by search.js for each group it draws. ctx is { input, render } from search.js.
  window.ttSearchMore = function (sec, g, ctx) {
    const label = LABEL[g.group] || g.group;
    if (g.noMore) return note(sec, 'No more ' + label);
    const shown = (g.items || []).length;
    if (!(g.total > shown)) return;
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'more';
    const text = 'More ' + label + ' (' + (g.total - shown) + ')';
    btn.textContent = text;
    btn.addEventListener('click', () => fetchAll(btn, sec, g, ctx, text));
    sec.append(btn);
  };

  async function fetchAll(btn, sec, g, ctx, text) {
    const q = ctx.input.value.slice(0, 200);
    const shown = g.items.length;
    btn.disabled = true;
    btn.textContent = 'Loading…';
    try {
      const url = '/v1/search?' + new URLSearchParams({ q, group: g.group, limit: '50', include: 'inbox' });
      const r = await fetch(url, { headers: { Authorization: 'Bearer ' + (localStorage.getItem(KEY) || '') } });
      if (!r.ok) throw new Error('HTTP ' + r.status);
      const body = await r.json();
      if (ctx.input.value.slice(0, 200) !== q) { btn.disabled = false; btn.textContent = text; return; }
      const got = (body.groups || []).find(x => x.group === g.group);
      const items = got ? got.items || [] : [];
      if (items.length > shown) { g.items = items; g.total = got.total; }
      else g.noMore = true;
      ctx.render();
      ctx.input.focus();
    } catch (e) {
      btn.disabled = false;
      btn.textContent = text;
      note(sec, 'Could not load more. Try again.');
    }
  }
})();
