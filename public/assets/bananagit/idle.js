// BananaGit: signing out after inactivity, as on BananaWiki Hosting, the wikis and BananaChat. A web session
// without "Remember this device" (a shared or public computer) ends after some minutes nobody uses it
// (#bananagit-idle). Typing, clicking, touching or scrolling here counts: it is reported at most once a minute,
// with a last report for the end of a burst, and shared with this site's other tabs. Once nobody used any of
// them for the whole time, the page gives way to the sign-in page, so what was on the screen is gone too.
(function () {
  "use strict";
  var element = document.getElementById("bananagit-idle");
  var config;
  try { config = JSON.parse(element ? element.textContent : "{}"); } catch (e) { return; }
  var seconds = Number(config.seconds) || 0;
  if (!seconds || typeof config.activity !== "string" || typeof config.url !== "string") return;
  var KEY = "bananagit-last-activity";
  var REPORT_EVERY = 60000;
  var last = Date.now();
  var reported = Date.now();
  var stored = 0;
  var pending = null;
  function shared() {
    try { return Number(localStorage.getItem(KEY)) || 0; } catch (e) { return 0; }
  }
  function report() {
    pending = null;
    reported = Date.now();
    window.fetch(config.activity, { method: "POST", credentials: "same-origin", keepalive: true })
      .catch(function () { /* offline: the next report says it */ });
  }
  function activity() {
    last = Date.now();
    if (last - stored > 5000) {
      stored = last;
      try { localStorage.setItem(KEY, String(last)); } catch (e) { /* storage off: this tab keeps its own time */ }
    }
    var wait = reported + REPORT_EVERY - last;
    if (wait <= 0) report();
    else if (!pending) pending = setTimeout(report, wait);
  }
  ["pointerdown", "keydown", "wheel", "touchstart", "scroll"].forEach(function (type) {
    window.addEventListener(type, activity, { capture: true, passive: true });
  });
  function check() {
    if (Date.now() - Math.max(last, shared()) < seconds * 1000) return;
    location.replace(config.url + "?next=" + encodeURIComponent(location.pathname + location.search));
  }
  setInterval(check, 15000);
  document.addEventListener("visibilitychange", function () { if (!document.hidden) check(); });
})();
