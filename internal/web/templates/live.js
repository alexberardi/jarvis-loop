// The board's "Working now" section refreshes itself every 5 s without reloading the page: it
// fetches the server-rendered (html/template-escaped) fragment its data-live names and swaps it
// in. Same origin only (CSP connect-src 'self'); the board's cookie is HttpOnly, so nothing here
// can read it.
// The board reloads itself every 30 s (meta refresh), and a reload keeps only the window's scroll:
// keep the lanes' sideways position and each lane's own scroll (by its heading's name) across it.
(function () {
  var lanes = document.querySelector(".lanes");
  if (!lanes || !window.sessionStorage) return;
  var key = "board-scroll:" + location.pathname + location.search;
  function name(lane) { var h = lane.querySelector("h2"); return h ? h.textContent.split("·")[0].trim() : ""; }
  try {
    var saved = JSON.parse(sessionStorage.getItem(key) || "null");
    if (saved) {
      lanes.scrollLeft = saved.left || 0;
      lanes.querySelectorAll(".lane").forEach(function (l) { var t = saved.tops[name(l)]; if (t) l.scrollTop = t; });
    }
  } catch (e) {}
  window.addEventListener("pagehide", function () {
    var tops = {};
    lanes.querySelectorAll(".lane").forEach(function (l) { if (l.scrollTop) tops[name(l)] = l.scrollTop; });
    try { sessionStorage.setItem(key, JSON.stringify({ left: lanes.scrollLeft, tops: tops })); } catch (e) {}
  });
})();
(function () {
  var el = document.getElementById("working");
  if (!el || !el.dataset.live) return;
  var src = el.dataset.live;
  function tick() {
    if (document.hidden) return;
    fetch(src, { credentials: "same-origin", cache: "no-store" }).then(function (r) {
      if (r.ok && (r.headers.get("Content-Type") || "").indexOf("text/html") === 0) return r.text();
    }).then(function (html) {
      if (typeof html === "string") el.innerHTML = html;
    }).catch(function () {});
  }
  setInterval(tick, 5000);
  document.addEventListener("visibilitychange", tick);
})();
