// theme.js: applies the saved theme before the first paint. index.html loads it
// synchronously in <head>, ahead of the stylesheet, so a light-theme user never sees
// the dark default flash. app.js owns the toggle and saving.
(function () {
  "use strict";
  try {
    const t = localStorage.getItem("ecobpf.theme");
    if (t === "light" || t === "dark") document.documentElement.dataset.theme = t;
  } catch (e) {
    // Storage blocked (private mode): keep the dark default.
  }
})();
