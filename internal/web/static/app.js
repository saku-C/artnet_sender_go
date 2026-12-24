(() => {
  "use strict";

  const MAX_UNIVERSE = 32767;
  const MIN_CHANNEL = 1;
  const MAX_CHANNEL = 512;
  const MAX_DMX = 255;

  const clientId = (crypto && crypto.randomUUID)
    ? crypto.randomUUID()
    : `c_${Date.now()}_${Math.random().toString(36).slice(2, 10)}`;

  let appState = null;
  let activePageId = null;
  let serverInfo = null;
  let eventSource = null;
  let toastTimer = null;

  // Track actively dragged faders so SSE echoes never fight the user's finger/mouse.
  const activeDrags = new Set();
  // Coalesce high-frequency pointermove updates per fader.
  const pendingValueUpdates = new Map();

  // DOM references
  const versionBadge = document.getElementById("version-badge");
  const liveBadge = document.getElementById("live-badge");
  const liveText = document.getElementById("live-text");
  const ipForm = document.getElementById("ip-form");
  const targetIpInput = document.getElementById("target-ip");
  const btnAddFader = document.getElementById("btn-add-fader");
  const btnEmptyAdd = document.getElementById("btn-empty-add");
  const btnImport = document.getElementById("btn-import");
  const importFileInput = document.getElementById("import-file-input");
  const btnExport = document.getElementById("btn-export");
  const btnMobile = document.getElementById("btn-mobile");
  const btnUpdate = document.getElementById("btn-update");
  const pageTabs = document.getElementById("page-tabs");
  const renamePageForm = document.getElementById("rename-page-form");
  const pageNameInput = document.getElementById("page-name-input");
  const btnAddPage = document.getElementById("btn-add-page");
  const btnDeletePage = document.getElementById("btn-delete-page");
  const statusBar = document.getElementById("status-bar");
  const statusText = document.getElementById("status-text");
  const faderDeck = document.getElementById("fader-deck");
  const faderStrip = document.getElementById("fader-strip");
  const emptyState = document.getElementById("empty-state");
  const toastEl = document.getElementById("toast");

  const mobileModal = document.getElementById("mobile-modal");
  const btnCloseModal = document.getElementById("btn-close-modal");
  const qrContainer = document.getElementById("qr-container");
  const lanUrlList = document.getElementById("lan-url-list");

  const updateModal = document.getElementById("update-modal");
  const btnCloseUpdateModal = document.getElementById("btn-close-update-modal");
  const updateModalBody = document.getElementById("update-modal-body");

  function showToast(msg, isError = false) {
    toastEl.textContent = msg;
    toastEl.classList.toggle("error", isError);
    toastEl.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => {
      toastEl.hidden = true;
    }, isError ? 4200 : 2400);
  }

  async function apiRequest(url, options = {}) {
    const resp = await fetch(url, options);
    const text = await resp.text();
    let data = null;
    try {
      data = text ? JSON.parse(text) : null;
    } catch {
      data = null;
    }
    if (!resp.ok) {
      throw new Error((data && data.error) || `Request failed (${resp.status})`);
    }
    return data;
  }

  function currentPage() {
    if (!appState || !appState.pages.length) return null;
    const found = appState.pages.find((p) => p.id === activePageId);
    if (found) return found;
    activePageId = appState.pages[0].id;
    return appState.pages[0];
  }

  function updateStatusBar() {
    if (!appState) return;
    if (appState.last_error) {
      statusBar.classList.add("error");
      statusText.textContent = appState.last_error;
    } else {
      statusBar.classList.remove("error");
      statusText.textContent = `Target: ${appState.target_ip}:${appState.port}`;
    }
  }

  function applySnapshot(snap, preferredPageId = null) {
    appState = snap;
    if (preferredPageId && snap.pages.some((p) => p.id === preferredPageId)) {
      activePageId = preferredPageId;
    } else if (!activePageId || !snap.pages.some((p) => p.id === activePageId)) {
      activePageId = snap.pages.length ? snap.pages[0].id : null;
    }

    if (document.activeElement !== targetIpInput) {
      targetIpInput.value = snap.target_ip;
    }
    updateStatusBar();
    renderPages();
    renderFaders();
  }

  function renderPages() {
    const cur = currentPage();
    pageTabs.innerHTML = "";
    for (const page of appState.pages) {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "page-tab" + (cur && page.id === cur.id ? " active" : "");
      btn.setAttribute("role", "tab");
      btn.setAttribute("aria-selected", cur && page.id === cur.id ? "true" : "false");
      btn.textContent = page.name;
      btn.addEventListener("click", () => {
        if (activePageId === page.id) return;
        activePageId = page.id;
        renderPages();
        renderFaders();
      });
      pageTabs.appendChild(btn);
    }

    if (document.activeElement !== pageNameInput) {
      pageNameInput.value = cur ? cur.name : "";
    }
    btnDeletePage.disabled = appState.pages.length <= 1;
  }

  function setFaderVisual(cardEl, value) {
    const clamped = Math.max(0, Math.min(MAX_DMX, Math.round(value)));
    const pct = (clamped / MAX_DMX) * 100;
    const fill = cardEl.querySelector(".fader-fill");
    const thumb = cardEl.querySelector(".fader-thumb");
    const valInput = cardEl.querySelector(".val-input");
    if (fill) fill.style.height = `${pct}%`;
    if (thumb) thumb.style.bottom = `${pct}%`;
    if (valInput && document.activeElement !== valInput) {
      valInput.value = String(clamped);
    }
    cardEl.dataset.value = String(clamped);
  }

  function scheduleValueSend(pageId, faderId, value, immediate = false) {
    const key = `${pageId}:${faderId}`;
    const existing = pendingValueUpdates.get(key);
    const send = () => {
      const entry = pendingValueUpdates.get(key);
      if (!entry) return;
      if (entry.inFlight) {
        entry.dirty = true;
        return;
      }
      const valToSend = entry.value;
      entry.inFlight = true;
      entry.dirty = false;
      apiRequest(`/api/pages/${encodeURIComponent(pageId)}/faders/${encodeURIComponent(faderId)}`, {
        method: "PATCH",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ value: valToSend, client_id: clientId }),
      }).catch((err) => {
        showToast(err.message, true);
      }).finally(() => {
        const cur = pendingValueUpdates.get(key);
        if (!cur) return;
        cur.inFlight = false;
        if (cur.dirty) {
          send();
        } else {
          pendingValueUpdates.delete(key);
        }
      });
    };

    if (existing) {
      existing.value = value;
      existing.dirty = true;
      if (immediate && !existing.inFlight) {
        if (existing.timer) {
          clearTimeout(existing.timer);
          existing.timer = null;
        }
        send();
      }
      return;
    }

    const entry = { value, inFlight: false, dirty: false, timer: null };
    pendingValueUpdates.set(key, entry);
    if (immediate) {
      send();
    } else {
      entry.timer = setTimeout(() => {
        entry.timer = null;
        send();
      }, 24);
    }
  }

  function createStepper(labelText, initialVal, min, max, inputClass, onCommit) {
    const row = document.createElement("div");
    row.className = "stepper-row";

    if (labelText) {
      const lbl = document.createElement("span");
      lbl.className = "stepper-label";
      lbl.textContent = labelText;
      row.appendChild(lbl);
    }

    const box = document.createElement("div");
    box.className = "stepper";

    const btnDec = document.createElement("button");
    btnDec.type = "button";
    btnDec.className = "stepper-btn";
    btnDec.textContent = "-";
    btnDec.setAttribute("aria-label", `Decrease ${labelText || "value"}`);

    const input = document.createElement("input");
    input.type = "text";
    input.inputMode = "numeric";
    input.className = `stepper-input ${inputClass || ""}`.trim();
    input.value = String(initialVal);
    input.setAttribute("aria-label", labelText || "Value");

    const btnInc = document.createElement("button");
    btnInc.type = "button";
    btnInc.className = "stepper-btn";
    btnInc.textContent = "+";
    btnInc.setAttribute("aria-label", `Increase ${labelText || "value"}`);

    const commit = (rawStr) => {
      const parsed = Number(String(rawStr).trim());
      if (!Number.isInteger(parsed)) {
        onCommit(null, input);
        return;
      }
      onCommit(parsed, input);
    };

    btnDec.addEventListener("click", () => {
      const cur = Number.parseInt(input.value, 10);
      const next = Number.isNaN(cur) ? min : Math.max(min, cur - 1);
      input.value = String(next);
      onCommit(next, input);
    });

    btnInc.addEventListener("click", () => {
      const cur = Number.parseInt(input.value, 10);
      const next = Number.isNaN(cur) ? min : Math.min(max, cur + 1);
      input.value = String(next);
      onCommit(next, input);
    });

    input.addEventListener("keydown", (e) => {
      if (e.key === "Enter") {
        e.preventDefault();
        input.blur();
      } else if (e.key === "ArrowUp") {
        e.preventDefault();
        btnInc.click();
      } else if (e.key === "ArrowDown") {
        e.preventDefault();
        btnDec.click();
      }
    });

    input.addEventListener("blur", () => commit(input.value));

    box.append(btnDec, input, btnInc);
    row.appendChild(box);
    return { row, input };
  }

  function buildFaderCard(pageId, fader) {
    const card = document.createElement("article");
    card.className = "fader-card";
    card.dataset.faderId = fader.id;
    card.dataset.pageId = pageId;
    card.dataset.value = String(fader.value);

    // Header name input
    const nameInput = document.createElement("input");
    nameInput.type = "text";
    nameInput.className = "fader-name";
    nameInput.value = fader.name;
    nameInput.title = fader.name;
    nameInput.setAttribute("aria-label", "Fader Name");

    const commitName = async () => {
      const normalized = nameInput.value.trim() || "Fader";
      nameInput.value = normalized;
      if (normalized === fader.name) return;
      try {
        const res = await apiRequest(`/api/pages/${encodeURIComponent(pageId)}/faders/${encodeURIComponent(fader.id)}`, {
          method: "PATCH",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ name: normalized, client_id: clientId }),
        });
        fader.name = res.fader.name;
        nameInput.value = res.fader.name;
        nameInput.title = res.fader.name;
      } catch (err) {
        nameInput.value = fader.name;
        showToast(err.message, true);
      }
    };
    nameInput.addEventListener("keydown", (e) => {
      if (e.key === "Enter") {
        e.preventDefault();
        nameInput.blur();
      }
    });
    nameInput.addEventListener("blur", commitName);

    // Address steppers (Universe & Channel)
    const addrGrid = document.createElement("div");
    addrGrid.className = "addr-grid";

    const uniStepper = createStepper("Universe", fader.universe, 0, MAX_UNIVERSE, "uni-input", async (val, inp) => {
      if (val === null || val < 0 || val > MAX_UNIVERSE) {
        inp.value = String(fader.universe);
        showToast(`Universe must be between 0 and ${MAX_UNIVERSE}.`, true);
        return;
      }
      if (val === fader.universe) {
        inp.value = String(fader.universe);
        return;
      }
      try {
        const res = await apiRequest(`/api/pages/${encodeURIComponent(pageId)}/faders/${encodeURIComponent(fader.id)}`, {
          method: "PATCH",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ universe: val, client_id: clientId }),
        });
        fader.universe = res.fader.universe;
        inp.value = String(fader.universe);
      } catch (err) {
        inp.value = String(fader.universe);
        showToast(err.message, true);
      }
    });

    const chStepper = createStepper("Channel", fader.channel, MIN_CHANNEL, MAX_CHANNEL, "ch-input", async (val, inp) => {
      if (val === null || val < MIN_CHANNEL || val > MAX_CHANNEL) {
        inp.value = String(fader.channel);
        showToast(`Channel must be between ${MIN_CHANNEL} and ${MAX_CHANNEL}.`, true);
        return;
      }
      if (val === fader.channel) {
        inp.value = String(fader.channel);
        return;
      }
      try {
        const res = await apiRequest(`/api/pages/${encodeURIComponent(pageId)}/faders/${encodeURIComponent(fader.id)}`, {
          method: "PATCH",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ channel: val, client_id: clientId }),
        });
        fader.channel = res.fader.channel;
        inp.value = String(fader.channel);
      } catch (err) {
        inp.value = String(fader.channel);
        showToast(err.message, true);
      }
    });

    addrGrid.append(uniStepper.row, chStepper.row);

    // Custom multi-touch vertical fader track
    const trackWrap = document.createElement("div");
    trackWrap.className = "fader-track-wrap";
    trackWrap.setAttribute("role", "slider");
    trackWrap.setAttribute("aria-label", `${fader.name} DMX Value`);
    trackWrap.setAttribute("aria-valuemin", "0");
    trackWrap.setAttribute("aria-valuemax", String(MAX_DMX));
    trackWrap.setAttribute("aria-valuenow", String(fader.value));
    trackWrap.tabIndex = 0;

    const ticks = document.createElement("div");
    ticks.className = "fader-ticks";
    ticks.innerHTML = "<span></span><span></span><span></span><span></span><span></span>";

    const rail = document.createElement("div");
    rail.className = "fader-rail";

    const fill = document.createElement("div");
    fill.className = "fader-fill";

    const thumb = document.createElement("div");
    thumb.className = "fader-thumb";

    rail.append(fill, thumb);
    trackWrap.append(ticks, rail);

    const calcValueFromY = (clientY) => {
      const rect = rail.getBoundingClientRect();
      if (rect.height <= 0) return fader.value;
      const ratio = 1 - (clientY - rect.top) / rect.height;
      return Math.max(0, Math.min(MAX_DMX, Math.round(ratio * MAX_DMX)));
    };

    let activePointerId = null;

    const applyLocalValue = (val, immediate = false) => {
      if (val === fader.value && !immediate) return;
      fader.value = val;
      setFaderVisual(card, val);
      trackWrap.setAttribute("aria-valuenow", String(val));
      scheduleValueSend(pageId, fader.id, val, immediate);
    };

    trackWrap.addEventListener("pointerdown", (e) => {
      if (e.button !== 0 && e.pointerType === "mouse") return;
      e.preventDefault();
      activePointerId = e.pointerId;
      activeDrags.add(fader.id);
      trackWrap.classList.add("dragging");
      try {
        trackWrap.setPointerCapture(e.pointerId);
      } catch {
        // Ignore capture failures on synthetic test events
      }
      applyLocalValue(calcValueFromY(e.clientY), false);
    });

    trackWrap.addEventListener("pointermove", (e) => {
      if (e.pointerId !== activePointerId) return;
      e.preventDefault();
      applyLocalValue(calcValueFromY(e.clientY), false);
    });

    const endDrag = (e) => {
      if (e.pointerId !== activePointerId) return;
      activePointerId = null;
      activeDrags.delete(fader.id);
      trackWrap.classList.remove("dragging");
      try {
        trackWrap.releasePointerCapture(e.pointerId);
      } catch {
        // Ignore
      }
      applyLocalValue(fader.value, true);
    };

    trackWrap.addEventListener("pointerup", endDrag);
    trackWrap.addEventListener("pointercancel", endDrag);

    // Keyboard accessibility on fader slider
    trackWrap.addEventListener("keydown", (e) => {
      const step = e.shiftKey ? 10 : 1;
      if (e.key === "ArrowUp" || e.key === "ArrowRight") {
        e.preventDefault();
        applyLocalValue(Math.min(MAX_DMX, fader.value + step), true);
      } else if (e.key === "ArrowDown" || e.key === "ArrowLeft") {
        e.preventDefault();
        applyLocalValue(Math.max(0, fader.value - step), true);
      } else if (e.key === "Home") {
        e.preventDefault();
        applyLocalValue(0, true);
      } else if (e.key === "End") {
        e.preventDefault();
        applyLocalValue(MAX_DMX, true);
      }
    });

    // Value stepper
    const valStepper = createStepper("", fader.value, 0, MAX_DMX, "val-input", (val, inp) => {
      if (val === null) {
        inp.value = String(fader.value);
        return;
      }
      const clamped = Math.max(0, Math.min(MAX_DMX, val));
      inp.value = String(clamped);
      applyLocalValue(clamped, true);
    });

    // Delete button
    const delBtn = document.createElement("button");
    delBtn.type = "button";
    delBtn.className = "btn btn-sm btn-danger fader-delete";
    delBtn.textContent = "×";
    delBtn.title = "Delete Fader";
    delBtn.setAttribute("aria-label", `Delete ${fader.name}`);
    delBtn.addEventListener("click", async () => {
      try {
        const snap = await apiRequest(`/api/pages/${encodeURIComponent(pageId)}/faders/${encodeURIComponent(fader.id)}`, {
          method: "DELETE",
        });
        applySnapshot(snap, activePageId);
      } catch (err) {
        showToast(err.message, true);
      }
    });

    card.append(nameInput, addrGrid, trackWrap, valStepper.row, delBtn);
    setFaderVisual(card, fader.value);
    return card;
  }

  function renderFaders() {
    const cur = currentPage();
    faderStrip.innerHTML = "";
    if (!cur || !cur.faders.length) {
      emptyState.hidden = false;
      return;
    }
    emptyState.hidden = true;
    const frag = document.createDocumentFragment();
    for (const fader of cur.faders) {
      frag.appendChild(buildFaderCard(cur.id, fader));
    }
    faderStrip.appendChild(frag);
  }

  // Horizontal mousewheel scroll on fader deck (matching upstream v0.1.4)
  faderDeck.addEventListener("wheel", (e) => {
    if (faderDeck.scrollWidth <= faderDeck.clientWidth) return;
    const delta = Math.abs(e.deltaY) >= Math.abs(e.deltaX) ? e.deltaY : e.deltaX;
    if (delta !== 0) {
      e.preventDefault();
      faderDeck.scrollLeft += delta;
    }
  }, { passive: false });

  // Actions
  ipForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    try {
      const snap = await apiRequest("/api/target-ip", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ target_ip: targetIpInput.value }),
      });
      targetIpInput.value = snap.target_ip;
      applySnapshot(snap, activePageId);
      showToast(`Target IP updated: ${snap.target_ip}`);
    } catch (err) {
      showToast(err.message, true);
      if (appState) targetIpInput.value = appState.target_ip;
    }
  });

  async function handleAddFader() {
    const cur = currentPage();
    if (!cur) return;
    try {
      const res = await apiRequest(`/api/pages/${encodeURIComponent(cur.id)}/faders`, {
        method: "POST",
      });
      applySnapshot(res.snapshot, cur.id);
      requestAnimationFrame(() => {
        faderDeck.scrollLeft = faderDeck.scrollWidth;
      });
    } catch (err) {
      showToast(err.message, true);
    }
  }

  btnAddFader.addEventListener("click", handleAddFader);
  btnEmptyAdd.addEventListener("click", handleAddFader);

  btnAddPage.addEventListener("click", async () => {
    try {
      const res = await apiRequest("/api/pages", { method: "POST" });
      applySnapshot(res.snapshot, res.page.id);
    } catch (err) {
      showToast(err.message, true);
    }
  });

  renamePageForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    const cur = currentPage();
    if (!cur) return;
    try {
      const snap = await apiRequest(`/api/pages/${encodeURIComponent(cur.id)}`, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ name: pageNameInput.value }),
      });
      pageNameInput.blur();
      applySnapshot(snap, cur.id);
    } catch (err) {
      showToast(err.message, true);
    }
  });

  btnDeletePage.addEventListener("click", async () => {
    const cur = currentPage();
    if (!cur || appState.pages.length <= 1) return;
    if (cur.faders.length > 0 && !window.confirm(`Delete page '${cur.name}'?`)) {
      return;
    }
    try {
      const snap = await apiRequest(`/api/pages/${encodeURIComponent(cur.id)}`, {
        method: "DELETE",
      });
      applySnapshot(snap);
    } catch (err) {
      showToast(err.message, true);
    }
  });

  // Import / Export JSON
  btnImport.addEventListener("click", () => {
    importFileInput.value = "";
    importFileInput.click();
  });

  importFileInput.addEventListener("change", async () => {
    const file = importFileInput.files && importFileInput.files[0];
    if (!file) return;
    try {
      const rawText = await file.text();
      const snap = await apiRequest("/api/import", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: rawText,
      });
      applySnapshot(snap, snap.pages[0] ? snap.pages[0].id : null);
      showToast(`Imported: ${file.name}`);
    } catch (err) {
      showToast(`Import Failed: ${err.message}`, true);
    }
  });

  btnExport.addEventListener("click", () => {
    window.location.href = "/api/export";
  });

  // Mobile / QR Modal
  function renderQR(url) {
    if (window.MiniQR && url) {
      const svg = window.MiniQR.renderSVG(url);
      qrContainer.innerHTML = svg || "<span style='color:#333'>URL too long for QR</span>";
    } else {
      qrContainer.innerHTML = "<span style='color:#333'>No LAN IP detected</span>";
    }
  }

  async function openMobileModal() {
    try {
      serverInfo = await apiRequest("/api/info");
    } catch {
      // use cached info
    }
    const urls = (serverInfo && serverInfo.lan_urls) || [];
    const fallbackUrl = window.location.origin;
    const displayUrls = urls.length ? urls : [fallbackUrl];

    renderQR(displayUrls[0]);
    lanUrlList.innerHTML = "";
    for (const url of displayUrls) {
      const row = document.createElement("div");
      row.className = "lan-url-row";

      const code = document.createElement("code");
      code.textContent = url;
      code.style.cursor = "pointer";
      code.title = "クリックして QR を切替";
      code.addEventListener("click", () => renderQR(url));

      const copyBtn = document.createElement("button");
      copyBtn.type = "button";
      copyBtn.className = "btn btn-sm";
      copyBtn.textContent = "Copy";
      copyBtn.addEventListener("click", async () => {
        try {
          await navigator.clipboard.writeText(url);
          showToast("URL copied!");
        } catch {
          showToast(url);
        }
      });

      row.append(code, copyBtn);
      lanUrlList.appendChild(row);
    }

    mobileModal.hidden = false;
  }

  btnMobile.addEventListener("click", openMobileModal);
  btnCloseModal.addEventListener("click", () => { mobileModal.hidden = true; });
  mobileModal.addEventListener("click", (e) => {
    if (e.target === mobileModal) mobileModal.hidden = true;
  });

  // Update check
  btnCloseUpdateModal.addEventListener("click", () => { updateModal.hidden = true; });
  updateModal.addEventListener("click", (e) => {
    if (e.target === updateModal) updateModal.hidden = true;
  });

  btnUpdate.addEventListener("click", async () => {
    btnUpdate.disabled = true;
    const origText = btnUpdate.textContent;
    btnUpdate.textContent = "Checking...";
    try {
      const res = await apiRequest("/api/update/check", { method: "POST" });
      updateModalBody.innerHTML = "";
      if (!res.update_available) {
        const p = document.createElement("p");
        p.className = "modal-desc";
        p.textContent = `現在のバージョン (v${res.current_version}) は最新です。`;
        updateModalBody.appendChild(p);
      } else {
        const rel = res.release;
        const p = document.createElement("p");
        p.className = "modal-desc";
        p.textContent = `新しいバージョン v${rel.version} が公開されています (現在: v${res.current_version})。`;
        updateModalBody.appendChild(p);

        if (rel.notes) {
          const notes = document.createElement("div");
          notes.className = "update-notes";
          notes.textContent = rel.notes.slice(0, 600);
          updateModalBody.appendChild(notes);
        }

        const actions = document.createElement("div");
        actions.className = "modal-actions";

        const link = document.createElement("a");
        link.href = rel.html_url;
        link.target = "_blank";
        link.rel = "noopener noreferrer";
        link.className = "btn";
        link.textContent = "GitHub Release を開く";
        actions.appendChild(link);

        if (res.self_update_supported) {
          const applyBtn = document.createElement("button");
          applyBtn.type = "button";
          applyBtn.className = "btn btn-accent";
          applyBtn.textContent = "ダウンロードして再起動";
          applyBtn.addEventListener("click", async () => {
            applyBtn.disabled = true;
            applyBtn.textContent = "Downloading...";
            try {
              await apiRequest("/api/update/apply", { method: "POST" });
              showToast(`v${rel.version} へ更新して再起動します...`);
              updateModal.hidden = true;
            } catch (err) {
              applyBtn.disabled = false;
              applyBtn.textContent = "ダウンロードして再起動";
              showToast(`Update Failed: ${err.message}`, true);
            }
          });
          actions.appendChild(applyBtn);
        }
        updateModalBody.appendChild(actions);
      }
      updateModal.hidden = false;
    } catch (err) {
      showToast(`Update Check Failed: ${err.message}`, true);
    } finally {
      btnUpdate.disabled = false;
      btnUpdate.textContent = origText;
    }
  });

  // Real-time SSE sync
  function setLiveStatus(stateName, text) {
    liveBadge.className = `live-badge ${stateName}`;
    liveText.textContent = text;
  }

  function connectSSE() {
    if (eventSource) {
      eventSource.close();
    }
    setLiveStatus("connecting", "Connecting");
    eventSource = new EventSource("/api/events");

    eventSource.onopen = () => {
      setLiveStatus("connected", "Live");
    };

    eventSource.onmessage = (e) => {
      try {
        const ev = JSON.parse(e.data);
        if (ev.type === "state" && ev.snapshot) {
          applySnapshot(ev.snapshot, activePageId);
        } else if (ev.type === "fader_value") {
          if (ev.client_id === clientId && activeDrags.has(ev.fader_id)) {
            return;
          }
          if (appState) {
            const p = appState.pages.find((pg) => pg.id === ev.page_id);
            const f = p && p.faders.find((fd) => fd.id === ev.fader_id);
            if (f) f.value = ev.value;
          }
          if (ev.page_id === activePageId && !activeDrags.has(ev.fader_id)) {
            const card = faderStrip.querySelector(`.fader-card[data-fader-id="${CSS.escape(ev.fader_id)}"]`);
            if (card) setFaderVisual(card, ev.value);
          }
        }
      } catch {
        // Ignore malformed messages
      }
    };

    eventSource.onerror = () => {
      setLiveStatus("error", "Reconnecting");
    };
  }

  async function init() {
    try {
      serverInfo = await apiRequest("/api/info");
      if (serverInfo && serverInfo.version) {
        versionBadge.textContent = `v${serverInfo.version}`;
        document.title = `Simple ArtNet Sender (Go) v${serverInfo.version}`;
      }
    } catch {
      // Non-fatal
    }
    connectSSE();
  }

  init();
})();
