// Runs synchronously in <head>, before the first paint, so neither the theme
// nor the sidebar width nor the auto-refresh switch jumps on load.
//
// Theme: the stored choice (localStorage "cui-theme": "light" or "dark";
// absent means "system") is resolved to data-theme="light|dark" on <html>,
// and data-theme-pref says which of the three was chosen. With "system",
// a change of the OS setting is followed live. ui.js changes the choice.
//
// Sidebar: localStorage "cui-sidebar" = "collapsed" narrows it to icons.
// Auto-refresh: localStorage "cui-refresh" = "off" stops it (app.js).
(function () {
  var root = document.documentElement;
  var media = window.matchMedia ? window.matchMedia("(prefers-color-scheme: dark)") : null;

  function stored(key) {
    try { return localStorage.getItem(key); } catch (e) { return null; } // storage blocked
  }

  function apply() {
    var pref = stored("cui-theme");
    if (pref !== "light" && pref !== "dark") pref = "system";
    var theme = pref === "system" ? (media && media.matches ? "dark" : "light") : pref;
    root.setAttribute("data-theme", theme);
    root.setAttribute("data-theme-pref", pref);
  }

  apply();
  if (media && media.addEventListener) media.addEventListener("change", apply);
  window.cuiApplyTheme = apply;

  if (stored("cui-sidebar") === "collapsed") root.classList.add("sidebar-collapsed");
  if (stored("cui-refresh") === "off") root.classList.add("refresh-off");
})();
