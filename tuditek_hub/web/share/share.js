// The share page /share/{id}: one waiting share from the Share-in list. Title (else file name), text, subject and link
// as plain text; the link is never fetched or previewed. File sends the suggestion as it is; Dismiss drops it. Every
// string is written with textContent. Reads GET /v1/share?status=waiting, POST /v1/share/{id}/file and /dismiss, and
// GET /v1/files/{sha256} for a file or photo (with the key, so the photo is loaded as a blob). The rules live in the hub.
(function () {
  const KEY = 'hubKey';
  const INLINE = ['image/png', 'image/jpeg', 'image/webp', 'image/gif'];
  const KIND = { link: 'Link', text: 'Text', image: 'Photo', file: 'File' };
  const BOARD = { wishlist: 'Wishlist', packages: 'Packages' };
  const FILED = { task: 'a task', note: 'a note', board: 'a board row', torrent: 'a download', device: 'a download' };
  const $ = id => document.getElementById(id);
  const el = (tag, cls, text) => {
    const n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text !== undefined && text !== null) n.textContent = text;
    return n;
  };
  const id = decodeURIComponent(location.pathname.split('/')[2] || '');
  let share = null;

  async function raw(path, opts) {
    const headers = { Authorization: 'Bearer ' + (localStorage.getItem(KEY) || '') };
    if (opts && opts.body) headers['Content-Type'] = 'application/json';
    const res = await fetch(path, Object.assign({ headers }, opts || {}));
    if (res.status === 401) throw Object.assign(new Error('unauthorized'), { kind: 'badKey', status: 401 });
    if (!res.ok) throw Object.assign(new Error('HTTP ' + res.status), { status: res.status });
    return res;
  }
  const api = async (path, opts) => (await raw(path, opts)).json();

  function status(text) {
    $('status-text').textContent = text;
    $('status').hidden = false;
    $('share-view').hidden = true;
  }
  function notice(text) {
    $('notice').textContent = text;
    $('notice').hidden = false;
  }
  function placeOf(target) {
    if (!target) return '';
    if (target.type === 'task') return 'Tasks';
    if (target.type === 'note') return 'Notes';
    if (target.type === 'torrent') return 'Torrentz';
    return BOARD[target.board] || 'a board';
  }
  function firstLine(text) {
    return (text || '').replace(/https?:\/\/\S+/g, '').trim().split('\n')[0].slice(0, 80);
  }

  function render() {
    $('status').hidden = true;
    $('share-view').hidden = false;
    const s = share;
    const to = s.suggestion || {};
    const named = to.target && to.target.type === 'torrent' && to.fields && to.fields.name; // a magnet's own words say nothing
    const title = s.subject || s.fileName || named || firstLine(s.text) || 'Shared item';
    $('kind').textContent = KIND[s.kind] || 'Shared';
    $('share-title').textContent = title;
    document.title = title + ' · TudiTek hub';

    const hasText = !!s.text;
    $('body').hidden = !(hasText || s.subject || s.url);
    $('text').textContent = s.text || '';
    $('text').hidden = !hasText;
    $('text-label').hidden = !hasText;
    $('subject-label').hidden = !s.subject;
    $('subject').hidden = !s.subject;
    $('subject').textContent = s.subject || '';
    $('link-label').hidden = !s.url;
    $('link').hidden = !s.url;
    $('link').textContent = s.url || '';

    const sg = s.suggestion || {};
    $('place').textContent = placeOf(sg.target);
    $('why').textContent = sg.why || '';
    const dl = $('fields');
    dl.replaceChildren();
    for (const [k, v] of Object.entries(sg.fields || {})) {
      if (v === null || v === '') continue;
      dl.append(el('dt', null, k), el('dd', null, String(v)));
    }

    const canFile = s.status === 'waiting' || s.status === 'sent'; // sent, and nobody took it for a day
    $('file').hidden = !canFile;
    $('dismiss').hidden = !canFile;
    $('download').hidden = !s.fileRef;
    if (s.fileRef) loadFile();
  }

  // The hub serves files only with the key, so load them as blobs: a photo shows, a file downloads.
  async function fileBlob() {
    const sha = share.fileRef.replace(/^sha256:/, '');
    return (await raw('/v1/files/' + encodeURIComponent(sha))).blob();
  }

  async function loadFile() {
    if (!INLINE.includes(share.mime)) return;
    try {
      const url = URL.createObjectURL(await fileBlob());
      const img = el('img');
      img.alt = share.fileName || 'Shared photo';
      img.src = url;
      $('photo').replaceChildren(img);
      $('photo').hidden = false;
    } catch (e) {
      notice('Could not load the photo. Try again.');
    }
  }

  async function download() {
    try {
      const url = URL.createObjectURL(await fileBlob());
      const a = el('a');
      a.href = url;
      a.download = share.fileName || 'shared-file';
      document.body.append(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
    } catch (e) {
      notice('Could not download the file. Try again.');
    }
  }

  function settle(text) {
    $('file').disabled = true;
    $('dismiss').disabled = true;
    $('done').textContent = text;
    $('done').hidden = false;
  }

  async function file() {
    $('file').disabled = true;
    try {
      const sg = share.suggestion || {};
      const out = await api('/v1/share/' + encodeURIComponent(id) + '/file', {
        method: 'POST',
        body: JSON.stringify({ target: sg.target, fields: sg.fields || {} }),
      });
      const type = out.filedAs && out.filedAs.type;
      settle('Filed as ' + (FILED[type] || 'an item') + ' in ' + placeOf(sg.target) + '.');
    } catch (e) {
      $('file').disabled = false;
      notice(e.status === 409 ? 'This share was dismissed. It cannot be filed.' : 'Could not file this. Try again.');
    }
  }

  async function dismiss() {
    $('dismiss').disabled = true;
    try {
      await api('/v1/share/' + encodeURIComponent(id) + '/dismiss', { method: 'POST' });
      settle('Dismissed.');
    } catch (e) {
      $('dismiss').disabled = false;
      notice('Could not dismiss this. Try again.');
    }
  }

  async function load() {
    status('Loading the share…');
    try {
      const waiting = await api('/v1/share?status=waiting');
      share = waiting.find(s => s.id === id) || null;
    } catch (e) {
      if (e.kind === 'badKey') {
        $('key-form').hidden = false;
        return status('The hub did not accept this key.');
      }
      $('retry').hidden = false;
      return status("Can't reach the hub. Check the hub is running, then try again.");
    }
    if (!share) return status('This share is no longer waiting to file. It was filed or dismissed already.');
    render();
  }

  $('file').addEventListener('click', file);
  $('dismiss').addEventListener('click', dismiss);
  $('download').addEventListener('click', download);
  $('retry').addEventListener('click', load);
  $('key-form').addEventListener('submit', e => {
    e.preventDefault();
    localStorage.setItem(KEY, $('key-input').value.trim());
    $('key-form').hidden = true;
    load();
  });
  load();
})();
