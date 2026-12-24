// The web inbox: conversations newest first, one thread, older messages on request, a quick reply box and the
// important star. Reads GET /v1/inbox and GET /v1/inbox/{app}/{conversationId} (?before= pages back); sends through
// POST /v1/inbox/replies. The rules live in the hub; this page only shows them. Every message is written with
// textContent, so nothing another person sent can run.
(function () {
  const KEY = 'hubKey';
  const POLL_MS = 3000;
  const PAGE = 50;          // the hub returns 50 messages a page
  const MAX_CHARS = 1000;
  const DAY_MS = 86400000;
  const APP_NAME = { whatsapp: 'WhatsApp', gmessages: 'Messages' };
  const REPLY_TEXT = { queued: 'Waiting for the phone', sent: 'Sent', expired: 'Expired unsent after 10 min' };
  const STATE_TEXT = {
    loading: 'Loading messages…',
    error: "Can't reach the hub. Check the hub is running, then try again.",
    badKey: 'The hub did not accept this key.',
  };
  const $ = id => document.getElementById(id);
  const el = (tag, cls, text) => {
    const n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text !== undefined && text !== null) n.textContent = text;
    return n;
  };
  const button = (label, onClick, cls) => {
    const b = el('button', 'rn-btn' + (cls ? ' ' + cls : ''), label);
    b.type = 'button';
    b.addEventListener('click', onClick);
    return b;
  };
  const enc = encodeURIComponent;
  const convoPath = c => '/v1/inbox/' + enc(c.app) + '/' + enc(c.conversationId);
  const newKey = () => 'r-' + Date.now().toString(36) + Math.random().toString(36).slice(2, 9);
  const when = ms => new Date(ms).toLocaleString(undefined, { day: 'numeric', month: 'short', hour: 'numeric', minute: '2-digit' });
  const clock = ms => new Date(ms).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' });

  let convos = [];   // [{app, conversationId, conversationName, lastText, lastAt, unread, important, canReply}]
  let loadedAt = 0;  // when convos last came from the hub
  let open = null;   // the conversation on screen
  let msgs = [];     // its messages, oldest first, as many pages as the person has asked for
  let replies = [];  // its quick replies, from the newest fetch
  let hasOlder = false;
  let timer = null;  // polls a queued reply until the phone answers

  async function api(path, opts) {
    const headers = { Authorization: 'Bearer ' + (localStorage.getItem(KEY) || ''), 'Content-Type': 'application/json' };
    const res = await fetch(path, Object.assign({ headers }, opts || {}));
    if (res.status === 401) throw Object.assign(new Error('unauthorized'), { kind: 'badKey', status: 401 });
    if (!res.ok) throw Object.assign(new Error('HTTP ' + res.status), { status: res.status });
    return res.json();
  }

  function show(view, kind) {
    $('status').hidden = view !== 'status';
    $('list-view').hidden = view !== 'list';
    $('thread-view').hidden = view !== 'thread';
    if (view !== 'status') return;
    $('status-text').textContent = STATE_TEXT[kind];
    $('skel').hidden = kind !== 'loading';
    $('key-form').hidden = kind !== 'badKey';
    $('retry').hidden = kind !== 'error';
  }

  // ---- the list ----

  async function loadList() {
    clearTimeout(timer);
    if (!convos.length) show('status', 'loading');
    try {
      convos = await api('/v1/inbox');
      loadedAt = Date.now();
    } catch (e) {
      if (e.kind === 'badKey') return show('status', 'badKey');
      if (!convos.length) return show('status', 'error');
      // keep what we have on screen, with the time it was last read
      $('offline-text').textContent = 'Showing messages from ' + clock(loadedAt) + '.';
      $('offline').hidden = false;
      show('list');
      return renderList();
    }
    $('offline').hidden = true;
    show('list');
    renderList();
  }

  function renderList() {
    $('empty').hidden = convos.length > 0;
    const list = $('convos');
    list.replaceChildren();
    for (const c of convos) {
      const li = el('li', c.unread > 0 ? 'row new' : 'row');
      const btn = el('button', 'row-open');
      btn.type = 'button';
      btn.addEventListener('click', () => openThread(c));
      const name = el('span', 'row-name', c.conversationName || 'Chat');
      const preview = el('span', 'row-preview', (APP_NAME[c.app] || c.app) + ' · ' + (c.lastText || ''));
      btn.append(name, preview, el('span', 'meta', when(c.lastAt)));
      li.append(btn);
      if (c.unread > 0) li.append(el('span', 'badge', String(c.unread)));
      li.append(star(c, renderList));
      list.append(li);
    }
  }

  function star(c, after) {
    const b = button(c.important ? '★' : '☆', () => toggleImportant(c, after), 'quiet star');
    b.setAttribute('aria-pressed', String(!!c.important));
    b.setAttribute('aria-label', 'Important');
    return b;
  }

  async function toggleImportant(c, after) {
    const next = !c.important;
    try {
      await api('/v1/inbox/people/' + enc(c.app) + '/' + enc(c.conversationId), { method: 'PUT', body: JSON.stringify({ important: next }) });
      c.important = next;
      after();
    } catch (e) {
      $('notice').textContent = 'Could not save the star. Try again.';
      $('notice').hidden = false;
    }
  }

  // ---- one thread ----

  async function openThread(c) {
    open = c;
    msgs = [];
    replies = [];
    $('thread-title').textContent = c.conversationName || 'Chat';
    $('thread-note').hidden = true;
    $('compose-status').textContent = '';
    show('thread');
    await loadThread();
  }

  async function loadThread() {
    clearTimeout(timer);
    try {
      const data = await api(convoPath(open));
      msgs = data.messages;
      replies = data.replies;
      hasOlder = msgs.length === PAGE;
    } catch (e) {
      return threadNote('Could not load this chat. Try again.');
    }
    render();
  }

  async function loadOlder() {
    try {
      const page = await api(convoPath(open) + '?before=' + msgs[0].postedAt);
      msgs = page.messages.concat(msgs);
      hasOlder = page.messages.length === PAGE;
    } catch (e) {
      return threadNote('Could not load older messages. Try again.');
    }
    render();
  }

  function threadNote(text) {
    $('thread-note').textContent = text;
    $('thread-note').hidden = false;
  }

  function render() {
    const list = $('messages');
    list.replaceChildren();
    if (hasOlder) {
      const older = el('li', 'older');
      older.append(button('Older messages', loadOlder));
      list.append(older);
    }
    const items = msgs.map(m => ({ at: m.postedAt, m }))
      .concat(replies.map(r => ({ at: r.createdAt, r })))
      .sort((a, b) => a.at - b.at);
    for (const it of items) list.append(it.m ? messageRow(it.m) : replyRow(it.r));
    if (items.length === 0) list.append(el('li', 'empty', 'No messages yet.'));
    list.lastElementChild?.scrollIntoView({ block: 'end' });

    const app = APP_NAME[open.app] || open.app;
    const lastIn = msgs.filter(m => !m.fromSelf).pop();
    const oldOne = lastIn && Date.now() - lastIn.postedAt > DAY_MS;
    $('compose').hidden = !open.canReply;
    $('answer-phone').hidden = open.canReply;
    $('answer-phone').textContent = oldOne
      ? 'Their last message is over a day old, so the phone can no longer reply. Open it in ' + app + '.'
      : 'This message has no reply box. Answer it on the phone in ' + app + '.';
    $('text').placeholder = 'Reply to ' + (open.conversationName || 'this chat');
    $('star-thread').textContent = open.important ? '★ Important' : '☆ Mark important';
    $('star-thread').setAttribute('aria-pressed', String(!!open.important));
    if (replies.some(r => r.status === 'queued')) timer = setTimeout(loadThread, POLL_MS);
  }

  function messageRow(m) {
    const li = el('li', 'msg' + (m.fromSelf ? ' me' : ''));
    if (!m.fromSelf) li.append(el('span', 'who', m.sender || m.conversationName || 'Chat'));
    li.append(document.createTextNode(m.text));
    if (m.redacted) li.append(document.createTextNode(' '), el('span', 'hid', 'code hidden'));
    li.append(el('small', null, when(m.postedAt)));
    return li;
  }

  function replyRow(r) {
    const li = el('li', 'msg me');
    li.append(document.createTextNode(r.text));
    const label = r.status === 'failed'
      ? 'Not sent: open ' + (APP_NAME[open.app] || open.app)
      : REPLY_TEXT[r.status] || r.status;
    li.append(el('small', null, label + (r.detail ? ' · ' + r.detail : '')));
    return li;
  }

  async function send(e) {
    e.preventDefault();
    const text = $('text').value.trim();
    const status = $('compose-status');
    if (!text) return;
    if (text.length > MAX_CHARS) {
      status.textContent = 'Too long: 1000 characters at most.';
      return;
    }
    $('send').disabled = true;
    status.textContent = '';
    try {
      await api('/v1/inbox/replies', { method: 'POST', body: JSON.stringify({ app: open.app, conversationId: open.conversationId, text, key: newKey() }) });
      $('text').value = '';
      await loadThread();
    } catch (err) {
      if (err.status === 409) {
        open.canReply = false;
        await loadThread();
      } else {
        status.textContent = err.status === 429 ? 'Too many replies to this chat. Try later.' : 'Not sent to the hub. Your text is still here; try again.';
      }
    } finally {
      $('send').disabled = false;
    }
  }

  $('text').addEventListener('keydown', e => {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      $('compose').requestSubmit();
    }
  });
  $('compose').addEventListener('submit', send);
  $('back').addEventListener('click', () => { clearTimeout(timer); loadList(); });
  $('star-thread').addEventListener('click', () => toggleImportant(open, loadThread));
  $('key-form').addEventListener('submit', e => {
    e.preventDefault();
    localStorage.setItem(KEY, $('key-input').value.trim());
    loadList();
  });
  $('retry').addEventListener('click', loadList);
  $('offline-retry').addEventListener('click', loadList);
  loadList();
})();
