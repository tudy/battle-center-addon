// WB1b: the one navigation shared by every hub web page. A rail on the left when the page is 720 px or wider,
// a bottom bar on a phone. Each page loads this file with one script tag and the script adds its own styles and links.
// Current page: aria-current="page". Targets are 56 px.
(function () {
  if (document.querySelector('nav.tt-nav')) return;
  const PAGES = [
    { href: '/', label: 'Now' },
    { href: '/routines/', label: 'Routines' },
    { href: '/inbox/', label: 'Inbox' },
    { href: '/home/', label: 'House' },
  ];
  const CSS = `
.tt-nav{position:fixed;z-index:20;display:flex;justify-content:space-around;gap:4px;left:0;right:0;bottom:0;
  padding:6px 8px calc(6px + env(safe-area-inset-bottom));background:var(--rn-raised,#0D1112);
  border-top:1px solid var(--rn-edge,#252D30)}
.tt-nav a{flex:1;display:flex;align-items:center;justify-content:center;min-height:56px;min-width:56px;padding:0 4px;
  border-radius:8px;color:var(--rn-text-muted,#9aa6a9);font:600 16px/1.2 var(--rn-font-body,system-ui,sans-serif);
  text-decoration:none;white-space:nowrap}
.tt-nav a[aria-current=page]{color:var(--rn-accent,#17B886);background:var(--rn-select,#0A3326)}
.tt-nav a:focus-visible{outline:2px solid var(--rn-accent,#17B886);outline-offset:2px}
body.tt-has-nav{padding-bottom:88px}
/* on a phone the undo bars of the House and Routines pages float above the bottom bar instead of under it */
@media (max-width:719px){body.tt-has-nav #toast,body.tt-has-nav .undo{bottom:96px}}
@media (min-width:720px){
  .tt-nav{top:0;right:auto;bottom:0;width:112px;flex-direction:column;justify-content:flex-start;padding:12px 8px;
    border-top:0;border-right:1px solid var(--rn-edge,#252D30)}
  .tt-nav a{flex:none;width:100%;min-height:56px}
  body.tt-has-nav{padding-bottom:0;padding-left:112px}
}`;
  const style = document.createElement('style');
  style.textContent = CSS;
  document.head.append(style);

  const here = location.pathname.replace(/index\.html$/, '');
  const nav = document.createElement('nav');
  nav.className = 'tt-nav';
  nav.setAttribute('aria-label', 'Hub pages');
  for (const p of PAGES) {
    const a = document.createElement('a');
    a.href = p.href;
    a.textContent = p.label;
    const on = p.href === '/' ? here === '/' : here.startsWith(p.href);
    if (on) a.setAttribute('aria-current', 'page');
    nav.append(a);
  }
  document.body.append(nav);
  document.body.classList.add('tt-has-nav');
  // SR2: the web header search box comes with the shared navigation, so every page gets it with one script tag
  const search = document.createElement('script');
  search.src = '/search/search.js';
  document.head.append(search);
})();
