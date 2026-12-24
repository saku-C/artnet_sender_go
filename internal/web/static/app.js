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
  const sendModeSelect = document.getElementById("send-mode");
  const targetIpInput = document.getElementById("target-ip");
  const btnPoll = document.getElementById("btn-poll");
  const btnAddFader = document.getElementById("btn-add-fader");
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
  const syncStatus = document.getElementById("sync-status");
  const faderDeck = document.getElementById("fader-deck");
  const faderStrip = document.getElementById("fader-strip");
  const emptyHint = document.getElementById("empty-hint");
  const toastEl = document.getElementById("toast");

  const mobileModal = document.getElementById("mobile-modal");
  const btnCloseModal = document.getElementById("btn-close-modal");
  const qrContainer = document.getElementById("qr-container");
  const lanUrlList = document.getElementById("lan-url-list");

  const pollModal = document.getElementById("poll-modal");
  const btnClosePollModal = document.getElementById("btn-close-poll-modal");
  const pollModalBody = document.getElementById("poll-modal-body");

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
    }, isError ? 4200 : 2200);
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
      const modeLabel = appState.send_mode === "broadcast" ? " (Broadcast)" : "";
      statusText.textContent = `Target: ${appState.target_ip}:${appState.port}${modeLabel}`;
    }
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
      targetIpInput.value = snap.target_ip;
    }
    if (snap.send_mode && sendModeSelect.value !== snap.send_mode) {
      sendModeSelect.value = snap.send_mode;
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

  // Actions
  let committingIp = false;
  async function commitTargetIp() {
    if (committingIp) return;
    const raw = targetIpInput.value.trim();
    if (appState && raw === appState.target_ip) {
      targetIpInput.value = appState.target_ip;
      return;
    }
    committingIp = true;
    try {
      const snap = await apiRequest("/api/target-ip", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ target_ip: targetIpInput.value }),
      });
      targetIpInput.value = snap.target_ip;
      applySnapshot(snap, activePageId);
    } catch (err) {
      showToast(`Invalid IP: ${err.message}`, true);
      if (appState) targetIpInput.value = appState.target_ip;
    } finally {
      committingIp = false;
    }
  }

  ipForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    await commitTargetIp();
    targetIpInput.blur();
  });
  targetIpInput.addEventListener("blur", commitTargetIp);

  sendModeSelect.addEventListener("change", async () => {
    try {
      const snap = await apiRequest("/api/send-mode", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ mode: sendModeSelect.value }),
      });
      targetIpInput.value = snap.target_ip;
      applySnapshot(snap, activePageId);
    } catch (err) {
      showToast(err.message, true);
      if (appState && appState.send_mode) {
        sendModeSelect.value = appState.send_mode;
      }
    }
  });

  // Art-Net ArtPoll & Ping
  btnClosePollModal.addEventListener("click", () => { pollModal.hidden = true; });
  pollModal.addEventListener("click", (e) => {
    if (e.target === pollModal) pollModal.hidden = true;
  });

  function renderPollResult(res) {
    pollModalBody.innerHTML = "";

    const summary = document.createElement("div");
    summary.className = "poll-summary";

    const targetRow = document.createElement("div");
    targetRow.className = "poll-row";
    const sentList = (res.sent_to && res.sent_to.length) ? res.sent_to.join(", ") : res.target_ip;
    targetRow.innerHTML = `<span>ArtPoll 送信先 (${res.mode === "broadcast" ? "Broadcast" : "Unicast"})</span><code>${sentList}:6454</code>`;
    summary.appendChild(targetRow);

    if (res.ping && res.ping.attempted) {
      const pingRow = document.createElement("div");
      pingRow.className = "poll-row";
      const label = document.createElement("span");
      label.textContent = "ICMP Ping";
      const val = document.createElement("span");
      if (res.ping.reachable) {
        val.className = "poll-ok";
        val.textContent = res.ping.rtt_ms != null ? `OK (${res.ping.rtt_ms} ms)` : "OK";
      } else {
        val.className = "poll-fail";
        val.textContent = "応答なし";
      }
      pingRow.append(label, val);
      summary.appendChild(pingRow);
    }

    const artRow = document.createElement("div");
    artRow.className = "poll-row";
    const artLbl = document.createElement("span");
    artLbl.textContent = "ArtPollReply";
    const artVal = document.createElement("span");
    if (res.nodes && res.nodes.length > 0) {
      artVal.className = "poll-ok";
      artVal.textContent = `${res.nodes.length} 台検出`;
    } else {
      artVal.className = "poll-warn";
      artVal.textContent = "応答なし";
    }
    artRow.append(artLbl, artVal);
    summary.appendChild(artRow);

    pollModalBody.appendChild(summary);

    if (res.nodes && res.nodes.length > 0) {
      const list = document.createElement("div");
      list.className = "poll-node-list";
      for (const node of res.nodes) {
        const item = document.createElement("div");
        item.className = "poll-node";

        const info = document.createElement("div");
        info.className = "poll-node-info";

        const title = document.createElement("div");
        title.className = "poll-node-title";
        title.textContent = node.short_name || node.long_name || node.ip;

        const metaParts = [`${node.ip}:${node.port}`, `${node.rtt_ms} ms`];
        if (node.output_universes && node.output_universes.length) {
          metaParts.push(`Out U:${node.output_universes.join(",")}`);
        }
        if (node.long_name && node.long_name !== node.short_name) {
          metaParts.push(node.long_name);
        }

        const meta = document.createElement("div");
        meta.className = "poll-node-meta";
        meta.textContent = metaParts.join(" · ");

        info.append(title, meta);

        const useBtn = document.createElement("button");
        useBtn.type = "button";
        useBtn.className = "ttk-btn";
        useBtn.textContent = "Use";
        useBtn.addEventListener("click", async () => {
          try {
            const snap = await apiRequest("/api/target-ip", {
              method: "PUT",
              headers: { "Content-Type": "application/json" },
              body: JSON.stringify({ target_ip: node.ip }),
            });
            targetIpInput.value = snap.target_ip;
            applySnapshot(snap, activePageId);
            pollModal.hidden = true;
            showToast(`Target IP: ${node.ip}`);
          } catch (err) {
            showToast(err.message, true);
          }
        });

        item.append(info, useBtn);
        list.appendChild(item);
      }
      pollModalBody.appendChild(list);
    } else {
      const note = document.createElement("p");
      note.className = "modal-desc";
      note.textContent = "ArtPollReply は返りませんでした（ArtDMX 受信のみ実装した簡易受信機は ArtPoll に応答しないことがあります）。";
      pollModalBody.appendChild(note);
    }

    const actions = document.createElement("div");
    actions.className = "modal-actions";

    if (res.mode !== "broadcast") {
      const scanBtn = document.createElement("button");
      scanBtn.type = "button";
      scanBtn.className = "ttk-btn";
      scanBtn.textContent = "LAN 全体をスキャン";
      scanBtn.addEventListener("click", () => runPoll(true));
      actions.appendChild(scanBtn);
    }

    const retryBtn = document.createElement("button");
    retryBtn.type = "button";
    retryBtn.className = "ttk-btn";
    retryBtn.textContent = "再チェック";
    retryBtn.addEventListener("click", () => runPoll(res.mode === "broadcast"));
    actions.appendChild(retryBtn);

    pollModalBody.appendChild(actions);
  }

  async function runPoll(broadcastScan = false) {
    btnPoll.disabled = true;
    const origText = btnPoll.textContent;
    btnPoll.textContent = "Polling...";
    pollModalBody.innerHTML = `<p class="modal-desc">${broadcastScan ? "LAN 全体に ArtPoll を送信中..." : "ArtPoll / Ping を実行中..."}</p>`;
    pollModal.hidden = false;
    try {
      const res = await apiRequest("/api/poll", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ broadcast_scan: broadcastScan }),
      });
      renderPollResult(res);
    } catch (err) {
      pollModalBody.innerHTML = `<p class="modal-desc poll-fail">ArtPoll failed: ${err.message}</p>`;
    } finally {
      btnPoll.disabled = false;
      btnPoll.textContent = origText;
    }
  }

  btnPoll.addEventListener("click", () => runPoll(false));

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

    eventSource.onopen = () => {
      syncStatus.textContent = "";
      syncStatus.classList.remove("error");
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
