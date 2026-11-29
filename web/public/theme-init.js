// Apply the theme before first paint so the page never flashes. The browser
// keeps a copy of the signed-in user's choice (saved on their account);
// without one, the instance default applies, else light.
//
// Loaded by index.html as a plain (blocking) script in <head>, after the
// sm-default-theme meta tag. It's a file rather than inline so the
// Content-Security-Policy can stay script-src 'self', with no hash to update.
;(function () {
  var pref
  try {
    pref = localStorage.getItem('supermixer.theme')
  } catch (e) {}
  if (pref !== 'dark' && pref !== 'light' && pref !== 'system') {
    var meta = document.querySelector('meta[name="sm-default-theme"]')
    pref = meta && /^(dark|light|system)$/.test(meta.content) ? meta.content : 'light'
  }
  var resolved =
    pref === 'system'
      ? window.matchMedia('(prefers-color-scheme: light)').matches
        ? 'light'
        : 'dark'
      : pref
  var root = document.documentElement
  root.setAttribute('data-theme', resolved)
  root.style.colorScheme = resolved
})()
