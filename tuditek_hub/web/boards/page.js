// Full-screen page boards (BD5c): a board of kind page opens full screen, with its refresh banner above its own page
// and a Back button to the list. Wraps window.BK.openBoard (table.js); a data board goes to the table as before.
// Loaded last, after refresh.js. The page is the hub's own file at /boards/{slug}/ (contract/boards "Custom pages").
(function () {
  const { api, el, button, crumbs, show$, loadingAfterHalfSecond } = window.BK;
  const openTable = window.BK.openBoard;

  // The same policy as the response header of /boards/{slug}/ (contract/boards "Custom pages"). srcdoc ignores that
  // header, so the policy goes into the frame document itself, as a meta tag before any script. frame-ancestors is
  // ignored in a meta tag; the sandbox covers that part.
  const CSP_PAGE = "default-src 'self'; img-src 'self' https: data:; style-src 'self' 'unsafe-inline'; " +
    "script-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'self'";
  const CSP_META = `<meta http-equiv="Content-Security-Policy" content="${CSP_PAGE}">`;

  function withCsp(html) {
    const head = html.match(/<head(\s[^>]*)?>/i); // not <header>, which is a different tag
    if (head) return html.replace(head[0], head[0] + CSP_META);
    const doctype = html.match(/^\s*<!doctype[^>]*>/i);
    return doctype ? doctype[0] + CSP_META + html.slice(doctype[0].length) : CSP_META + html;
  }

  // The page is served behind the device key, and a frame cannot send it, so the page is fetched with the key and
  // put in the frame as its own document (sandboxed: scripts run, but no access to this page or its key).
  async function pageHtml(slug) {
    const res = await fetch(`/boards/${encodeURIComponent(slug)}/`, { headers: { Authorization: 'Bearer ' + (localStorage.getItem('hubKey') || '') } });
    if (!res.ok) {
      const err = new Error((await res.text()).trim() || res.statusText);
      err.status = res.status;
      throw err;
    }
    return withCsp(await res.text());
  }

  // The frame holds no key, so this screen sends it the board: GET /v1/boards/{id} by postMessage, once the frame
  // loads and again after each change batch that touches the board. The frame's messages are ignored (contract/boards).
  // The origin is opaque (sandboxed), so the target origin is '*'; only the frame's own page receives it.
  async function sendBoard(frame, id) {
    const data = await api('/v1/boards/' + encodeURIComponent(id));
    frame.contentWindow.postMessage({ type: 'tt-board', board: data.board, columns: data.columns, rows: data.rows, status: data.status }, '*');
    return data;
  }

  // Polls the change log from the last seq seen; stops when the frame leaves the screen. A failed poll is retried.
  // A board_status change for this board (a refresh started, ended or failed) also redraws the banner through onStatus.
  function watch(frame, id, seq, onStatus) {
    let busy = false;
    const timer = setInterval(async () => {
      if (busy) return;
      if (!frame.isConnected) return clearInterval(timer);
      busy = true;
      try {
        const out = await api('/v1/changes?since=' + seq);
        const statusChanged = out.changes.some(c => c.table === 'board_status' && c.id === id);
        const touched = statusChanged || out.changes.some(c => (c.table === 'boards' && c.id === id) || ((c.table === 'board_rows' || c.table === 'board_columns') && c.data && c.data.boardId === id));
        if (touched) {
          const data = await sendBoard(frame, id);
          if (statusChanged) onStatus(data);
        }
        seq = out.seq; // advanced only once the send worked, so a failed send is retried from the same seq
      } catch (err) { /* retried on the next tick */ } finally {
        busy = false;
      }
    }, 4000);
  }

  async function pageScreen(board, status, seq) {
    crumbs([{ text: 'Boards', href: '#/' }, { text: board.name }]);
    const head = el('div', 'tools');
    head.append(button('Back', () => { location.hash = '#/'; }, 'ghost'), el('h2', 'grow', board.name), el('span', 'tag', 'Page'));
    const body = el('div');
    body.append(head);
    // The banner sits in its own slot, so a status change can redraw it in place.
    const slot = el('div');
    const showBanner = (b, st) => { const banner = window.BK.refreshBanner(b, st); slot.replaceChildren(...(banner ? [banner] : [])); };
    showBanner(board, status);
    body.append(slot);
    const frame = el('iframe');
    frame.title = board.name;
    frame.setAttribute('sandbox', 'allow-scripts');
    frame.style.cssText = 'width:100%;min-height:70vh;border:1px solid var(--rn-edge);border-radius:var(--rn-radius-panel);background:#0b0f10;box-sizing:border-box';
    body.append(frame);
    show$(body);
    frame.addEventListener('load', () => sendBoard(frame, board.id).catch(() => { /* the next change batch sends it */ }));
    try {
      frame.srcdoc = await pageHtml(board.slug);
      watch(frame, board.id, seq, data => showBanner(data.board, data.status));
    } catch (err) {
      frame.remove();
      body.append(window.BK.errorBanner(err, () => window.BK.openBoard(board.id)));
    }
  }

  window.BK.openBoard = async function (id) {
    const stop = loadingAfterHalfSecond();
    let data, seq;
    try {
      // The newest change seq is read before the board, so a refresh that starts or ends after the board was read is
      // seen by the poll (the run on open can finish before the page is drawn).
      seq = (await api('/v1/changes?since=' + Number.MAX_SAFE_INTEGER)).seq;
      data = await api('/v1/boards/' + encodeURIComponent(id));
    } catch (err) {
      stop();
      return openTable(id); // the table screen shows its own not-found and error words
    }
    stop();
    if (data.board.kind !== 'page') {
      await openTable(id);
      const banner = window.BK.refreshBanner(data.board, data.status);
      if (banner) document.getElementById('app').prepend(banner);
      return;
    }
    await pageScreen(data.board, data.status, seq);
  };
})();
