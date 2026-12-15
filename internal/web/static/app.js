// Small behaviours that would otherwise need inline handlers (blocked by the
// Content-Security-Policy).

// Clear forms marked data-reset-on-success after a successful htmx request.
document.addEventListener("htmx:afterRequest", function (e) {
  var form = e.detail.elt;
  if (e.detail.successful && form.matches && form.matches("form[data-reset-on-success]")) {
    form.reset();
  }
});

// Confirmations (hx-confirm, data-confirm), tooltips, form validation and
// the theme switch live in ui.js, which every page loads.

// Submit a form when one of its fields marked data-autosubmit changes
// (the namespace picker of the Kubernetes pages).
document.addEventListener("change", function (e) {
  var el = e.target;
  if (el.matches && el.matches("[data-autosubmit]") && el.form) el.form.requestSubmit();
});

// Create form: "Create and attach" needs a TTY and STDIN. It submits into a
// new tab, which ends on the attach page, so this tab moves on to the list.
(function () {
  var btn = document.querySelector("[data-attach-create]");
  if (!btn || !btn.form) return;
  var form = btn.form;
  var tty = form.elements.namedItem("tty");
  var stdin = form.elements.namedItem("interactive");
  function sync() { btn.hidden = !(tty && tty.checked && stdin && stdin.checked); }
  form.addEventListener("change", sync);
  sync();
  form.addEventListener("submit", function (e) {
    if (e.submitter !== btn || e.defaultPrevented) return;
    setTimeout(function () { window.location.href = "/containers"; }, 300);
  });
})();

// On the sign-in page, keep the container runtime warm while the user types:
// wslc stops its session after ~30s idle and restarting it takes seconds.
// Pings stop after 10 minutes so an abandoned tab doesn't keep it alive.
(function () {
  if (!document.querySelector("[data-keep-warm]")) return;
  var started = Date.now();
  var timer = setInterval(function () {
    if (Date.now() - started > 10 * 60 * 1000) { clearInterval(timer); return; }
    fetch("/login/warm", { credentials: "same-origin", cache: "no-store" }).catch(function () {});
  }, 15000);
})();

// Auto-refresh: the live sections of a page (lists, dashboard, usage)
// reload on the "auto-refresh" event, sent every 15 seconds while the
// switch in the app bar is on. Off is remembered in this browser; other
// open tabs follow. What an action needs to show its progress and result
// (toasts, running logs, the *-changed events) does not depend on it.
(function () {
  var EVERY = 15000;
  var KEY = "cui-refresh";
  var root = document.documentElement;
  var box = document.querySelector("[data-auto-refresh]");
  if (!box) return;
  var timer = null;

  function refresh() { htmx.trigger(document.body, "auto-refresh"); }
  function apply(on) {
    box.checked = on;
    root.classList.toggle("refresh-off", !on); // set by theme.js on load
    clearInterval(timer);
    timer = on ? setInterval(refresh, EVERY) : null;
  }

  box.addEventListener("change", function () {
    try {
      if (box.checked) localStorage.removeItem(KEY);
      else localStorage.setItem(KEY, "off");
    } catch (_) { /* not stored: this page only */ }
    apply(box.checked);
    if (box.checked) refresh();
  });
  window.addEventListener("storage", function (e) {
    if (e.key === KEY || e.key === null) apply(e.newValue !== "off");
  });
  apply(!root.classList.contains("refresh-off"));
})();

// Every page of a container runtime tells the server that it is open, right
// away and every 5 seconds, whatever the auto-refresh switch says: wslc
// stops its session after ~25s idle, and the metrics are sampled more often
// while a dashboard is open. Nothing on the page changes.
(function () {
  if (!document.body.hasAttribute("data-keep-alive")) return;
  var url = "/partials/alive" + (document.getElementById("dashboard") ? "?dashboard=1" : "");
  function ping() {
    fetch(url, { credentials: "same-origin", cache: "no-store" }).catch(function () {});
  }
  ping();
  setInterval(ping, 5000);
})();

