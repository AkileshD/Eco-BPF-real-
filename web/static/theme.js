// theme.js: chooses the colours before the first paint, so nothing flashes. index.html loads it
// in <head>, ahead of the stylesheet. A saved choice wins, else the system's. app.js owns the
// button and the saving.
(function () {
  "use strict";
  const dark = window.matchMedia("(prefers-color-scheme: dark)");
  const apply = function () {
    let saved = null;
    try {
      saved = localStorage.getItem("ecobpf.theme");
    } catch (e) {
      // Storage blocked (private mode): the system's choice counts.
    }
    document.documentElement.dataset.theme = saved === "light" || saved === "dark" ? saved : dark.matches ? "dark" : "light";
  };
  apply();
  dark.addEventListener("change", apply);
})();
