// The refresh banner (BD5c): a board with a refresh script says when its script last updated it, why the last run
// failed, and offers Refresh now. Rule 9 (refreshState) of contract/boards is the one copy here. Loaded after paste.js;
// attaches window.BK.refreshBanner (page.js draws it). Talks only to POST /v1/boards/{id}/refresh.
(function () {
  const { api, el, button, ago } = window.BK;

  // contract/boards rule 9: none (no refresh), never (no run yet), running, failed, stale or ok.
  function refreshState(board, status, now) {
    if (!board.refresh) return 'none';
    if (!status || !status.lastRunAt) return 'never';
    if (status.running) return 'running';
    if (!status.ok) return 'failed';
    if (now - status.lastOkAt > 2 * board.refresh.everyMinutes * 60000) return 'stale';
    return 'ok';
  }

  // The hub answers 202 when the run starts, 409 when one is already going, 422 when there is no script.
  async function refreshNow(board) {
    try {
      await api(`/v1/boards/${encodeURIComponent(board.id)}/refresh`, { method: 'POST' });
    } catch (err) {
      window.BK.alertBox(err.status === 409 ? 'It is already updating.' : err.status === 422 ? 'This board has no refresh script.' : 'Could not refresh. ' + err.message);
      return;
    }
    window.BK.openBoard(board.id);
  }

  // The banner for a board, or null when it has no refresh script. The words are the hub's, set as text only.
  function refreshBanner(board, status) {
    const state = refreshState(board, status, Date.now());
    if (state === 'none') return null;
    const every = board.refresh.everyMinutes >= 1440 ? 'day' : board.refresh.everyMinutes + ' min';
    const lastOk = status && status.lastOkAt ? ago(status.lastOkAt) : null;
    const words = {
      failed: () => `Refresh failed ${ago(status.lastRunAt)}. ${status.detail || ''}` + (lastOk ? ` Rows show the last good copy, from ${lastOk}.` : ''),
      stale: () => `Last good update ${lastOk}.`,
      running: () => 'Updating now…',
      never: () => `Not updated yet. Its script runs every ${every}.`,
      ok: () => `Updated ${lastOk} by its script, every ${every}.`,
    }[state]();
    const bad = state === 'failed' || state === 'stale';
    const banner = el('div', bad ? 'banner bad' : 'banner');
    const btn = button('Refresh now', () => refreshNow(board), bad ? 'go' : '');
    btn.disabled = state === 'running';
    banner.append(el('span', 'grow', words), btn);
    return banner;
  }

  window.BK.refreshBanner = refreshBanner;
  window.BK.refreshState = refreshState;
})();