// Forms marked data-file-load: "Open file…" (data-file-open) or dropping a
// file onto data-file-drop loads its text into the data-file-target textarea.
(function () {
  var maxSize = 2 * 1024 * 1024;

  function load(form, file) {
    if (!file) return;
    var drop = form.querySelector("[data-file-drop]") || form;
    var err = drop.querySelector(".field-error");
    if (err) err.remove();
    if (file.size > maxSize) {
      // Shown in the drop zone, not as a browser alert.
      err = document.createElement("p");
      err.className = "field-error";
      err.setAttribute("role", "alert");
      err.textContent = file.name + " is larger than 2 MiB.";
      drop.appendChild(err);
      return;
    }
    var target = form.querySelector("[data-file-target]");
    var reader = new FileReader();
    reader.onload = function () {
      target.value = String(reader.result).replace(/\r\n/g, "\n");
      target.focus();
    };
    reader.readAsText(file);
  }

  document.querySelectorAll("form[data-file-load]").forEach(function (form) {
    var input = form.querySelector("[data-file-input]");
    var open = form.querySelector("[data-file-open]");
    var drop = form.querySelector("[data-file-drop]");
    if (open && input) {
      open.addEventListener("click", function () { input.click(); });
      input.addEventListener("change", function () {
        load(form, input.files[0]);
        input.value = "";
      });
    }
    if (!drop) return;
    var depth = 0; // dragenter/dragleave also fire for child elements
    drop.addEventListener("dragenter", function (e) {
      e.preventDefault();
      depth++;
      drop.classList.add("dragging");
    });
    drop.addEventListener("dragover", function (e) {
      e.preventDefault();
      e.dataTransfer.dropEffect = "copy";
    });
    drop.addEventListener("dragleave", function () {
      if (--depth <= 0) {
        depth = 0;
        drop.classList.remove("dragging");
      }
    });
    drop.addEventListener("drop", function (e) {
      e.preventDefault();
      depth = 0;
      drop.classList.remove("dragging");
      if (e.dataTransfer.files.length > 0) load(form, e.dataTransfer.files[0]);
    });
  });
})();

