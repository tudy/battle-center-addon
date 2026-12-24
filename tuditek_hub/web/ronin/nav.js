// WB1b: the one navigation shared by every hub web page. A rail on the left when the page is 720 px or wider,
// a bottom bar on a phone. Each page loads this file with one script tag; the look is in /shell.css.
// Current page: aria-current="page". Targets are 56 px.
(function () {
  if (document.querySelector('nav.tt-nav')) return;
  motions();
  // AV8: inside Utilties (?embed=1, marked by embed.js) the header, rail and search belong to the app, so none is drawn here.
  if (document.documentElement.classList.contains('embed')) return;
  const PAGES = [
    { href: '/', label: 'Now' },
    { href: '/routines/', label: 'Routines' },
    { href: '/inbox/', label: 'Inbox' },
    { href: '/boards/', label: 'Boards' },
    { href: '/home/', label: 'House' },
  ];
  const here = location.pathname.replace(/index\.html$/, '');
  const nav = document.createElement('nav');
  nav.className = 'tt-nav';
  nav.setAttribute('aria-label', 'Hub pages');
  const logo = document.createElement('div'); // the helmet and the app's name, as in every Utilties title bar, drawn from the Ronin helmet roles
  logo.className = 'tt-logo';
  logo.innerHTML = '<svg width="20" height="19" viewBox="-40 -40 80 76" aria-hidden="true"><path d="M-34 10 L-34 -14 L0 -36 L34 -14 L34 10 L18 30 L-18 30Z" fill="var(--rn-helmet-fill)" stroke="var(--rn-helmet-stroke)" stroke-width="5" stroke-linejoin="round"/><path d="M-24 -2 L0 8 L24 -2 L20 8 L0 16 L-20 8Z" fill="var(--rn-helmet-visor)"/></svg><span>Hub</span>';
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

  // FN12: two of the seven motions of Utilties docs/mockups/finish-2026-12/README.md. Each plays once for one press; times are
  // Ronin's, which are 0 ms under reduced motion. ttSlide(from, now): the picked mark of a row of choices slides from where it was.
  function motions() {
    const play = (node, name, frames, opts) => {
      const css = getComputedStyle(document.documentElement);
      const duration = parseFloat(css.getPropertyValue(`--rn-motion-${name}-ms`)) || 0;
      return duration ? node.animate(frames, { duration, easing: css.getPropertyValue(`--rn-motion-${name}-ease`).trim(), id: 'tt-' + name, ...opts }) : null;
    };
    document.addEventListener('click', e => {
      const b = e.target.closest('.rn-btn:is(.primary,.go)');
      if (!b || b.querySelector('.tt-sweep')) return;
      const layer = document.createElement('span');
      layer.className = 'tt-sweep';
      layer.append(document.createElement('i'));
      b.prepend(layer);
      const a = play(layer.firstChild, 'sweep', [{ transform: 'translateX(-110%)' }, { transform: 'translateX(110%)' }]);
      if (a) a.onfinish = a.oncancel = () => layer.remove(); else layer.remove();
    }, true);
    window.ttSlide = (from, now) => {
      const to = now && now.getBoundingClientRect();
      if (!from || !to || !to.width) return;
      play(now, 'slide', [{ transform: `translateX(${from.left + from.width / 2 - to.left - to.width / 2}px) scaleX(${from.width / to.width})` }, { transform: 'none' }], { pseudoElement: '::before' });
    };
  }
})();
