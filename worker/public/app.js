// Niyam client script: copy links, load the rest of long documents, and the
// Ask page. No framework; works without JavaScript except for Ask.
(function () {
  "use strict";

  function esc(s) {
    return String(s).replace(/[&<>"']/g, function (c) {
      return { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c];
    });
  }

  // Copy buttons and paragraph links.
  document.addEventListener("click", function (e) {
    var t = e.target;
    if (!(t instanceof Element)) return;
    var copy = t.closest("[data-copy]");
    if (copy) {
      navigator.clipboard && navigator.clipboard.writeText(copy.getAttribute("data-copy"));
      copy.textContent = "Copied";
      setTimeout(function () { copy.textContent = "Copy link"; }, 1500);
    }
    var pnum = t.closest(".pnum");
    if (pnum && navigator.clipboard) {
      navigator.clipboard.writeText(location.origin + location.pathname + pnum.getAttribute("href"));
    }
    var more = t.closest("[data-more]");
    if (more) {
      var box = document.querySelector(".passages");
      var from = Number(more.getAttribute("data-more"));
      more.disabled = true;
      more.textContent = "Loading…";
      fetch("/api/documents/" + encodeURIComponent(box.getAttribute("data-doc")) + "/passages?format=html&limit=200&from=" + from)
        .then(function (r) { return r.text(); })
        .then(function (h) {
          box.insertAdjacentHTML("beforeend", h);
          var loaded = box.querySelectorAll(".passage").length;
          var total = Number(box.getAttribute("data-total"));
          if (loaded >= total) more.remove();
          else { more.disabled = false; more.setAttribute("data-more", String(loaded)); more.textContent = "Show more (" + (total - loaded) + " sections)"; }
        });
    }
  });

  // If the URL points at a paragraph that is not loaded yet, load everything.
  var box = document.querySelector(".passages");
  if (box && location.hash.indexOf("#p-") === 0 && !document.getElementById(location.hash.slice(1))) {
    var btn = document.querySelector("[data-more]");
    if (btn) {
      btn.click();
      setTimeout(function () { var el = document.getElementById(location.hash.slice(1)); if (el) el.scrollIntoView(); }, 1200);
    }
  }

  // Ask page.
  var form = document.getElementById("askform");
  if (!form) return;
  var out = document.getElementById("answer");
  var KEY = "niyam.llm";
  try {
    var saved = JSON.parse(localStorage.getItem(KEY) || "{}");
    ["provider", "key", "model", "base"].forEach(function (n) { if (saved[n] && form.elements[n]) form.elements[n].value = saved[n]; });
  } catch (_) {}

  function renderAnswer(text, sources) {
    var byN = {};
    sources.forEach(function (s) { byN[s.n] = s; });
    var html = esc(text)
      .replace(/\*\*(.+?)\*\*/g, "<strong>$1</strong>")
      .replace(/\[(\d{1,2})\]/g, function (m, n) {
        var s = byN[n];
        return s ? '<a class="cite" href="' + esc(s.url) + '" title="' + esc(s.title) + '">[' + n + "]</a>" : "";
      });
    return html.split(/\n+/).map(function (l) {
      l = l.trim();
      if (!l) return "";
      return /^[-*•]\s/.test(l) ? "<p>• " + l.replace(/^[-*•]\s+/, "") + "</p>" : "<p>" + l + "</p>";
    }).join("");
  }

  function renderSources(sources, cited) {
    if (!sources.length) return "";
    return "<h2>Sources</h2><ol class=\"sources-list\">" + sources.map(function (s) {
      var status = s.status !== "active" ? ' <span class="badge status-' + esc(s.status) + '">' + esc(s.status) + "</span>" : "";
      var used = cited.indexOf(s.n) >= 0 ? ' <span class="badge exact">cited</span>' : "";
      return '<li id="src-' + s.n + '"><strong>[' + s.n + ']</strong> <a href="' + esc(s.url) + '">' + esc(s.title) + "</a> " +
        '<span class="badge reg-' + esc(s.regulator) + '">' + esc(s.regulator.toUpperCase()) + "</span>" + status + used +
        ' <span class="muted small">' + esc([s.number, s.issuedOn].filter(Boolean).join(" · ")) + "</span>" +
        (s.note ? ' <span class="muted small">(' + esc(s.note) + ")</span>" : "") +
        ' · <a class="small" href="' + esc(s.officialUrl) + '" target="_blank" rel="noopener">official</a>' +
        '<div class="stext">' + esc(s.text) + "</div></li>";
    }).join("") + "</ol>";
  }

  form.addEventListener("submit", function (e) {
    e.preventDefault();
    var f = form.elements;
    var q = f.q.value.trim();
    if (!q) return;
    var settings = { provider: f.provider.value, key: f.key.value.trim(), model: f.model.value.trim(), base: f.base.value.trim() };
    try { localStorage.setItem(KEY, JSON.stringify(settings)); } catch (_) {}
    var headers = { "content-type": "application/json" };
    if (settings.key) {
      headers["x-llm-key"] = settings.key;
      headers["x-llm-provider"] = settings.provider;
      if (settings.model) headers["x-llm-model"] = settings.model;
      if (settings.base) headers["x-llm-base"] = settings.base;
    }
    out.innerHTML = '<p class="spinner">Searching the documents…</p>';
    history.replaceState(null, "", "/ask?q=" + encodeURIComponent(q) + (f.doc ? "&doc=" + encodeURIComponent(f.doc.value) : ""));
    fetch("/api/ask", { method: "POST", headers: headers, body: JSON.stringify({ q: q, regulator: f.regulator.value, doc: f.doc ? f.doc.value : undefined }) })
      .then(function (r) { return r.json().then(function (j) { return { ok: r.ok, j: j }; }); })
      .then(function (res) {
        var j = res.j;
        if (!res.ok) { out.innerHTML = '<p class="warn">' + esc(j.error || "Something went wrong.") + "</p>"; return; }
        var h = "";
        if (j.mode === "answer") {
          h += '<div class="answer">' + renderAnswer(j.answer, j.sources) + "</div>";
        } else if (j.mode === "extractive") {
          h += '<p class="warn">Showing the most relevant passages. Add a free model key under "Answering model" to get a written answer that cites them.</p>';
        } else {
          h += '<p class="warn">The documents Niyam has do not answer this clearly. The closest passages are below, if any.</p>';
        }
        (j.warnings || []).forEach(function (w) { h += '<p class="warn">' + esc(w) + "</p>"; });
        h += renderSources(j.sources || [], j.cited || []);
        h += '<p class="muted small">' + esc(j.disclaimer || "") + "</p>";
        out.innerHTML = h;
      })
      .catch(function () { out.innerHTML = '<p class="warn">Network error. Please try again.</p>'; });
  });

  if (form.elements.q.value.trim()) form.requestSubmit();
})();