// Menus. A header menu (<details class="menu">, e.g. "Prune volumes") drops
// down below its button. A row menu (<details class="row-menu">, the ⋮ of a
// table row) is placed next to its button with fixed positioning, so the
// table's scroll box does not clip it, and flips above it near the bottom
// of the window. Both close on an outside click or Escape; a row menu also
// closes when one of its actions is submitted, and stays open when htmx
// refreshes its table.
(function () {
  // A menu shown as an action sheet (ui.js, .in-sheet) is the dialog's
  // business: outside clicks and Escape here leave it alone.
  var OPEN = "details.menu[open]:not(.in-sheet), details.row-menu[open]";

  function closeMenus(except) {
    document.querySelectorAll(OPEN).forEach(function (m) {
      if (m !== except) m.open = false;
    });
  }

  function place(menu) {
    var panel = menu.querySelector(".row-menu-panel");
    var button = menu.querySelector("summary");
    if (!panel || !button) return;
    var r = button.getBoundingClientRect();
    var w = panel.offsetWidth, h = panel.offsetHeight;
    var vw = document.documentElement.clientWidth, vh = window.innerHeight;
    var left = Math.max(8, Math.min(r.right - w, vw - w - 8));
    var top = r.bottom + 4;
    if (top + h > vh - 8 && r.top - h - 4 >= 8) top = r.top - h - 4;
    panel.style.left = left + "px";
    panel.style.top = top + "px";
    menu.classList.add("placed");
  }

  function placeAll() {
    document.querySelectorAll("details.row-menu[open]").forEach(place);
  }

  // toggle does not bubble; listen while capturing.
  document.addEventListener("toggle", function (e) {
    var el = e.target;
    if (!el.matches) return;
    if (el.matches("details.menu, details.row-menu")) {
      if (el.open) {
        closeMenus(el);
        if (el.matches(".row-menu")) place(el);
      } else {
        el.classList.remove("placed");
      }
    } else if (el.matches("details.row-menu-sub:not([data-sheet])")) {
      var menu = el.closest("details.row-menu");
      if (menu && menu.open) place(menu);
      var input = el.open && el.querySelector("input:not([type=hidden]), select");
      if (input) input.focus();
    }
  }, true);

  document.addEventListener("click", function (e) {
    if (!e.target.closest) return;
    var menu = e.target.closest("details.menu, details.row-menu");
    closeMenus(menu);
    // A link picked from a menu closes it too (Connect, Watch logs and
    // others open a new tab, so the page stays).
    var link = menu && e.target.closest("a[href]");
    if (link) setTimeout(function () { menu.open = false; }, 0);
  });

  document.addEventListener("keydown", function (e) {
    if (e.key !== "Escape") return;
    var menu = document.querySelector(OPEN);
    if (!menu) return;
    menu.open = false;
    var s = menu.querySelector("summary");
    if (s) s.focus();
    e.stopImmediatePropagation(); // only the menu closes
  }, true);

  // A header menu closes too (Prune, Check for updates, Backup…): the
  // action's toast in the bottom right tells how it goes. A form that shows
  // its own progress (data-keep-open, e.g. an upload) keeps it open.
  document.addEventListener("submit", function (e) {
    if (!e.target.closest || e.target.hasAttribute("data-keep-open")) return;
    var menu = e.target.closest("details.row-menu, details.menu");
    if (menu) setTimeout(function () { menu.open = false; }, 0);
  });

  window.addEventListener("scroll", placeAll, true);
  window.addEventListener("resize", placeAll);

  // Polling replaces the whole table: reopen the row menu that was open,
  // with the Tag… form as it was (Update… opens a dialog, ui.js).
  var saved = null;
  document.addEventListener("htmx:beforeSwap", function (e) {
    var t = e.detail.target;
    var m = t && t.querySelector && t.querySelector("details.row-menu[open]");
    if (!m) return;
    var sub = m.querySelector("details.row-menu-sub:not([data-sheet])");
    var input = m.querySelector("details.row-menu-sub:not([data-sheet]) :is(input:not([type=hidden]), select)");
    saved = {
      key: m.getAttribute("data-menu"),
      focus: m.contains(document.activeElement),
      sub: !!(sub && sub.open),
      value: input ? input.value : "",
      inInput: !!input && document.activeElement === input
    };
  });
  // A polled refresh also swaps in a detail page's head buttons
  // (#compose-actions): leave them alone while one of their drop-downs
  // is open or has the focus, so a half-filled form is not lost.
  document.addEventListener("htmx:oobBeforeSwap", function (e) {
    var t = e.detail.target;
    if (t && t.matches && t.matches(".page-head > .actions") &&
        (t.querySelector("details[open]") || t.contains(document.activeElement))) {
      e.detail.shouldSwap = false;
    }
  });
  document.addEventListener("htmx:afterSwap", function () {
    var s = saved;
    saved = null;
    if (!s || !s.key) return;
    var m = document.querySelector('details.row-menu[data-menu="' + CSS.escape(s.key) + '"]');
    if (!m) return;
    m.open = true;
    place(m);
    var sub = m.querySelector("details.row-menu-sub:not([data-sheet])");
    var input = m.querySelector("details.row-menu-sub:not([data-sheet]) :is(input:not([type=hidden]), select)");
    if (sub && s.sub) sub.open = true;
    if (input) input.value = s.value;
    if (s.inInput && input) input.focus();
    else if (s.focus) m.querySelector("summary").focus();
  });
})();

