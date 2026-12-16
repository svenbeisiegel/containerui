// Image import (image_import.html): upload an image archive in chunks. A
// chunk that fails is sent again, from where the server says the upload
// stands; one that a proxy finds too large is cut in half.
(function () {
  var form = document.querySelector("form[data-image-upload]");
  if (!form || !window.XMLHttpRequest) return;
  var MIN_CHUNK = 1024 * 1024; // the default limit of nginx
  var MAX_TRIES = 6;
  var box = form.querySelector("[data-upload-progress]");
  var bar = box.querySelector("progress");
  var status = form.querySelector("[data-upload-status]");
  var errBox = form.querySelector("[data-upload-error]");
  var btn = form.querySelector('button[type="submit"]');
  var cancel = form.querySelector("[data-upload-cancel]");
  var input = form.querySelector('input[type="file"]');
  var csrf = form.elements.namedItem("csrf").value;
  var current = null; // the running upload

  function size(n) {
    var units = ["B", "KiB", "MiB", "GiB", "TiB"], i = 0;
    while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
    return (i === 0 || n >= 100 ? Math.round(n) : n.toFixed(1)) + " " + units[i];
  }

  function request(method, url) {
    var xhr = new XMLHttpRequest();
    xhr.open(method, url);
    xhr.setRequestHeader("X-CSRF-Token", csrf);
    xhr.setRequestHeader("Accept", "application/json");
    return xhr;
  }

  function answer(xhr) {
    try { return JSON.parse(xhr.responseText); } catch (_) { return null; }
  }

  function message(xhr) {
    var res = answer(xhr);
    if (res && res.error) return res.error;
    if (xhr.status === 401) return "You are signed out. Sign in and upload the file again.";
    return xhr.status ? "The upload failed (HTTP " + xhr.status + ")." : "The upload failed: the connection was lost.";
  }

  function discard(up) {
    if (!up.discard) return;
    // keepalive: also when the page is left right after this.
    fetch(up.discard, {
      method: "POST",
      keepalive: true,
      credentials: "same-origin",
      headers: { "X-CSRF-Token": csrf, "HX-Request": "true" } // no page as the answer
    }).catch(function () {});
  }

  function idle() {
    current = null;
    box.hidden = true;
    cancel.hidden = true;
    btn.disabled = false;
    input.disabled = false;
  }

  function fail(up, msg) {
    if (up.over) return;
    up.over = true;
    discard(up);
    idle();
    errBox.textContent = msg;
    errBox.hidden = false;
  }

  function show(up, sent) {
    bar.value = sent;
    status.textContent = Math.floor(sent * 100 / up.file.size) + " % uploaded (" + size(sent) + " of " + size(up.file.size) + ")";
  }

  function send(up, start) {
    if (up.over) return;
    if (start >= up.file.size) {
      up.over = true;
      window.location.href = up.next;
      return;
    }
    var end = Math.min(start + up.chunk, up.file.size);
    var xhr = up.xhr = request("PUT", up.url);
    xhr.setRequestHeader("Content-Type", "application/octet-stream");
    xhr.setRequestHeader("Content-Range", "bytes " + start + "-" + (end - 1) + "/" + up.file.size);
    xhr.upload.addEventListener("progress", function (ev) {
      if (!up.over) show(up, start + Math.min(ev.loaded, end - start));
    });
    function again(from) {
      if (++up.tries >= MAX_TRIES) return fail(up, message(xhr));
      status.textContent = "Connection trouble, trying again…";
      setTimeout(function () { send(up, from); }, Math.min(1000 * Math.pow(2, up.tries - 1), 15000));
    }
    xhr.addEventListener("load", function () {
      if (up.over) return;
      if (xhr.status >= 200 && xhr.status < 300) {
        up.tries = 0;
        show(up, end);
        return send(up, end);
      }
      if (xhr.status === 413) {
        if (up.chunk <= MIN_CHUNK) return fail(up, "The upload was refused as too large, even in pieces of 1 MiB. A reverse proxy in front of ContainerUI limits the size of requests.");
        up.chunk = Math.max(MIN_CHUNK, Math.floor(up.chunk / 2));
        return send(up, start);
      }
      if (xhr.status === 416) {
        var have = /\*\/(\d+)/.exec(xhr.getResponseHeader("Content-Range") || "");
        return again(have ? Number(have[1]) : start);
      }
      if (xhr.status >= 500 || xhr.status === 408 || xhr.status === 429) return again(start);
      fail(up, message(xhr));
    });
    // Also when a proxy closes the connection instead of answering 413.
    xhr.addEventListener("error", function () {
      if (up.over) return;
      up.chunk = Math.max(MIN_CHUNK, Math.floor(up.chunk / 2));
      again(start);
    });
    xhr.send(up.file.slice(start, end));
  }

  form.addEventListener("submit", function (e) {
    e.preventDefault();
    if (current || !input.files.length) return;
    var up = current = { file: input.files[0], tries: 0, over: false };
    errBox.hidden = true;
    box.hidden = false;
    cancel.hidden = false;
    btn.disabled = true;
    input.disabled = true;
    bar.max = up.file.size || 1;
    bar.value = 0;
    status.textContent = "Uploading…";
    var xhr = up.xhr = request("POST", form.action);
    xhr.setRequestHeader("Content-Type", "application/x-www-form-urlencoded");
    xhr.addEventListener("load", function () {
      var res = answer(xhr);
      if (xhr.status !== 201 || !res) return fail(up, message(xhr));
      up.url = res.upload;
      up.discard = res.discard;
      up.next = res.next;
      up.chunk = res.chunk;
      if (up.over) return discard(up); // cancelled meanwhile
      send(up, 0);
    });
    xhr.addEventListener("error", function () { fail(up, message(xhr)); });
    xhr.send("name=" + encodeURIComponent(up.file.name) + "&size=" + up.file.size);
  });

  cancel.addEventListener("click", function () {
    var up = current;
    if (!up) return;
    up.over = true;
    if (up.url) {
      up.xhr.abort();
      discard(up);
    }
    idle();
  });

  // A link that leaves the page, or a form that does (Sign out), asks before
  // the upload is lost; closing the tab does not (like fileedit.js).
  function leave(go) {
    window.CUI.confirm({
      title: "Cancel the upload?",
      message: "The file is still being uploaded. Leaving this page cancels it.",
      ok: "Cancel upload",
      cancel: "Keep uploading",
      danger: true
    }).then(function (yes) {
      if (!yes) return;
      cancel.click();
      go();
    });
  }
  document.addEventListener("click", function (e) {
    var a = e.target.closest && e.target.closest("a[href]");
    if (!a || !current || e.defaultPrevented || e.button !== 0 || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
    if (a.target === "_blank" || a.hasAttribute("download") || a.getAttribute("href").charAt(0) === "#") return;
    e.preventDefault();
    leave(function () { window.location.href = a.href; });
  });
  document.addEventListener("submit", function (e) {
    var other = e.target;
    if (!current || e.defaultPrevented || other.hasAttribute("hx-post")) return;
    e.preventDefault();
    var submitter = e.submitter;
    leave(function () {
      if (submitter) other.requestSubmit(submitter);
      else other.requestSubmit();
    });
  });
})();
