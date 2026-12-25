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
  const pendingValueUpdates = new Map();

  // DOM references
  const ipForm = document.getElementById("ip-form");
  const targetIpInput = document.getElementById("target-ip");
  const ipSuggestionsEl = document.getElementById("ip-suggestions");
  const btnPoll = document.getElementById("btn-poll");
  const pollResultEl = document.getElementById("poll-result");
  const btnAddFader = document.getElementById("btn-add-fader");
  const btnImport = document.getElementById("btn-import");
  const importFileInput = document.getElementById("import-file-input");
  const btnExport = document.getElementById("btn-export");
  const btnVisualizer = document.getElementById("btn-visualizer");
  const btnMobile = document.getElementById("btn-mobile");
  const btnAdvanced = document.getElementById("btn-advanced");
  const btnUpdate = document.getElementById("btn-update");
  const pageTabs = document.getElementById("page-tabs");
  const renamePageForm = document.getElementById("rename-page-form");
  const pageNameInput = document.getElementById("page-name-input");
  const btnAddPage = document.getElementById("btn-add-page");
  const btnDeletePage = document.getElementById("btn-delete-page");
  const statusBar = document.getElementById("status-bar");
  const statusText = document.getElementById("status-text");
  const syncStatus = document.getElementById("sync-status");
  const faderDeck = document.getElementById("fader-deck");
  const notebookBody = document.getElementById("notebook-body");
  const paneSplitter = document.getElementById("pane-splitter");
  const faderStrip = document.getElementById("fader-strip");
  const emptyHint = document.getElementById("empty-hint");
  const toastEl = document.getElementById("toast");

  const visualizerPane = document.getElementById("visualizer-pane");
  const btnCloseVisualizer = document.getElementById("btn-close-visualizer");
  const vizUniverseSpinboxHost = document.getElementById("viz-universe-spinbox-host");
  const vizUniversePills = document.getElementById("viz-universe-pills");
  const vizTargetGroup = document.getElementById("viz-target-group");
  const vizTargetSelect = document.getElementById("viz-target-select");
  const vizActiveCount = document.getElementById("viz-active-count");
  const dmxGrid = document.getElementById("dmx-grid");

  const advancedModal = document.getElementById("advanced-modal");
  const btnCloseAdvanced = document.getElementById("btn-close-advanced");
  const btnCancelAdvanced = document.getElementById("btn-cancel-advanced");
  const advancedForm = document.getElementById("advanced-form");
  const advOutputMode = document.getElementById("adv-output-mode");
  const advEnttecGroup = document.getElementById("adv-enttec-group");
  const advSerialSelect = document.getElementById("adv-serial-select");
  const btnRefreshSerial = document.getElementById("btn-refresh-serial");
  const advSerialCustom = document.getElementById("adv-serial-custom");
  const advEnttecUniverse = document.getElementById("adv-enttec-universe");
  const advPerPageIp = document.getElementById("adv-per-page-ip");
  const advPageIps = document.getElementById("adv-page-ips");
  const advError = document.getElementById("adv-error");

  const mobileModal = document.getElementById("mobile-modal");
  const btnCloseModal = document.getElementById("btn-close-modal");
  const qrContainer = document.getElementById("qr-container");
  const lanUrlList = document.getElementById("lan-url-list");

  const updateModal = document.getElementById("update-modal");
  const btnCloseUpdateModal = document.getElementById("btn-close-update-modal");
  const updateModalBody = document.getElementById("update-modal-body");

  const DEFAULT_ARTNET_PORT = 6454;

  function showToast(msg, variant = false) {
    toastEl.textContent = msg;
    const isError = variant === true || variant === "error";
    const isWarn = variant === "warn";
    toastEl.classList.toggle("error", isError);
    toastEl.classList.toggle("warn", isWarn);
    toastEl.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => {
      toastEl.hidden = true;
    }, (isError || isWarn) ? 4500 : 2200);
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

  function activeTargetEndpoint() {
    if (!appState) return { ip: "127.0.0.1", port: DEFAULT_ARTNET_PORT };
    if (appState.settings && appState.settings.per_page_ip) {
      const cur = currentPage();
      if (cur && cur.target_ip) {
        return { ip: cur.target_ip, port: cur.target_port || appState.port || DEFAULT_ARTNET_PORT };
      }
    }
    return { ip: appState.target_ip, port: appState.port || DEFAULT_ARTNET_PORT };
  }

  function activeTargetIp() {
    return activeTargetEndpoint().ip;
  }

  function formatEndpointInput(ip, port) {
    if (port && port !== DEFAULT_ARTNET_PORT) {
      return `${ip}:${port}`;
    }
    return ip;
  }

  function activeTargetDisplayValue() {
    const ep = activeTargetEndpoint();
    return formatEndpointInput(ep.ip, ep.port);
  }

  function updateStatusBar() {
    if (!appState) return;
    if (appState.last_error) {
      statusBar.classList.add("error");
      statusText.textContent = appState.last_error;
      return;
    }
    statusBar.classList.remove("error");
    const cfg = appState.settings;
    if (cfg && cfg.output_mode === "enttec_usb_pro") {
      statusText.textContent = `Output: Enttec DMX USB Pro (${cfg.serial_port || "unset"}, U:${cfg.enttec_universe})`;
      return;
    }
    const ep = activeTargetEndpoint();
    if (cfg && cfg.per_page_ip) {
      const cur = currentPage();
      const pName = cur ? cur.name : "Page";
      statusText.textContent = `Target (${pName}): ${ep.ip}:${ep.port}`;
      return;
    }
    statusText.textContent = `Target: ${ep.ip}:${ep.port}`;
  }

  function applySnapshot(snap, preferredPageId = null) {
    const prevPages = appState ? appState.pages : [];
    const prevActiveId = activePageId;
    appState = snap;
    if (preferredPageId && snap.pages.some((p) => p.id === preferredPageId)) {
      activePageId = preferredPageId;
    } else if (!activePageId || !snap.pages.some((p) => p.id === activePageId)) {
      const prevIdx = prevActiveId ? prevPages.findIndex((p) => p.id === prevActiveId) : -1;
      if (prevIdx >= 0 && snap.pages.length) {
        const nextIdx = Math.min(Math.max(0, prevIdx - 1), snap.pages.length - 1);
        activePageId = snap.pages[nextIdx].id;
      } else {
        activePageId = snap.pages.length ? snap.pages[0].id : null;
      }
    }

    if (document.activeElement !== targetIpInput) {
      targetIpInput.value = activeTargetDisplayValue();
    }
    updateStatusBar();
    renderPages();
    renderFaders();
    if (!visualizerPane.hidden) {
      syncVisualizerTargetOptions();
      fetchVisualizerDMX();
    }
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
        if (document.activeElement !== targetIpInput) {
          targetIpInput.value = activeTargetDisplayValue();
        }
        clearPollResult();
        updateStatusBar();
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
    const thumb = cardEl.querySelector(".fader-thumb");
    const valInput = cardEl.querySelector(".val-input");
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

  function createSpinbox(initialVal, min, max, inputClass, ariaLabel, onCommit) {
    const box = document.createElement("div");
    box.className = "spinbox";

    const input = document.createElement("input");
    input.type = "text";
    input.inputMode = "numeric";
    input.className = `spinbox-input ${inputClass || ""}`.trim();
    input.value = String(initialVal);
    input.setAttribute("aria-label", ariaLabel);

    const arrows = document.createElement("div");
    arrows.className = "spinbox-arrows";

    const btnUp = document.createElement("button");
    btnUp.type = "button";
    btnUp.className = "spinbox-btn";
    btnUp.textContent = "▲";
    btnUp.setAttribute("aria-label", `Increment ${ariaLabel}`);

    const btnDown = document.createElement("button");
    btnDown.type = "button";
    btnDown.className = "spinbox-btn";
    btnDown.textContent = "▼";
    btnDown.setAttribute("aria-label", `Decrement ${ariaLabel}`);

    const commit = (rawStr) => {
      const trimmed = String(rawStr).trim();
      if (!/^-?\d+$/.test(trimmed)) {
        onCommit(null, input);
        return;
      }
      onCommit(Number.parseInt(trimmed, 10), input);
    };

    btnUp.addEventListener("click", () => {
      const cur = Number.parseInt(input.value, 10);
      const next = Number.isNaN(cur) ? min : Math.min(max, cur + 1);
      input.value = String(next);
      onCommit(next, input);
    });

    btnDown.addEventListener("click", () => {
      const cur = Number.parseInt(input.value, 10);
      const next = Number.isNaN(cur) ? min : Math.max(min, cur - 1);
      input.value = String(next);
      onCommit(next, input);
    });

    input.addEventListener("keydown", (e) => {
      if (e.key === "Enter") {
        e.preventDefault();
        input.blur();
      } else if (e.key === "ArrowUp") {
        e.preventDefault();
        btnUp.click();
      } else if (e.key === "ArrowDown") {
        e.preventDefault();
        btnDown.click();
      }
    });

    input.addEventListener("blur", () => commit(input.value));

    arrows.append(btnUp, btnDown);
    box.append(input, arrows);
    return { box, input };
  }

  function buildFaderCard(pageId, fader) {
    // <fieldset> + <legend> mirrors ttk.LabelFrame(labelwidget=name_entry)
    const card = document.createElement("fieldset");
    card.className = "fader-card";
    card.dataset.faderId = fader.id;
    card.dataset.pageId = pageId;
    card.dataset.value = String(fader.value);

    const legend = document.createElement("legend");
    legend.className = "fader-legend";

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
    legend.appendChild(nameInput);

    // Universe label + spinbox
    const uniLabel = document.createElement("div");
    uniLabel.className = "field-caption";
    uniLabel.textContent = "Universe";

    const uniSpin = createSpinbox(fader.universe, 0, MAX_UNIVERSE, "uni-input", "Universe", async (val, inp) => {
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

    // Channel label + spinbox
    const chLabel = document.createElement("div");
    chLabel.className = "field-caption";
    chLabel.textContent = "Channel";

    const chSpin = createSpinbox(fader.channel, MIN_CHANNEL, MAX_CHANNEL, "ch-input", "Channel", async (val, inp) => {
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

    // Vertical tk.Scale style slider (multi-touch via Pointer Events)
    const trackWrap = document.createElement("div");
    trackWrap.className = "fader-track-wrap";
    trackWrap.setAttribute("role", "slider");
    trackWrap.setAttribute("aria-label", `${fader.name} Value`);
    trackWrap.setAttribute("aria-valuemin", "0");
    trackWrap.setAttribute("aria-valuemax", String(MAX_DMX));
    trackWrap.setAttribute("aria-valuenow", String(fader.value));
    trackWrap.tabIndex = 0;

    const rail = document.createElement("div");
    rail.className = "fader-rail";

    const thumb = document.createElement("div");
    thumb.className = "fader-thumb";

    rail.appendChild(thumb);
    trackWrap.appendChild(rail);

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
      if (!visualizerPane.hidden && fader.universe === vizUniverse && fader.channel >= 1 && fader.channel <= 512) {
        if (!vizTargetIp || activeTargetIp() === vizTargetIp) {
          updateVisualizerCell(fader.channel - 1, val);
          updateVisualizerActiveCount();
        }
      }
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
        // Ignore synthetic event errors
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

    // Value spinbox
    const valSpin = createSpinbox(fader.value, 0, MAX_DMX, "val-input", "Value", (val, inp) => {
      if (val === null) {
        inp.value = String(fader.value);
        return;
      }
      const clamped = Math.max(0, Math.min(MAX_DMX, val));
      inp.value = String(clamped);
      applyLocalValue(clamped, true);
    });

    // Delete button ("×")
    const delBtn = document.createElement("button");
    delBtn.type = "button";
    delBtn.className = "ttk-btn fader-delete";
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

    card.append(legend, uniLabel, uniSpin.box, chLabel, chSpin.box, trackWrap, valSpin.box, delBtn);
    setFaderVisual(card, fader.value);
    return card;
  }

  function renderFaders() {
    const cur = currentPage();
    faderStrip.innerHTML = "";
    if (!cur || !cur.faders.length) {
      emptyHint.hidden = false;
      return;
    }
    emptyHint.hidden = true;
    const frag = document.createDocumentFragment();
    for (const fader of cur.faders) {
      frag.appendChild(buildFaderCard(cur.id, fader));
    }
    faderStrip.appendChild(frag);
  }

  // Horizontal mousewheel scroll on fader deck (matching v0.1.4)
  faderDeck.addEventListener("wheel", (e) => {
    if (faderDeck.scrollWidth <= faderDeck.clientWidth) return;
    const delta = Math.abs(e.deltaY) >= Math.abs(e.deltaX) ? e.deltaY : e.deltaX;
    if (delta !== 0) {
      e.preventDefault();
      faderDeck.scrollLeft += delta;
    }
  }, { passive: false });

  // Target IP suggestions & commit
  let ipSuggestions = [];
  let visibleSuggestions = [];
  let activeSuggestionIdx = -1;
  let ipTypedSinceFocus = false;

  function clearPollResult() {
    pollResultEl.textContent = "";
    pollResultEl.className = "poll-result";
    pollResultEl.title = "";
  }

  async function refreshIpSuggestions() {
    try {
      const res = await apiRequest("/api/ip-suggestions");
      if (res && Array.isArray(res.suggestions)) {
        ipSuggestions = res.suggestions;
      }
    } catch {
      // Non-fatal
    }
  }

  function closeIpSuggestions() {
    ipSuggestionsEl.hidden = true;
    targetIpInput.setAttribute("aria-expanded", "false");
    activeSuggestionIdx = -1;
  }

  function renderIpSuggestions() {
    const query = ipTypedSinceFocus ? targetIpInput.value.trim().toLowerCase() : "";
    visibleSuggestions = ipSuggestions.filter((item) => {
      if (!query) return true;
      return item.ip.toLowerCase().includes(query) || item.label.toLowerCase().includes(query);
    });

    if (!visibleSuggestions.length) {
      closeIpSuggestions();
      return;
    }

    if (activeSuggestionIdx >= visibleSuggestions.length) {
      activeSuggestionIdx = visibleSuggestions.length - 1;
    }

    ipSuggestionsEl.innerHTML = "";
    visibleSuggestions.forEach((item, idx) => {
      const row = document.createElement("div");
      row.className = "ip-suggest-item" + (idx === activeSuggestionIdx ? " active" : "");
      row.setAttribute("role", "option");
      row.dataset.kind = item.kind;

      const ipSpan = document.createElement("span");
      ipSpan.className = "ip-suggest-ip";
      ipSpan.textContent = item.ip;

      const lblSpan = document.createElement("span");
      lblSpan.className = "ip-suggest-label";
      lblSpan.textContent = item.label;

      row.append(ipSpan, lblSpan);

      // Select before input blur fires
      row.addEventListener("pointerdown", (e) => {
        e.preventDefault();
        selectIpSuggestion(item.ip);
      });

      ipSuggestionsEl.appendChild(row);
    });

    ipSuggestionsEl.hidden = false;
    targetIpInput.setAttribute("aria-expanded", "true");
  }

  async function selectIpSuggestion(ip) {
    targetIpInput.value = ip;
    ipTypedSinceFocus = false;
    closeIpSuggestions();
    await commitTargetIp();
    targetIpInput.blur();
  }

  let committingIp = false;
  async function commitTargetIp() {
    if (committingIp) return;
    const raw = targetIpInput.value.trim();
    const expectedCurrent = activeTargetDisplayValue();
    if (appState && raw === expectedCurrent) {
      targetIpInput.value = expectedCurrent;
      return;
    }
    committingIp = true;
    try {
      const perPage = Boolean(appState && appState.settings && appState.settings.per_page_ip);
      const cur = currentPage();
      const url = (perPage && cur)
        ? `/api/pages/${encodeURIComponent(cur.id)}/target-ip`
        : "/api/target-ip";
      const snap = await apiRequest(url, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ target_ip: targetIpInput.value }),
      });
      clearPollResult();
      applySnapshot(snap, activePageId);
      const applied = activeTargetEndpoint();
      targetIpInput.value = formatEndpointInput(applied.ip, applied.port);
      if (applied.port !== DEFAULT_ARTNET_PORT) {
        showToast(`Warning: Port ${applied.port} applied (default 6454 is recommended for Art-Net).`, "warn");
      }
    } catch (err) {
      showToast(`Invalid IP: ${err.message}`, true);
      if (appState) targetIpInput.value = activeTargetDisplayValue();
    } finally {
      committingIp = false;
    }
  }

  targetIpInput.addEventListener("focus", async () => {
    ipTypedSinceFocus = false;
    activeSuggestionIdx = -1;
    renderIpSuggestions();
    await refreshIpSuggestions();
    if (document.activeElement === targetIpInput) {
      renderIpSuggestions();
    }
  });

  targetIpInput.addEventListener("input", () => {
    ipTypedSinceFocus = true;
    activeSuggestionIdx = -1;
    renderIpSuggestions();
  });

  targetIpInput.addEventListener("keydown", (e) => {
    if (ipSuggestionsEl.hidden || !visibleSuggestions.length) return;
    if (e.key === "ArrowDown") {
      e.preventDefault();
      activeSuggestionIdx = (activeSuggestionIdx + 1) % visibleSuggestions.length;
      renderIpSuggestions();
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      activeSuggestionIdx = activeSuggestionIdx <= 0 ? visibleSuggestions.length - 1 : activeSuggestionIdx - 1;
      renderIpSuggestions();
    } else if (e.key === "Escape") {
      e.preventDefault();
      closeIpSuggestions();
    } else if (e.key === "Enter" && activeSuggestionIdx >= 0) {
      e.preventDefault();
      selectIpSuggestion(visibleSuggestions[activeSuggestionIdx].ip);
    }
  });

  ipForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    closeIpSuggestions();
    await commitTargetIp();
    targetIpInput.blur();
  });

  targetIpInput.addEventListener("blur", () => {
    closeIpSuggestions();
    commitTargetIp();
  });

  // Inline Art-Net ArtPoll (no popup modal)
  btnPoll.addEventListener("click", async () => {
    btnPoll.disabled = true;
    const origText = btnPoll.textContent;
    btnPoll.textContent = "Polling...";
    clearPollResult();
    try {
      const ep = activeTargetEndpoint();
      const res = await apiRequest("/api/poll", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ target_ip: `${ep.ip}:${ep.port}` }),
      });
      if (Array.isArray(res.suggestions)) {
        ipSuggestions = res.suggestions;
      }
      if (res.ok) {
        pollResultEl.textContent = "OK";
        pollResultEl.className = "poll-result ok";
        pollResultEl.title = `ArtPollReply OK (${(res.nodes && res.nodes.length) || 1} node(s))`;
      } else {
        pollResultEl.textContent = "Failed";
        pollResultEl.className = "poll-result fail";
        pollResultEl.title = (res.nodes && res.nodes.length)
          ? `No ArtPollReply from target (${res.nodes.length} node(s) added to IP suggestions)`
          : "No ArtPollReply received";
      }
    } catch (err) {
      pollResultEl.textContent = "Failed";
      pollResultEl.className = "poll-result fail";
      pollResultEl.title = err.message;
    } finally {
      btnPoll.disabled = false;
      btnPoll.textContent = origText;
    }
  });

  btnAddFader.addEventListener("click", async () => {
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
  });

  btnAddPage.addEventListener("click", async () => {
    try {
      const res = await apiRequest("/api/pages", { method: "POST" });
      applySnapshot(res.snapshot, res.page.id);
    } catch (err) {
      showToast(err.message, true);
    }
  });

  let committingPageName = false;
  async function commitPageName() {
    if (committingPageName) return;
    const cur = currentPage();
    if (!cur) return;
    const trimmed = pageNameInput.value.trim();
    if (!trimmed || trimmed === cur.name) {
      pageNameInput.value = cur.name;
      return;
    }
    committingPageName = true;
    try {
      const snap = await apiRequest(`/api/pages/${encodeURIComponent(cur.id)}`, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ name: trimmed }),
      });
      applySnapshot(snap, activePageId);
    } catch (err) {
      pageNameInput.value = cur.name;
      showToast(err.message, true);
    } finally {
      committingPageName = false;
    }
  }

  renamePageForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    await commitPageName();
    pageNameInput.blur();
  });
  pageNameInput.addEventListener("blur", commitPageName);

  let deletingPage = false;
  btnDeletePage.addEventListener("click", async () => {
    if (deletingPage) return;
    const cur = currentPage();
    if (!cur || appState.pages.length <= 1) return;
    if (cur.faders.length > 0 && !window.confirm(`Delete page '${cur.name}'?`)) {
      return;
    }
    deletingPage = true;
    try {
      const snap = await apiRequest(`/api/pages/${encodeURIComponent(cur.id)}`, {
        method: "DELETE",
      });
      applySnapshot(snap);
    } catch (err) {
      showToast(err.message, true);
    } finally {
      deletingPage = false;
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
    } catch (err) {
      showToast(`Import Failed: ${err.message}`, true);
    }
  });

  btnExport.addEventListener("click", () => {
    window.location.href = "/api/export";
  });

  // =========================
  // DMX Monitor (32x16 = 512ch, resizable right pane / mobile landscape fullscreen)
  // =========================
  let vizUniverse = 0;
  let vizTargetIp = "";
  let vizWidthPct = 50;
  let vizCells = null; // 512 cached cell refs
  let vizValues = new Uint8Array(512);

  // Build fader-style Universe spinbox (▲▼ buttons)
  const vizUniverseSpin = createSpinbox(0, 0, MAX_UNIVERSE, "uni-input", "DMX Monitor Universe", (val, inp) => {
    if (val === null || val < 0 || val > MAX_UNIVERSE) {
      inp.value = String(vizUniverse);
      return;
    }
    vizUniverse = val;
    inp.value = String(val);
    fetchVisualizerDMX();
  });
  vizUniverseSpinboxHost.appendChild(vizUniverseSpin.box);

  // Draggable vertical splitter to resize DMX Monitor width
  let splitDragPointerId = null;
  paneSplitter.addEventListener("pointerdown", (e) => {
    if (e.button !== 0 && e.pointerType === "mouse") return;
    e.preventDefault();
    splitDragPointerId = e.pointerId;
    paneSplitter.classList.add("dragging");
    try {
      paneSplitter.setPointerCapture(e.pointerId);
    } catch {
      // Ignore
    }
  });

  paneSplitter.addEventListener("pointermove", (e) => {
    if (e.pointerId !== splitDragPointerId) return;
    const rect = notebookBody.getBoundingClientRect();
    if (rect.width <= 0) return;
    const rightWidth = rect.right - e.clientX;
    const pct = Math.max(20, Math.min(85, (rightWidth / rect.width) * 100));
    vizWidthPct = pct;
    visualizerPane.style.flexBasis = `${pct.toFixed(1)}%`;
  });

  const endSplitDrag = (e) => {
    if (e.pointerId !== splitDragPointerId) return;
    splitDragPointerId = null;
    paneSplitter.classList.remove("dragging");
    try {
      paneSplitter.releasePointerCapture(e.pointerId);
    } catch {
      // Ignore
    }
  };
  paneSplitter.addEventListener("pointerup", endSplitDrag);
  paneSplitter.addEventListener("pointercancel", endSplitDrag);

  function ensureVisualizerGrid() {
    if (vizCells) return;
    vizCells = new Array(512);
    const frag = document.createDocumentFragment();
    for (let i = 0; i < 512; i++) {
      const ch = i + 1;
      const cell = document.createElement("div");
      cell.className = "dmx-cell";
      if (ch % 8 === 0 && ch % 32 !== 0) {
        cell.classList.add("col-group-end");
      }
      const row = Math.floor(i / 32);
      if ((row + 1) % 4 === 0 && row < 15) {
        cell.classList.add("row-group-end");
      }

      const bar = document.createElement("div");
      bar.className = "dmx-cell-bar";

      const chLbl = document.createElement("span");
      chLbl.className = "dmx-cell-ch";
      chLbl.textContent = String(ch);

      const valLbl = document.createElement("span");
      valLbl.className = "dmx-cell-val";
      valLbl.textContent = "0";

      cell.append(bar, chLbl, valLbl);
      frag.appendChild(cell);
      vizCells[i] = { cell, bar, valLbl };
    }
    dmxGrid.appendChild(frag);
  }

  function findFaderNameForChannel(universe, channel) {
    if (!appState) return "";
    const perPage = Boolean(appState.settings && appState.settings.per_page_ip);
    for (const p of appState.pages) {
      if (perPage && vizTargetIp && p.target_ip !== vizTargetIp) continue;
      for (const f of p.faders) {
        if (f.universe === universe && f.channel === channel) {
          return f.name;
        }
      }
    }
    return "";
  }

  function updateVisualizerCell(channelIndex, val) {
    if (!vizCells) return;
    const clamped = Math.max(0, Math.min(MAX_DMX, val));
    vizValues[channelIndex] = clamped;
    const ref = vizCells[channelIndex];
    const pct = (clamped / MAX_DMX) * 100;
    ref.bar.style.height = `${pct.toFixed(1)}%`;
    ref.valLbl.textContent = String(clamped);
    ref.cell.classList.toggle("active", clamped > 0);
    ref.cell.classList.toggle("full", clamped === MAX_DMX);

    const ch = channelIndex + 1;
    const fname = findFaderNameForChannel(vizUniverse, ch);
    ref.cell.title = fname
      ? `U:${vizUniverse} CH:${ch} = ${clamped} — ${fname}`
      : `U:${vizUniverse} CH:${ch} = ${clamped}`;
  }

  function updateVisualizerActiveCount() {
    let active = 0;
    for (let i = 0; i < 512; i++) {
      if (vizValues[i] > 0) active++;
    }
    vizActiveCount.textContent = `${active}/512`;
  }

  function renderVisualizerPills(activeUniverses) {
    vizUniversePills.innerHTML = "";
    const list = (activeUniverses && activeUniverses.length) ? activeUniverses : [0];
    for (const u of list) {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "viz-pill" + (u === vizUniverse ? " active" : "");
      btn.textContent = `U${u}`;
      btn.addEventListener("click", () => {
        vizUniverse = u;
        vizUniverseSpin.input.value = String(u);
        fetchVisualizerDMX();
      });
      vizUniversePills.appendChild(btn);
    }
  }

  function syncVisualizerTargetOptions() {
    const perPage = Boolean(appState && appState.settings && appState.settings.per_page_ip);
    if (!perPage) {
      vizTargetGroup.hidden = true;
      vizTargetIp = "";
      return;
    }
    vizTargetGroup.hidden = false;
    const ips = [];
    const seen = new Set();
    for (const p of appState.pages) {
      const ip = p.target_ip || appState.target_ip;
      if (!seen.has(ip)) {
        seen.add(ip);
        ips.push(ip);
      }
    }
    vizTargetSelect.innerHTML = "";
    const allOpt = document.createElement("option");
    allOpt.value = "";
    allOpt.textContent = "All (HTP)";
    vizTargetSelect.appendChild(allOpt);
    for (const ip of ips) {
      const opt = document.createElement("option");
      opt.value = ip;
      opt.textContent = ip;
      vizTargetSelect.appendChild(opt);
    }
    if (vizTargetIp && !seen.has(vizTargetIp)) {
      vizTargetIp = activeTargetIp();
    }
    vizTargetSelect.value = vizTargetIp;
  }

  async function fetchVisualizerDMX() {
    ensureVisualizerGrid();
    try {
      const params = new URLSearchParams({ universe: String(vizUniverse) });
      if (vizTargetIp) params.set("target_ip", vizTargetIp);
      const data = await apiRequest(`/api/dmx?${params.toString()}`);
      renderVisualizerPills(data.active_universes);
      for (let i = 0; i < 512; i++) {
        updateVisualizerCell(i, data.values[i] || 0);
      }
      updateVisualizerActiveCount();
    } catch (err) {
      showToast(err.message, true);
    }
  }

  function setVisualizerOpen(open) {
    visualizerPane.hidden = !open;
    paneSplitter.hidden = !open;
    btnVisualizer.classList.toggle("active", open);
    btnVisualizer.setAttribute("aria-pressed", open ? "true" : "false");
    if (open) {
      visualizerPane.style.flexBasis = `${vizWidthPct.toFixed(1)}%`;
      const cur = currentPage();
      if (cur && cur.faders.length) {
        vizUniverse = cur.faders[0].universe;
      }
      vizUniverseSpin.input.value = String(vizUniverse);
      if (appState && appState.settings && appState.settings.per_page_ip) {
        vizTargetIp = activeTargetIp();
      } else {
        vizTargetIp = "";
      }
      syncVisualizerTargetOptions();
      fetchVisualizerDMX();
      // Best-effort landscape lock on mobile browsers that support it (CSS rotation handles the rest)
      if (window.matchMedia("(max-width: 900px)").matches && screen.orientation && screen.orientation.lock) {
        screen.orientation.lock("landscape").catch(() => {});
      }
    } else if (screen.orientation && screen.orientation.unlock) {
      try {
        screen.orientation.unlock();
      } catch {
        // Ignore
      }
    }
  }

  btnVisualizer.addEventListener("click", () => {
    setVisualizerOpen(visualizerPane.hidden);
  });

  btnCloseVisualizer.addEventListener("click", () => setVisualizerOpen(false));

  vizTargetSelect.addEventListener("change", () => {
    vizTargetIp = vizTargetSelect.value;
    fetchVisualizerDMX();
  });

  // =========================
  // Advanced Settings Modal
  // =========================
  function syncAdvancedSections() {
    const isEnttec = advOutputMode.value === "enttec_usb_pro";
    advEnttecGroup.hidden = !isEnttec;
    const perPageEnabled = advPerPageIp.checked;
    advPageIps.classList.toggle("is-disabled", !perPageEnabled);
    const inputs = advPageIps.querySelectorAll(".adv-page-ip-input");
    for (const inp of inputs) {
      inp.disabled = !perPageEnabled;
    }
  }

  async function refreshSerialPorts(preferredPort = "") {
    btnRefreshSerial.disabled = true;
    try {
      const res = await apiRequest("/api/serial-ports");
      const ports = (res && Array.isArray(res.ports)) ? res.ports : [];
      advSerialSelect.innerHTML = "";
      if (!ports.length) {
        const opt = document.createElement("option");
        opt.value = "";
        opt.textContent = "(No COM / serial ports detected)";
        advSerialSelect.appendChild(opt);
      } else {
        const placeholder = document.createElement("option");
        placeholder.value = "";
        placeholder.textContent = "-- Select Serial Port --";
        advSerialSelect.appendChild(placeholder);
        for (const port of ports) {
          const opt = document.createElement("option");
          opt.value = port;
          opt.textContent = port;
          advSerialSelect.appendChild(opt);
        }
      }
      if (preferredPort && ports.includes(preferredPort)) {
        advSerialSelect.value = preferredPort;
      }
    } catch {
      // Non-fatal
    } finally {
      btnRefreshSerial.disabled = false;
    }
  }

  function renderAdvancedPageIPs() {
    advPageIps.innerHTML = "";
    if (!appState) return;
    for (const p of appState.pages) {
      const row = document.createElement("div");
      row.className = "adv-page-ip-row";

      const nameSpan = document.createElement("span");
      nameSpan.className = "adv-page-ip-name";
      nameSpan.textContent = p.name;

      const inp = document.createElement("input");
      inp.type = "text";
      inp.inputMode = "text";
      inp.className = "ttk-entry adv-page-ip-input";
      inp.dataset.pageId = p.id;
      inp.value = formatEndpointInput(p.target_ip || appState.target_ip, p.target_port || appState.port || DEFAULT_ARTNET_PORT);

      row.append(nameSpan, inp);
      advPageIps.appendChild(row);
    }
  }

  async function openAdvancedModal() {
    if (!appState) return;
    const cfg = appState.settings || {
      output_mode: "artnet",
      serial_port: "",
      enttec_universe: 0,
      per_page_ip: false,
    };
    advError.hidden = true;
    advError.textContent = "";
    advOutputMode.value = cfg.output_mode || "artnet";
    advSerialCustom.value = cfg.serial_port || "";
    advEnttecUniverse.value = String(cfg.enttec_universe || 0);
    advPerPageIp.checked = Boolean(cfg.per_page_ip);
    renderAdvancedPageIPs();
    syncAdvancedSections();
    advancedModal.hidden = false;
    await refreshSerialPorts(cfg.serial_port || "");
  }

  btnAdvanced.addEventListener("click", openAdvancedModal);
  btnCloseAdvanced.addEventListener("click", () => { advancedModal.hidden = true; });
  btnCancelAdvanced.addEventListener("click", () => { advancedModal.hidden = true; });
  advancedModal.addEventListener("click", (e) => {
    if (e.target === advancedModal) advancedModal.hidden = true;
  });

  advOutputMode.addEventListener("change", syncAdvancedSections);
  advPerPageIp.addEventListener("change", syncAdvancedSections);
  btnRefreshSerial.addEventListener("click", () => refreshSerialPorts(advSerialCustom.value.trim()));
  advSerialSelect.addEventListener("change", () => {
    if (advSerialSelect.value) {
      advSerialCustom.value = advSerialSelect.value;
    }
  });

  advancedForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    advError.hidden = true;
    advError.textContent = "";

    const enttecUni = Number.parseInt(advEnttecUniverse.value.trim(), 10);
    if (Number.isNaN(enttecUni) || enttecUni < 0 || enttecUni > MAX_UNIVERSE) {
      advError.textContent = `Output Universe must be between 0 and ${MAX_UNIVERSE}.`;
      advError.hidden = false;
      return;
    }

    const serialPort = advSerialCustom.value.trim() || advSerialSelect.value.trim();
    const payload = {
      output_mode: advOutputMode.value,
      serial_port: serialPort,
      enttec_universe: enttecUni,
      per_page_ip: advPerPageIp.checked,
    };

    try {
      let snap = await apiRequest("/api/settings", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      });

      let nonDefaultPortApplied = null;
      if (advPerPageIp.checked) {
        const inputs = advPageIps.querySelectorAll(".adv-page-ip-input");
        for (const inp of inputs) {
          const pid = inp.dataset.pageId;
          const ipVal = inp.value.trim();
          const existingPage = snap.pages.find((p) => p.id === pid);
          const existingStr = existingPage
            ? formatEndpointInput(existingPage.target_ip, existingPage.target_port || DEFAULT_ARTNET_PORT)
            : "";
          if (existingPage && ipVal !== existingStr) {
            snap = await apiRequest(`/api/pages/${encodeURIComponent(pid)}/target-ip`, {
              method: "PUT",
              headers: { "Content-Type": "application/json" },
              body: JSON.stringify({ target_ip: ipVal }),
            });
            const updatedPage = snap.pages.find((p) => p.id === pid);
            if (updatedPage && updatedPage.target_port && updatedPage.target_port !== DEFAULT_ARTNET_PORT) {
              nonDefaultPortApplied = updatedPage.target_port;
            }
          }
        }
      }

      applySnapshot(snap, activePageId);
      targetIpInput.value = activeTargetDisplayValue();
      advancedModal.hidden = true;
      if (nonDefaultPortApplied !== null) {
        showToast(`Warning: Port ${nonDefaultPortApplied} applied (default 6454 is recommended for Art-Net).`, "warn");
      }
    } catch (err) {
      advError.textContent = err.message;
      advError.hidden = false;
    }
  });

  // Escape closes any open modal
  document.addEventListener("keydown", (e) => {
    if (e.key !== "Escape") return;
    if (!advancedModal.hidden) advancedModal.hidden = true;
    if (!mobileModal.hidden) mobileModal.hidden = true;
    if (!updateModal.hidden) updateModal.hidden = true;
  });

  // Mobile / QR Modal
  function renderQR(url) {
    if (window.MiniQR && url) {
      const svg = window.MiniQR.renderSVG(url);
      qrContainer.innerHTML = svg || "<span>URL too long for QR</span>";
    } else {
      qrContainer.innerHTML = "<span>No LAN IP detected</span>";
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
      copyBtn.className = "ttk-btn";
      copyBtn.textContent = "Copy";
      copyBtn.addEventListener("click", async () => {
        try {
          await navigator.clipboard.writeText(url);
          showToast("Copied URL");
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
        link.className = "ttk-btn";
        link.textContent = "GitHub Release";
        actions.appendChild(link);

        if (res.self_update_supported) {
          const applyBtn = document.createElement("button");
          applyBtn.type = "button";
          applyBtn.className = "ttk-btn";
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
  function connectSSE() {
    if (eventSource) {
      eventSource.close();
    }
    syncStatus.textContent = "";
    syncStatus.classList.remove("error");
    eventSource = new EventSource("/api/events");

    let hadDisconnect = false;
    eventSource.onopen = async () => {
      syncStatus.textContent = "";
      syncStatus.classList.remove("error");
      if (hadDisconnect) {
        hadDisconnect = false;
        try {
          const freshInfo = await apiRequest("/api/info");
          if (serverInfo && freshInfo && freshInfo.version && freshInfo.version !== serverInfo.version) {
            window.location.reload();
            return;
          }
        } catch {
          // Non-fatal
        }
      }
    };

    eventSource.onmessage = (e) => {
      try {
        const ev = JSON.parse(e.data);
        if (ev.type === "state" && ev.snapshot) {
          applySnapshot(ev.snapshot, activePageId);
        } else if (ev.type === "fader_value") {
          const evVal = ev.value ?? 0;
          const evUni = ev.universe ?? 0;
          if (ev.client_id === clientId && activeDrags.has(ev.fader_id)) {
            if (!visualizerPane.hidden && evUni === vizUniverse && ev.channel >= 1 && ev.channel <= 512) {
              if (!vizTargetIp || ev.target_ip === vizTargetIp) {
                updateVisualizerCell(ev.channel - 1, evVal);
                updateVisualizerActiveCount();
              }
            }
            return;
          }
          if (appState) {
            const p = appState.pages.find((pg) => pg.id === ev.page_id);
            const f = p && p.faders.find((fd) => fd.id === ev.fader_id);
            if (f) f.value = evVal;
          }
          if (ev.page_id === activePageId && !activeDrags.has(ev.fader_id)) {
            const card = faderStrip.querySelector(`.fader-card[data-fader-id="${CSS.escape(ev.fader_id)}"]`);
            if (card) setFaderVisual(card, evVal);
          }
          if (!visualizerPane.hidden && evUni === vizUniverse && ev.channel >= 1 && ev.channel <= 512) {
            if (!vizTargetIp || ev.target_ip === vizTargetIp) {
              updateVisualizerCell(ev.channel - 1, evVal);
              updateVisualizerActiveCount();
            }
          }
        }
      } catch {
        // Ignore malformed messages
      }
    };

    eventSource.onerror = () => {
      hadDisconnect = true;
      syncStatus.textContent = "Reconnecting...";
      syncStatus.classList.add("error");
    };
  }

  async function init() {
    try {
      serverInfo = await apiRequest("/api/info");
      if (serverInfo && serverInfo.version) {
        document.title = `Simple ArtNet Sender v${serverInfo.version}`;
      }
    } catch {
      // Non-fatal
    }
    refreshIpSuggestions();
    connectSSE();
  }

  window.addEventListener("pagehide", () => {
    if (eventSource) {
      eventSource.close();
      eventSource = null;
    }
  });

  init();
})();