// Image picker: a small combobox over the datalist. The native datalist
// filters by the whole text, so "nginx:1.27" would hide "nginx:latest";
// this one ignores the tag, so every tag of the typed image stays listed.
(function () {
  document.querySelectorAll("[data-image-picker]").forEach(function (box, n) {
    var input = box.querySelector("input");
    var dl = box.querySelector("datalist");
    if (!input || !dl) return;
    var refs = Array.prototype.map.call(dl.options, function (o) { return o.value; });
    input.removeAttribute("list");

    var listId = "image-picker-list-" + n;
    var list = document.createElement("ul");
    list.id = listId;
    list.className = "combo-list";
    list.setAttribute("role", "listbox");
    list.hidden = true;
    box.appendChild(list);
    input.setAttribute("role", "combobox");
    input.setAttribute("aria-autocomplete", "list");
    input.setAttribute("aria-expanded", "false");
    input.setAttribute("aria-controls", listId);

    var active = -1;

    // Repository part of a reference: no digest, no tag after the last "/".
    function repo(s) {
      s = s.split("@")[0];
      var slash = s.lastIndexOf("/");
      var colon = s.lastIndexOf(":");
      if (colon > slash) s = s.slice(0, colon);
      return s.toLowerCase();
    }

    function items() { return list.querySelectorAll("[role=option]"); }

    function setActive(i) {
      var opts = items();
      if (active >= 0 && opts[active]) opts[active].removeAttribute("aria-selected");
      active = i;
      if (i >= 0 && opts[i]) {
        opts[i].setAttribute("aria-selected", "true");
        input.setAttribute("aria-activedescendant", opts[i].id);
        opts[i].scrollIntoView({ block: "nearest" });
      } else {
        input.removeAttribute("aria-activedescendant");
      }
    }

    function close() {
      list.hidden = true;
      input.setAttribute("aria-expanded", "false");
      setActive(-1);
    }

    function open() {
      var q = repo(input.value.trim());
      list.textContent = "";
      active = -1;
      input.removeAttribute("aria-activedescendant");
      refs.forEach(function (ref) {
        if (q && repo(ref).indexOf(q) < 0) return;
        var li = document.createElement("li");
        li.id = listId + "-" + list.children.length;
        li.setAttribute("role", "option");
        li.textContent = ref;
        list.appendChild(li);
      });
      var any = list.children.length > 0;
      list.hidden = !any;
      input.setAttribute("aria-expanded", any ? "true" : "false");
    }

    function pick(li) {
      input.value = li.textContent;
      input.dispatchEvent(new Event("change", { bubbles: true }));
      close();
    }

    input.addEventListener("focus", open);
    input.addEventListener("input", open);
    input.addEventListener("blur", close);
    input.addEventListener("keydown", function (e) {
      var opts = items();
      if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        e.preventDefault();
        if (list.hidden) { open(); opts = items(); }
        if (!opts.length) return;
        var i = e.key === "ArrowDown" ? active + 1 : active - 1;
        if (i >= opts.length) i = 0;
        if (i < 0) i = opts.length - 1;
        setActive(i);
      } else if (e.key === "Enter") {
        if (list.hidden) return;
        e.preventDefault();
        if (active >= 0 && opts[active]) pick(opts[active]);
        else close();
      } else if (e.key === "Escape") {
        if (list.hidden) return;
        e.preventDefault();
        close();
      }
    });
    // mousedown would blur the input (and close the list) before the click.
    list.addEventListener("mousedown", function (e) { e.preventDefault(); });
    list.addEventListener("click", function (e) {
      var li = e.target.closest("[role=option]");
      if (li) pick(li);
    });
  });
})();

