// FN12: marks a page that Utilties shows inside its own window (?embed=1) before anything is drawn, so shell.css can give it that window's sizes.
if (new URLSearchParams(location.search).get('embed') === '1') document.documentElement.classList.add('embed');
