// WB1b: the one navigation shared by every hub web page. A rail on the left when the page is 720 px or wider,
// a bottom bar on a phone. Each page loads this file with one script tag and the script adds its own styles and links.
// Current page: aria-current="page". Targets are 56 px.
(function () {
  if (document.querySelector('nav.tt-nav')) return;
  // AV8: the Utilties app shows a hub page inside its own window (?embed=1): its header, rail and search belong to the app, so none is drawn here.
  if (new URLSearchParams(location.search).get('embed') === '1') {
    const hide = document.createElement('style');
    hide.textContent = 'header.bar,header.top,.rn-wordmark{display:none!important}body{padding-top:0!important}main{padding-top:16px!important}';
    document.head.append(hide);
    return;
  }
  const PAGES = [
    { href: '/', label: 'Now' },
    { href: '/routines/', label: 'Routines' },
    { href: '/inbox/', label: 'Inbox' },
    { href: '/boards/', label: 'Boards' },
    { href: '/home/', label: 'House' },
  ];
  const css = document.createElement('link'); // UX5: the shell look lives in /shell.css
  css.rel = 'stylesheet';
  css.href = '/shell.css';
  document.head.append(css);

  const here = location.pathname.replace(/index\.html$/, '');
  const nav = document.createElement('nav');
  nav.className = 'tt-nav';
  nav.setAttribute('aria-label', 'Hub pages');
  const logo = document.createElement('div'); // the helmet and wordmark of board 4, drawn from the Ronin helmet roles
  logo.className = 'tt-logo';
  logo.innerHTML = '<svg width="20" height="19" viewBox="-40 -40 80 76" aria-hidden="true"><path d="M-34 10 L-34 -14 L0 -36 L34 -14 L34 10 L18 30 L-18 30Z" fill="var(--rn-helmet-fill)" stroke="var(--rn-helmet-stroke)" stroke-width="5" stroke-linejoin="round"/><path d="M-24 -2 L0 8 L24 -2 L20 8 L0 16 L-20 8Z" fill="var(--rn-helmet-visor)"/></svg><span>TUDITEK <b>HUB</b></span>';
  nav.append(logo);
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