// List tables: a checkbox per row and a select-all box in the header
// (partials.html bulk_all / bulk_check, data-bulk="<scope>"). The page
// head's bulk buttons (data-bulk-action="<scope>") are enabled while at
// least one row is selected and show how many. The selection is kept by
// value, so it survives the tables that htmx replaces while polling;
// rows that are gone drop out of it. On the volume list the boxes also
// belong to the "Backup" form, whose count and hints follow them.
(function () {
  var selected = {}; // scope -> {value: true}
  var NOUN = { containers: "container", compose: "project", images: "image", volumes: "volume", networks: "network" };
  function boxes(scope) {
    return Array.prototype.slice.call(document.querySelectorAll('input[data-bulk="' + scope + '"]'));
  }
  function scopes() {
    var seen = {};
    document.querySelectorAll("[data-bulk-all], [data-bulk], [data-bulk-action]").forEach(function (el) {
      var s = el.getAttribute("data-bulk-all") || el.getAttribute("data-bulk") || el.getAttribute("data-bulk-action");
      if (s) seen[s] = true;
    });
    return Object.keys(seen);
  }
  function noun(scope, n) {
    var w = NOUN[scope] || "item";
    return n + " selected " + w + (n === 1 ? "" : "s");
  }
  function sync(scope) {
    var sel = selected[scope] || (selected[scope] = {});
    var all = boxes(scope);
    var present = {};
    all.forEach(function (b) {
      present[b.value] = true;
      b.checked = !!sel[b.value];
    });
    Object.keys(sel).forEach(function (v) { if (!present[v]) delete sel[v]; });
    var n = Object.keys(sel).length;
    var head = document.querySelector('[data-bulk-all="' + scope + '"]');
    if (head) {
      head.checked = all.length > 0 && n === all.length;
      head.indeterminate = n > 0 && n < all.length;
      head.disabled = all.length === 0;
    }
    document.querySelectorAll('[data-bulk-action="' + scope + '"]').forEach(function (btn) {
      btn.disabled = n === 0;
      count(btn, n);
      var tpl = btn.getAttribute("data-confirm-tpl");
      if (tpl) btn.setAttribute("hx-confirm", tpl.replace("{n}", noun(scope, n)));
    });
    document.querySelectorAll('[data-bulk-summary="' + scope + '"]').forEach(function (sum) {
      sum.setAttribute("aria-disabled", n ? "false" : "true");
      count(sum, n);
      var d = sum.closest("details");
      if (!n && d) d.open = false;
    });
    if (scope === "volumes") syncBackup(all.filter(function (b) { return b.checked; }));
  }
  function syncAll() { scopes().forEach(sync); }
  // count shows how many rows a bulk button acts on, next to its label.
  function count(btn, n) {
    var c = btn.querySelector(".bulk-n");
    if (!c) return;
    c.textContent = n;
    c.hidden = n === 0;
  }

  var form = document.getElementById("volume-backup-form");
  function syncBackup(sel) {
    if (!form) return;
    var submit = form.querySelector("[data-backup-submit]");
    var count = form.querySelector("[data-backup-count]");
    var inUse = form.querySelector("[data-backup-in-use]");
    var busy = sel.some(function (b) { return b.hasAttribute("data-in-use"); });
    submit.disabled = sel.length === 0;
    submit.textContent = sel.length > 1 ? "Download backup of " + sel.length + " volumes" : "Download backup";
    count.textContent = sel.length === 0 ? "Select the volumes to back up in the table." :
      sel.length === 1 ? "Volume " + sel[0].value + " is selected." : sel.length + " volumes are selected; they go into one file.";
    inUse.hidden = !busy;
  }

  document.addEventListener("change", function (e) {
    var t = e.target;
    var scope = t.getAttribute && (t.getAttribute("data-bulk-all") || t.getAttribute("data-bulk"));
    if (!scope) return;
    var sel = selected[scope] || (selected[scope] = {});
    if (t.hasAttribute("data-bulk-all")) {
      boxes(scope).forEach(function (b) {
        if (t.checked) sel[b.value] = true; else delete sel[b.value];
      });
    } else if (t.checked) {
      sel[t.value] = true;
    } else {
      delete sel[t.value];
    }
    sync(scope);
  });
  // A disabled drop-down (Backup with nothing selected) does not open.
  document.addEventListener("click", function (e) {
    var sum = e.target.closest && e.target.closest('[data-bulk-summary][aria-disabled="true"]');
    if (sum) e.preventDefault();
  }, true);
  document.body.addEventListener("htmx:afterSettle", syncAll);
  syncAll();
})();

// Volume restore: upload the backup file with a progress bar. The server
// answers JSON: where to go next, or what is wrong with the file.
(function () {
  var form = document.querySelector("form[data-volume-upload]");
  if (!form || !window.XMLHttpRequest || !window.FormData) return;
  var box = form.querySelector("[data-upload-progress]");
  var bar = box.querySelector("progress");
  var status = form.querySelector("[data-upload-status]");
  var errBox = form.querySelector("[data-upload-error]");
  var btn = form.querySelector('button[type="submit"]');
  function fail(msg) {
    errBox.textContent = msg;
    errBox.hidden = false;
    box.hidden = true;
    btn.disabled = false;
  }
  form.addEventListener("submit", function (e) {
    e.preventDefault();
    var xhr = new XMLHttpRequest();
    xhr.open("POST", form.action);
    xhr.setRequestHeader("X-CSRF-Token", form.elements.namedItem("csrf").value);
    xhr.setRequestHeader("Accept", "application/json");
    xhr.upload.addEventListener("progress", function (ev) {
      if (!ev.lengthComputable) return;
      bar.max = ev.total;
      bar.value = ev.loaded;
      status.textContent = Math.floor(ev.loaded * 100 / ev.total) + " % uploaded";
    });
    xhr.upload.addEventListener("load", function () {
      bar.removeAttribute("value");
      status.textContent = "Checking the backup file…";
    });
    xhr.addEventListener("load", function () {
      var res = null;
      try { res = JSON.parse(xhr.responseText); } catch (_) { /* not JSON */ }
      if (res && res.redirect) {
        window.location.href = res.redirect;
        return;
      }
      fail((res && res.error) || "The upload failed (HTTP " + xhr.status + ").");
    });
    xhr.addEventListener("error", function () { fail("The upload failed: the connection was lost."); });
    errBox.hidden = true;
    box.hidden = false;
    btn.disabled = true;
    bar.value = 0;
    status.textContent = "Uploading…";
    xhr.send(new FormData(form));
  });
})();

