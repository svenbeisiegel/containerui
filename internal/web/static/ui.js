// UI building blocks shared by every page (layout.html and the full-screen
// terminal, attach and log pages): the in-app confirm dialog that replaces
// window.confirm, client-side toasts, styled tooltips in place of the
// browser's title bubbles, inline form validation in place of the browser's
// validation bubbles, the System/Light/Dark theme switch and the sidebar.
// No inline handlers or styles in markup (Content-Security-Policy); placing
// floating elements through el.style is allowed.
(function () {
  var CUI = window.CUI = window.CUI || {};
  var root = document.documentElement;

  function $(sel, scope) { return (scope || document).querySelector(sel); }
  function $$(sel, scope) { return Array.prototype.slice.call((scope || document).querySelectorAll(sel)); }
  function on(type, fn, capture) { document.addEventListener(type, fn, !!capture); }

  // place puts a fixed-position element next to an anchor rectangle: above
  // it when there is room (prefer "top"), else below; kept in the viewport.
  function place(el, rect, prefer) {
    var w = el.offsetWidth, h = el.offsetHeight;
    var vw = root.clientWidth, vh = window.innerHeight, gap = 8;
    var above = rect.top - h - gap, below = rect.bottom + gap;
    var top = prefer === "top" ? (above >= gap ? above : below) : (below + h <= vh - gap ? below : above);
    var left = Math.max(gap, Math.min(rect.left + rect.width / 2 - w / 2, vw - w - gap));
    el.style.top = Math.max(gap, top) + "px";
    el.style.left = left + "px";
    el.setAttribute("data-side", top < rect.top ? "top" : "bottom");
  }

  /* ---------- confirm dialog ---------- */

  var dialog = null, pending = null;

  // CUI.confirm({title, message, detail, ok, cancel, danger}) opens the
  // dialog (templates: partials.html "dialog") and resolves true or false.
  // A danger dialog focuses Cancel, any other the OK button. Escape and a
  // click on the backdrop cancel; the focus goes back where it was.
  CUI.confirm = function (o) {
    o = o || {};
    dialog = dialog || document.getElementById("cui-dialog");
    if (!dialog || typeof dialog.showModal !== "function") return Promise.resolve(false);
    if (pending) pending(false); // one question at a time; a new one wins
    var title = $("[data-dialog-title]", dialog);
    var msg = $("[data-dialog-message]", dialog);
    var detail = $("[data-dialog-detail]", dialog);
    var ok = $("[data-dialog-ok]", dialog);
    var cancel = $("[data-dialog-cancel]", dialog);
    title.textContent = o.title || "Are you sure?";
    msg.textContent = o.message || "";
    msg.hidden = !o.message;
    detail.textContent = o.detail || "";
    detail.hidden = !o.detail;
    ok.textContent = o.ok || "OK";
    cancel.textContent = o.cancel || "Cancel";
    ok.className = o.danger ? "danger solid" : "primary";
    dialog.classList.toggle("danger", !!o.danger);
    var back = document.activeElement;

    return new Promise(function (resolve) {
      function done(answer) {
        if (pending !== done) return;
        pending = null;
        ok.removeEventListener("click", yes);
        cancel.removeEventListener("click", no);
        dialog.removeEventListener("cancel", esc);
        dialog.removeEventListener("click", backdrop);
        if (dialog.open) dialog.close();
        restoreFocus(back);
        resolve(answer);
      }
      function yes() { done(true); }
      function no() { done(false); }
      function esc(e) { e.preventDefault(); done(false); }
      function backdrop(e) { if (e.target === dialog) done(false); }
      pending = done;
      ok.addEventListener("click", yes);
      cancel.addEventListener("click", no);
      dialog.addEventListener("cancel", esc);
      dialog.addEventListener("click", backdrop);
      hideTip();
      dialog.showModal();
      (o.danger ? cancel : ok).focus();
    });
  };

  // restoreFocus puts the focus back on the element that asked; when that
  // sat in a menu that closed meanwhile, on the menu's button instead.
  function restoreFocus(el) {
    if (!el || !el.focus || !document.contains(el)) return;
    el.focus();
    if (document.activeElement === el) return;
    var menu = el.closest("details");
    var summary = menu && menu.querySelector("summary");
    if (summary) summary.focus();
    if (summary && document.activeElement === summary) return;
    // On phones the menu sat in a page's collapsed "Actions" drop-down.
    var head = el.closest("[data-head-actions]");
    var toggle = head && head.querySelector(".head-toggle");
    if (toggle) toggle.focus();
  }

  var DANGER = /\b(delete|remove|discard|lost|cannot be undone|down\?|disconnect|overwrite|kill)/i;

  // question turns a confirm text into dialog options: its first sentence
  // (up to the first "?") is the title, the rest the message. The OK button
  // is labelled like the button that asked (data-confirm-ok overrides).
  function question(text, trigger, owner) {
    var m = /^(.*?\?)(\s+[\s\S]*)?$/.exec(text.trim());
    var label = "";
    [owner, trigger].forEach(function (el) {
      if (!label && el && el.getAttribute) label = el.getAttribute("data-confirm-ok") || "";
    });
    if (!label && trigger && trigger.matches && trigger.matches("button, .button")) {
      label = trigger.textContent.replace(/…/g, "").trim();
    }
    var danger = !!((trigger && trigger.classList && trigger.classList.contains("danger")) ||
      (owner && owner.hasAttribute && owner.hasAttribute("data-confirm-danger")) || DANGER.test(text));
    return {
      title: m ? m[1] : text,
      message: m && m[2] ? m[2].trim() : "",
      ok: label || "Confirm",
      danger: danger
    };
  }
  CUI.question = question;

  // htmx: hx-confirm asks through the dialog; the request is issued on OK.
  on("htmx:confirm", function (e) {
    var q = e.detail.question;
    if (!q) return;
    e.preventDefault();
    var elt = e.detail.elt;
    // Sent from an action sheet, which showed the question and the
    // button that answers it: no second dialog.
    var owner = elt.closest ? elt.closest("form") || elt : elt;
    if (owner._fromSheet) {
      owner._fromSheet = false;
      e.detail.issueRequest(true);
      return;
    }
    var ev = e.detail.triggeringEvent;
    var trigger = (ev && ev.submitter) ||
      (elt.matches("form") ? $("button[type=submit], button:not([type])", elt) : elt);
    CUI.confirm(question(q, trigger, elt)).then(function (yes) {
      if (yes) e.detail.issueRequest(true);
    });
  });

  /* ---------- action sheets ---------- */

  // A header menu with a panel (details.menu > .menu-panel: Prune images,
  // Check for updates, Backup, Upload, New file, Down, …) opens as a
  // dialog: centered, full screen on phones (partials.html "sheet"). The
  // panel moves into the dialog while it is open and back into its menu
  // after, so its forms, ids and htmx bindings stay as they are. The menu's
  // hx-confirm question is shown at the top; sending the form answers it.
  // An entry of a row menu opens one too when it is marked data-sheet (a
  // container's Update…): the row menu closes and the dialog takes over.
  // data-sheet-title names the dialog (else the button's text);
  // a [data-sheet-open=key] button opens the details[data-sheet-key=key].
  var sheet = null, sheetHome = null, sheetOpener = null;
  var SHEET = "details.menu:not(.user-menu), details[data-sheet]";
  function sheetEl() { return sheet || (sheet = document.getElementById("cui-sheet")); }

  function openSheet(details) {
    var d = sheetEl();
    var panel = $(":scope > .menu-panel", details);
    var summary = $(":scope > summary", details);
    if (!d || typeof d.showModal !== "function" || !panel || !summary) return;
    if (sheetHome) closeSheet(false);
    var body = $("[data-sheet-body]", d);
    var marker = document.createComment("menu-panel");
    panel.parentNode.replaceChild(marker, panel);
    body.appendChild(panel);

    var danger = summary.classList.contains("danger");
    $("[data-sheet-title]", d).textContent = details.getAttribute("data-sheet-title") || summary.textContent.replace(/[…▾]/g, "").trim();
    d.classList.toggle("danger", danger);
    var form = panel.matches("form") ? panel : $("form", panel);
    var question = form && form.getAttribute("hx-confirm");
    var q = $("[data-sheet-question]", d);
    q.textContent = question || "";
    q.hidden = !question;

    // The last submit button's row becomes the dialog's button row, with
    // a Cancel next to it.
    var submits = $$("button[type=submit]", panel);
    var last = submits[submits.length - 1];
    var added = null;
    if (last && last.parentElement !== panel && last.parentElement.tagName === "DIV" && last.parentElement.children.length === 1) {
      var cancel = document.createElement("button");
      cancel.type = "button";
      cancel.textContent = "Cancel";
      cancel.setAttribute("data-sheet-close", "");
      last.parentElement.classList.add("sheet-actions");
      last.parentElement.insertBefore(cancel, last);
      added = { row: last.parentElement, cancel: cancel };
    }

    // The focus goes back to what opened the dialog: a badge, the row
    // menu's ⋮ (the entry itself is hidden once the menu closes) or the
    // menu's button.
    var rowMenu = details.closest("details.row-menu");
    var back = sheetOpener || (rowMenu && $(":scope > summary", rowMenu)) || summary;
    sheetOpener = null;
    if (rowMenu) rowMenu.open = false;
    details.classList.add("in-sheet");
    sheetHome = { details: details, panel: panel, marker: marker, added: added, back: back };
    // A phone's "Actions" drop-down that held the menu closes.
    var head = details.closest("[data-head-actions]");
    if (head) {
      head.classList.remove("open");
      var t = $(".head-toggle", head);
      if (t) t.setAttribute("aria-expanded", "false");
    }
    hideTip();
    d.showModal();
    var field = $("input:not([type=hidden]):not([type=checkbox]):not([type=radio]):not([disabled]), select, textarea", panel);
    (field || (added && added.cancel) || $("[data-sheet-close]", d)).focus();
  }

  function closeSheet(refocus) {
    var h = sheetHome;
    if (!h) return;
    sheetHome = null;
    if (h.added) {
      h.added.cancel.remove();
      h.added.row.classList.remove("sheet-actions");
    }
    $$(".field-error.floating").forEach(function (b) { b.remove(); });
    if (h.marker.parentNode) h.marker.parentNode.replaceChild(h.panel, h.marker);
    else h.panel.remove(); // the menu was replaced meanwhile
    h.details.classList.remove("in-sheet");
    if (h.details.open) h.details.open = false;
    if (sheet.open) sheet.close();
    if (refocus !== false) restoreFocus(h.back);
  }

  // toggle does not bubble; listen while capturing.
  on("toggle", function (e) {
    var el = e.target;
    if (!el.matches || !el.matches(SHEET)) return;
    if (el.open && !el.classList.contains("in-sheet") && $(":scope > .menu-panel", el)) openSheet(el);
    else if (!el.open && sheetHome && sheetHome.details === el) closeSheet(false);
  }, true);
  on("click", function (e) {
    var b = e.target.closest && e.target.closest("[data-sheet-open]");
    if (!b) return;
    var key = b.getAttribute("data-sheet-open");
    var details = $('details[data-sheet-key="' + CSS.escape(key) + '"]');
    if (!details) return;
    // Opened here rather than through its toggle event, which comes later:
    // the menus' outside-click handling (app.js) would close it first.
    sheetOpener = b;
    openSheet(details);
    sheetOpener = null;
    if (sheetHome && sheetHome.details === details) details.open = true;
  });
  // A polled refresh must not replace what the open dialog's panel belongs
  // to (the containers table): it would drop the panel when the dialog
  // closes and htmx would not send a form that is no longer on the page.
  // The next poll after the dialog closes brings the list up to date.
  on("htmx:beforeSwap", function (e) {
    var t = e.detail.target;
    if (sheetHome && t && t.contains && t.contains(sheetHome.marker)) e.detail.shouldSwap = false;
  });
  on("click", function (e) {
    var d = sheetEl();
    if (!d || !sheetHome) return;
    if (e.target === d || (e.target.closest && e.target.closest("[data-sheet-close]"))) closeSheet(true);
  });
  on("cancel", function (e) {
    if (e.target !== sheetEl() || !sheetHome) return;
    e.preventDefault();
    closeSheet(true);
  }, true);

  /* ---------- client toasts ---------- */

  // CUI.toast(message, kind) shows a short note in the bottom right, for
  // client-side errors with no field to show them at. kind: ok, error, info.
  CUI.toast = function (message, kind) {
    var stack = document.getElementById("toasts-client");
    if (!stack) {
      stack = document.createElement("div");
      stack.id = "toasts-client";
      stack.className = "toasts client";
      stack.setAttribute("role", "status");
      stack.setAttribute("aria-live", "polite");
      document.body.appendChild(stack);
    }
    var t = document.createElement("div");
    t.className = "toast " + (kind === "error" ? "failed" : kind === "info" ? "info" : "succeeded");
    var p = document.createElement("p");
    p.className = "toast-text";
    p.textContent = message;
    var close = document.createElement("button");
    close.type = "button";
    close.className = "toast-close";
    close.setAttribute("aria-label", "Dismiss notification");
    close.textContent = "×";
    t.appendChild(p);
    t.appendChild(close);
    stack.appendChild(t);
    function gone() {
      if (t.classList.contains("leaving")) return;
      t.classList.add("leaving");
      setTimeout(function () { t.remove(); }, 200);
    }
    close.addEventListener("click", gone);
    setTimeout(gone, kind === "error" ? 9000 : 5000);
  };

  /* ---------- tooltips ---------- */

  // title attributes become data-tip, so the browser's bubble never shows;
  // one shared .tooltip element shows the text on hover (after a short
  // delay) and on keyboard focus. An element without an accessible name
  // (an icon button) gets the text as its aria-label.
  var tip = null, tipFor = null, tipTimer = null;

  function convertTitles(scope) {
    var els = $$("[title]", scope && scope.querySelectorAll ? scope : document.body);
    if (scope && scope.hasAttribute && scope.hasAttribute("title")) els.push(scope);
    els.forEach(function (el) {
      if (el.namespaceURI !== "http://www.w3.org/1999/xhtml" && el.tagName.toLowerCase() !== "svg") return;
      var text = el.getAttribute("title");
      el.removeAttribute("title");
      if (!text) return;
      el.setAttribute("data-tip", text);
      if (!el.hasAttribute("aria-label") && !el.hasAttribute("aria-labelledby") && !el.textContent.trim() && !$("img[alt]:not([alt=''])", el)) {
        el.setAttribute("aria-label", text);
      }
    });
    // SVG <title> children (chart lines, donut arcs) show the browser's
    // bubble too: their text becomes the shape's label and tooltip. A line
    // chart has its own hover readout (metrics.js), so no tooltip there.
    $$("svg title", scope && scope.querySelectorAll ? scope : document.body).forEach(function (t) {
      var shape = t.parentNode;
      if (!shape || shape.tagName.toLowerCase() === "svg") return;
      var text = t.textContent.trim();
      t.remove();
      if (!text) return;
      shape.setAttribute("aria-label", text);
      if (!shape.closest(".chart")) shape.setAttribute("data-tip", text);
    });
  }
  CUI.convertTitles = convertTitles;

  function showTip(el) {
    var text = el.getAttribute("data-tip");
    if (!text || !document.contains(el)) return;
    // No tooltip over the button of a menu that is open, nor a sidebar
    // label's tooltip while the label itself is visible.
    if (el.matches("summary") && el.parentNode.open) return;
    var label = el.querySelector(".nav-label");
    if (label && label.offsetWidth > 0 && !el.getAttribute("data-tip-own")) return;
    if (!tip) {
      tip = document.createElement("div");
      tip.id = "cui-tooltip";
      tip.className = "tooltip";
      tip.setAttribute("role", "tooltip");
      document.body.appendChild(tip);
    }
    tip.textContent = text;
    tip.classList.add("shown");
    place(tip, el.getBoundingClientRect(), "top");
    tipFor = el;
    if (el.getAttribute("aria-label") !== text) {
      var ids = (el.getAttribute("aria-describedby") || "").split(/\s+/).filter(Boolean);
      if (ids.indexOf(tip.id) < 0) el.setAttribute("aria-describedby", ids.concat(tip.id).join(" "));
    }
  }

  function hideTip() {
    clearTimeout(tipTimer);
    tipTimer = null;
    if (tipFor) {
      var ids = (tipFor.getAttribute("aria-describedby") || "").split(/\s+/).filter(function (id) { return id && id !== "cui-tooltip"; });
      if (ids.length) tipFor.setAttribute("aria-describedby", ids.join(" "));
      else tipFor.removeAttribute("aria-describedby");
    }
    tipFor = null;
    if (tip) tip.classList.remove("shown");
  }

  on("pointerover", function (e) {
    if (e.pointerType === "touch") return;
    var el = e.target.closest && e.target.closest("[data-tip]");
    if (!el || el === tipFor) return;
    hideTip();
    tipTimer = setTimeout(function () { showTip(el); }, 350);
  });
  on("pointerout", function (e) {
    var el = e.target.closest && e.target.closest("[data-tip]");
    if (!el || (e.relatedTarget && el.contains(e.relatedTarget))) return;
    hideTip();
  });
  on("focusin", function (e) {
    var el = e.target.closest && e.target.closest("[data-tip]");
    if (!el || el !== e.target) return;
    var visible = true;
    try { visible = el.matches(":focus-visible"); } catch (_) { /* older browser */ }
    if (visible) { hideTip(); showTip(el); }
  });
  on("focusout", hideTip);
  on("pointerdown", hideTip);
  on("toggle", hideTip, true);
  on("scroll", hideTip, true);
  on("keydown", function (e) { if (e.key === "Escape" && tipFor) hideTip(); });

  /* ---------- form validation ---------- */

  // Forms with constraints (required, pattern, min, …) get novalidate, so
  // the browser shows no bubbles; on submit each invalid field gets an
  // error line below it (inside its .field) or, where no .field holds it,
  // a small error bubble anchored to it. A pattern field's message is its
  // data-error attribute.
  var CONSTRAINED = "[required], [pattern], [min], [max], [minlength], [maxlength], input[type=email], input[type=url], input[type=number]";
  var errSeq = 0;

  function armForms(scope) {
    var forms = $$("form", scope && scope.querySelectorAll ? scope : document);
    if (scope && scope.matches && scope.matches("form")) forms.push(scope);
    forms.forEach(function (f) {
      if (f.hasAttribute("data-validate") || f.noValidate) return;
      // Fields may sit outside the form (form="…"): ask the form itself.
      var any = Array.prototype.some.call(f.elements, function (el) { return el.matches && el.matches(CONSTRAINED); });
      if (!any) return;
      f.noValidate = true;
      f.setAttribute("data-validate", "");
    });
  }

  function message(el) {
    var v = el.validity;
    var custom = el.getAttribute("data-error");
    if (v.valueMissing) {
      if (el.type === "file") return "Choose a file.";
      if (el.type === "radio" || el.tagName === "SELECT") return "Choose one.";
      return "Required.";
    }
    if (v.patternMismatch || v.typeMismatch) return custom || "This is not in the expected format.";
    if (v.rangeUnderflow) return "Must be at least " + el.min + ".";
    if (v.rangeOverflow) return "Must be at most " + el.max + ".";
    if (v.tooLong) return "At most " + el.maxLength + " characters.";
    if (v.tooShort) return "At least " + el.minLength + " characters.";
    if (v.badInput && el.type === "number") return "Enter a number.";
    return custom || el.validationMessage;
  }

  function anchorOf(el) {
    if (el.type === "radio") return el.closest("fieldset") || el;
    return el;
  }

  function setError(el, text) {
    var anchor = anchorOf(el);
    var id = anchor.getAttribute("data-error-id");
    var box = id && document.getElementById(id);
    if (!box) {
      id = "field-error-" + (++errSeq);
      box = document.createElement("p");
      box.id = id;
      box.className = "field-error";
      box.setAttribute("aria-live", "polite");
      anchor.setAttribute("data-error-id", id);
      var field = el.type !== "radio" && el.closest(".field");
      if (field) {
        field.appendChild(box);
      } else if (anchor.tagName === "FIELDSET") {
        anchor.appendChild(box);
      } else {
        box.classList.add("floating");
        document.body.appendChild(box);
      }
    }
    box.textContent = text;
    if (box.classList.contains("floating")) place(box, el.getBoundingClientRect(), "bottom");
    var group = el.type === "radio" && el.form ? $$('input[type=radio][name="' + CSS.escape(el.name) + '"]', el.form) : [el];
    group.forEach(function (g) {
      g.setAttribute("aria-invalid", "true");
      var ids = (g.getAttribute("aria-describedby") || "").split(/\s+/).filter(Boolean);
      if (ids.indexOf(id) < 0) g.setAttribute("aria-describedby", ids.concat(id).join(" "));
    });
  }

  function clearError(el) {
    var anchor = anchorOf(el);
    var id = anchor.getAttribute("data-error-id");
    if (!id) return;
    anchor.removeAttribute("data-error-id");
    var box = document.getElementById(id);
    if (box) box.remove();
    var group = el.type === "radio" && el.form ? $$('input[type=radio][name="' + CSS.escape(el.name) + '"]', el.form) : [el];
    group.forEach(function (g) {
      g.removeAttribute("aria-invalid");
      var ids = (g.getAttribute("aria-describedby") || "").split(/\s+/).filter(function (x) { return x && x !== id; });
      if (ids.length) g.setAttribute("aria-describedby", ids.join(" "));
      else g.removeAttribute("aria-describedby");
    });
  }

  function clearFloating() {
    $$(".field-error.floating").forEach(function (box) {
      var el = document.querySelector('[data-error-id="' + box.id + '"]');
      if (el) clearError(el);
      else box.remove();
    });
  }

  // validate shows the errors of a form; true when it may be sent.
  function validate(form) {
    var first = null;
    Array.prototype.forEach.call(form.elements, function (el) {
      if (!el.willValidate) return;
      if (el.checkValidity()) { clearError(el); return; }
      setError(el, message(el));
      if (!first) first = el;
    });
    if (first) {
      // A field in a collapsed section (Advanced options) is shown first.
      for (var d = first.closest("details:not([open])"); d; d = d.parentElement && d.parentElement.closest("details:not([open])")) d.open = true;
      first.focus();
    }
    return !first;
  }
  CUI.validate = validate;

  function revalidate(e) {
    var el = e.target;
    if (!el.getAttribute || !el.willValidate) return;
    var anchor = anchorOf(el);
    if (!anchor.hasAttribute("data-error-id")) return;
    if (el.checkValidity()) clearError(el);
    else setError(el, message(el));
  }
  on("input", revalidate, true);
  on("change", revalidate, true);
  on("scroll", clearFloating, true);
  window.addEventListener("resize", clearFloating);

  // One capturing submit listener runs before htmx and the page scripts:
  // invalid forms stop here; forms marked data-confirm="question" (plain,
  // non-htmx posts) ask through the dialog and are sent again on OK.
  on("submit", function (e) {
    var form = e.target;
    if (!form.matches || !form.matches("form")) return;
    if (form.hasAttribute("data-validate") && !(e.submitter && e.submitter.formNoValidate) && !validate(form)) {
      e.preventDefault();
      e.stopImmediatePropagation();
      return;
    }
    // A form sent from an action sheet closes it (one that shows its own
    // progress, data-keep-open, keeps it open).
    if (sheetHome && sheetEl().contains(form) && !form.hasAttribute("data-keep-open")) {
      form._fromSheet = true;
      closeSheet(true);
    }
    var text = form.getAttribute("data-confirm");
    if (!text) return;
    if (form._confirmed) { form._confirmed = false; return; }
    e.preventDefault();
    e.stopImmediatePropagation();
    var submitter = e.submitter && e.submitter.form === form ? e.submitter : null;
    CUI.confirm(question(text, submitter, form)).then(function (yes) {
      if (!yes) return;
      form._confirmed = true;
      if (submitter) form.requestSubmit(submitter);
      else form.requestSubmit();
    });
  }, true);

  /* ---------- theme switch ---------- */

  // [data-theme-set="system|light|dark"] buttons (partials.html
  // "theme_switch") store the choice; theme.js resolves and applies it.
  function syncTheme() {
    var pref = root.getAttribute("data-theme-pref") || "system";
    $$("[data-theme-set]").forEach(function (b) {
      b.setAttribute("aria-checked", b.getAttribute("data-theme-set") === pref ? "true" : "false");
    });
  }
  on("click", function (e) {
    var b = e.target.closest && e.target.closest("[data-theme-set]");
    if (!b) return;
    var pref = b.getAttribute("data-theme-set");
    try {
      if (pref === "system") localStorage.removeItem("cui-theme");
      else localStorage.setItem("cui-theme", pref);
    } catch (_) {
      root.setAttribute("data-theme-pref", pref); // not stored: this page only
    }
    if (window.cuiApplyTheme) window.cuiApplyTheme();
    if (pref !== "system") root.setAttribute("data-theme", pref);
    root.setAttribute("data-theme-pref", pref);
    syncTheme();
  });
  // Arrow keys move within the radio group, as a radio group should.
  on("keydown", function (e) {
    var b = e.target.closest && e.target.closest("[data-theme-set]");
    if (!b || ["ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown"].indexOf(e.key) < 0) return;
    var all = $$("[data-theme-set]", b.parentNode);
    var i = all.indexOf(b) + (e.key === "ArrowLeft" || e.key === "ArrowUp" ? -1 : 1);
    var next = all[(i + all.length) % all.length];
    e.preventDefault();
    next.focus();
    next.click();
  });

  /* ---------- sidebar ---------- */

  // The collapse button narrows the sidebar to icons (remembered); below
  // 900px the menu button slides the sidebar in over the page.
  function syncSidebar() {
    var collapsed = root.classList.contains("sidebar-collapsed");
    $$("[data-sidebar-collapse]").forEach(function (b) {
      b.setAttribute("aria-expanded", collapsed ? "false" : "true");
      var label = collapsed ? "Expand the sidebar" : "Collapse the sidebar";
      b.setAttribute("aria-label", label);
      b.setAttribute("data-tip", label);
    });
    // Labels of a collapsed sidebar show as tooltips.
    $$(".sidebar nav a").forEach(function (a) {
      var label = a.querySelector(".nav-label");
      if (!a.hasAttribute("data-tip-own")) a.setAttribute("data-tip-own", a.getAttribute("data-tip") || "");
      var own = a.getAttribute("data-tip-own");
      var tipText = collapsed && label ? label.textContent.trim() + (own ? " – " + own : "") : own;
      if (tipText) a.setAttribute("data-tip", tipText);
      else a.removeAttribute("data-tip");
    });
  }
  function setSidebarOpen(open, focusFirst) {
    root.classList.toggle("sidebar-open", open);
    $$("[data-sidebar-open]").forEach(function (b) { b.setAttribute("aria-expanded", open ? "true" : "false"); });
    if (open && focusFirst) {
      var first = $(".sidebar nav a");
      if (first) first.focus();
    }
  }
  on("click", function (e) {
    if (!e.target.closest) return;
    if (e.target.closest("[data-sidebar-collapse]")) {
      var collapsed = root.classList.toggle("sidebar-collapsed");
      try { localStorage.setItem("cui-sidebar", collapsed ? "collapsed" : "open"); } catch (_) { /* not stored */ }
      hideTip();
      syncSidebar();
    } else if (e.target.closest("[data-sidebar-open]")) {
      // Opened by keyboard (no pointer, detail 0): the focus moves into it.
      setSidebarOpen(!root.classList.contains("sidebar-open"), e.detail === 0);
    } else if (e.target.closest("[data-sidebar-close]") || (root.classList.contains("sidebar-open") && e.target.closest(".sidebar nav a"))) {
      setSidebarOpen(false);
    }
  });
  on("keydown", function (e) {
    if (e.key !== "Escape" || !root.classList.contains("sidebar-open")) return;
    setSidebarOpen(false);
    var b = $("[data-sidebar-open]");
    if (b) b.focus();
  });

  /* ---------- start ---------- */

  function init(scope) {
    convertTitles(scope);
    armForms(scope);
  }
  // htmx:load fires for every piece of content htmx swaps in.
  on("htmx:load", function (e) { init(e.target); });
  init(document.body);
  syncTheme();
  syncSidebar();
})();
