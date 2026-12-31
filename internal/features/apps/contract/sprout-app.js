// Shared by verified static documents, the dynamic bridge and offline Chromium.
// The host supplies a validated swatch, never CSS or a script fragment.
;(() => {
  const root = document.documentElement;
  const {sproutAppNonce: nonce, accent: initial} = document.currentScript.dataset;
  const media = matchMedia('(prefers-color-scheme: dark)');
  const valid = value => typeof value === 'string' && /^#[0-9a-f]{6}$/i.test(value);
  let accent = valid(initial) ? initial.toLowerCase() : '';
  let theme = root.dataset.theme;
  // Match ChatTheme's light/dark swatches. Custom colours retain their hue.
  const swatches = {
    '#cce5ff': '#0073e8', '#000000': '#ffffff', '#e3dbd2': '#8e7056', '#b9dbff': '#0073e8',
    '#dcc5f2': '#9657d7', '#febae0': '#e40882', '#ffd9b7': '#c86a00', '#e1efc7': '#638c25'
  };
  const rgb = hex => [1,3,5].map(i => parseInt(hex.slice(i,i+2),16)/255);
  function darkColor(hex) {
    if (swatches[hex]) return swatches[hex];
    const channels = rgb(hex), hi = Math.max(...channels), delta = hi - Math.min(...channels);
    if (!delta) return '#c7c7c7';
    const saturation = Math.min(1, Math.max(.75, 3 * delta / hi));
    return '#' + channels.map(v => Math.round(255 * .78 * (1 - saturation * (hi-v)/delta)).toString(16).padStart(2,'0')).join('');
  }
  function paint() {
    if (!accent) {
      root.style.removeProperty('--sprout-accent');
      root.style.removeProperty('--sprout-on-accent');
      return;
    }
    const color = root.dataset.theme === 'dark' ? darkColor(accent) : accent;
    const [r,g,b] = rgb(color).map(v => v <= .04045 ? v/12.92 : ((v+.055)/1.055)**2.4);
    const luminance = .2126*r + .7152*g + .0722*b;
    root.style.setProperty('--sprout-accent', color);
    root.style.setProperty('--sprout-on-accent', (luminance+.05)/.05 >= 1.05/(luminance+.05) ? '#000' : '#fff');
  }
  function sync() {
    root.dataset.theme = theme || (media.matches ? 'dark' : 'light');
    paint();
  }
  sync();
  if (nonce) new MutationObserver(paint).observe(root, {attributes:true, attributeFilter:['data-theme']});
  else media.addEventListener('change', sync);
  // The Web host paints the status bar strip above a Home Screen app with the background at the page's top edge.
  function reportBackground() {
    if (!document.body) return;
    const color = [root, document.body].map(element => getComputedStyle(element).backgroundColor)
      .find(value => value !== 'transparent' && value !== 'rgba(0, 0, 0, 0)');
    if (color) parent.postMessage({type: 'sprout.app.background', pageNonce: nonce, color}, '*');
  }
  const px = value => Math.max(0, Math.min(400, value)) + 'px';
  addEventListener('message', ({source, data}) => {
    if (source !== parent || !data || (nonce && data.pageNonce !== nonce)) return;
    if (data.type === 'sprout.app.theme' && ['dark','light'].includes(data.theme)) {
      theme = data.theme;
      if (data.accent === '' || valid(data.accent)) accent = data.accent.toLowerCase();
      sync();
      reportBackground();
    } else if (data.type === 'sprout.app.insets' && Number.isFinite(data.top) && Number.isFinite(data.bottom)) {
      root.style.setProperty('--sprout-dock-offset', data.hasTabBar === true ? '10px' : '-14px');
      for (const edge of ['top','bottom']) {
        root.style.setProperty('--sprout-safe-' + edge, px(data[edge]));
        root.style.setProperty('padding-' + edge, px(data[edge]), 'important');
      }
      reportBackground();
    }
  });
})();