// Toasts (partials.html "toast_stack"): one per activity of this user, in
// the bottom right. Each poll renders the running and recently finished
// ones into the hidden inbox; they are merged into the stack by ID: a new
// toast is added, a shown one is updated in place (running → succeeded or
// failed). At most MAX are shown; a new one dismisses the oldest. A
// finished toast dismisses itself after the time the server gives
// (data-left, 15 seconds after the activity ended); the time stops while
// the pointer or the focus is on it. A dismissed toast - closed, timed
// out or pushed out - does not come back in this tab.
(function () {
  var MAX = 3;
  var KEY = "toasts-dismissed";
  var stack = document.getElementById("toasts");
  var inbox = document.getElementById("toast-inbox");
  if (!stack || !inbox) return;

  function dismissed() {
    try { return JSON.parse(sessionStorage.getItem(KEY)) || []; } catch (_) { return []; }
  }
  function isDismissed(id) { return dismissed().indexOf(id) >= 0; }
  function remember(id) {
    var ids = dismissed();
    if (ids.indexOf(id) >= 0) return;
    ids.push(id);
    try { sessionStorage.setItem(KEY, JSON.stringify(ids.slice(-100))); } catch (_) { /* storage full or off */ }
  }

  function dismiss(t) {
    remember(t.id);
    if (t._stop) t._stop();
    if (!t.parentNode || t.classList.contains("leaving")) return;
    t.classList.add("leaving");
    setTimeout(function () { t.remove(); }, 200);
  }

  // arm starts the countdown of a finished toast.
  function arm(t) {
    var left = parseInt(t.getAttribute("data-left"), 10);
    if (t.getAttribute("data-status") === "running" || isNaN(left)) return;
    left = Math.max(left, 1000);
    // The bar at the bottom of the toast shows the time left (app.css).
    t.style.setProperty("--left", left + "ms");
    t.classList.add("counting");
    var started = 0, timer = null, hover = t.matches(":hover"), focus = t.contains(document.activeElement);
    function run() {
      if (timer || hover || focus) return;
      started = Date.now();
      timer = setTimeout(function () { dismiss(t); }, left);
    }
    function pause() {
      if (!timer) return;
      clearTimeout(timer);
      timer = null;
      left = Math.max(1000, left - (Date.now() - started));
    }
    function enter() { hover = true; pause(); }
    function leave() { hover = false; run(); }
    function fin() { focus = true; pause(); }
    function fout() { focus = false; run(); }
    t.addEventListener("mouseenter", enter);
    t.addEventListener("mouseleave", leave);
    t.addEventListener("focusin", fin);
    t.addEventListener("focusout", fout);
    t._stop = function () {
      clearTimeout(timer);
      t.removeEventListener("mouseenter", enter);
      t.removeEventListener("mouseleave", leave);
      t.removeEventListener("focusin", fin);
      t.removeEventListener("focusout", fout);
    };
    run();
  }

  function shown() {
    return Array.prototype.filter.call(stack.children, function (t) { return !t.classList.contains("leaving"); });
  }

  function merge() {
    Array.prototype.slice.call(inbox.querySelectorAll("[data-toast]")).forEach(function (t) {
      if (!t.id || isDismissed(t.id)) return;
      var cur = document.getElementById(t.id);
      if (cur && cur.parentNode === stack) {
        if (cur.classList.contains("leaving")) return;
        if (cur.getAttribute("data-status") === t.getAttribute("data-status") && cur.innerHTML === t.innerHTML) return;
        if (cur.getAttribute("data-status") !== "running") return; // finished: its countdown runs
        var had = cur.contains(document.activeElement);
        if (cur._stop) cur._stop();
        t.classList.add("updated");
        stack.replaceChild(t, cur);
        if (had) { var b = t.querySelector("[data-toast-close]"); if (b) b.focus(); }
        arm(t);
        return;
      }
      stack.appendChild(t);
      arm(t);
      var all = shown();
      for (var i = 0; i < all.length - MAX; i++) dismiss(all[i]);
    });
    inbox.innerHTML = "";
  }

  document.body.addEventListener("htmx:afterSettle", function (e) {
    if (e.detail.target === inbox) merge();
  });

  // An action shows its toast while it still runs: poll soon after it
  // was sent (htmx, or a form such as the backup download), not only at
  // the next interval.
  var soon = null;
  function pollSoon() {
    if (soon) return;
    soon = setTimeout(function () { soon = null; htmx.trigger(inbox, "toast-poll"); }, 500);
  }
  document.body.addEventListener("htmx:beforeRequest", function (e) {
    var cfg = e.detail.requestConfig;
    if (cfg && String(cfg.verb).toLowerCase() === "post") pollSoon();
  });
  document.addEventListener("submit", function (e) {
    if (String(e.target.method).toLowerCase() === "post") pollSoon();
  });

  document.addEventListener("click", function (e) {
    var b = e.target.closest && e.target.closest("[data-toast-close]");
    if (b) {
      var t = b.closest("[data-toast]");
      if (t) dismiss(t);
    }
  });
})();

// Activity list (partials.html "activity_list"): its polls keep the
// entries the user opened or closed that way, and follow the log of an
// entry unless the user scrolled up in it.
(function () {
  var state = null;

  function isList(el) { return el && el.id === "activity"; }

  document.body.addEventListener("htmx:beforeSwap", function (e) {
    if (!isList(e.detail.target)) return;
    state = {};
    e.detail.target.querySelectorAll("details[data-job]").forEach(function (d) {
      var log = d.querySelector("pre.log");
      state[d.getAttribute("data-job")] = {
        open: d.open,
        follow: !log || log.scrollHeight - log.scrollTop - log.clientHeight < 24,
        top: log ? log.scrollTop : 0
      };
    });
  });

  document.body.addEventListener("htmx:afterSwap", function () {
    var list = document.getElementById("activity");
    if (!list || !state) return;
    list.querySelectorAll("details[data-job]").forEach(function (d) {
      var st = state[d.getAttribute("data-job")];
      var log = d.querySelector("pre.log");
      if (st) d.open = st.open;
      if (log) log.scrollTop = !st || st.follow ? log.scrollHeight : st.top;
    });
    state = null;
  });

  var list = document.getElementById("activity");
  if (list) list.querySelectorAll("details[open] pre.log").forEach(function (l) { l.scrollTop = l.scrollHeight; });
})();

// Page heads: every button shows its icon and its label while they all fit
// on one row; when they would wrap, the head gets .compact and shows the
// icons only (app.css; on phones always). A button that names nothing but
// its label gets that label as its tooltip, shown while the label is not.
(function () {
  function fit(head) {
    var bar = head.querySelector(":scope > .actions");
    if (!bar) return;
    head.classList.remove("compact");
    var items = Array.prototype.filter.call(bar.children, function (el) { return el.offsetParent !== null; });
    if (items.length < 2) return;
    var top = items[0].offsetTop;
    var wraps = items.some(function (el) { return Math.abs(el.offsetTop - top) > 4; }) ||
      bar.scrollWidth > bar.clientWidth + 1;
    if (wraps) head.classList.add("compact");
  }
  function tips(scope) {
    (scope || document).querySelectorAll(".bl").forEach(function (bl) {
      var b = bl.parentNode;
      if (!b.hasAttribute("data-tip") && !b.hasAttribute("title")) {
        b.setAttribute("data-tip", bl.textContent.trim());
        b.setAttribute("data-tip-auto", "");
      }
    });
  }
  function all() {
    document.querySelectorAll(".page-head").forEach(fit);
    tips();
  }
  if (window.ResizeObserver) {
    var ro = new ResizeObserver(function (entries) { entries.forEach(function (e) { fit(e.target); }); });
    document.querySelectorAll(".page-head").forEach(function (h) { ro.observe(h); });
  } else {
    window.addEventListener("resize", all);
  }
  document.body.addEventListener("htmx:afterSettle", all);
  all();
})();
