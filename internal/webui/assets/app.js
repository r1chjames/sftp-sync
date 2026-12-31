import { buildWizardView } from "./wizard.js";

const state = {
  csrfToken: null,
  jobs: [],
  hasSnapshot: false,
  source: null,
  pollTimer: null,
  pollGen: 0,
  reconnectTimer: null,
  reconnectDelay: 2000,
  liveFallback: false,
  sessionExpired: false,
  daemonDown: false,
  rates: new Map(),
  configCache: new Map(),
  configLoading: new Set(),
  pending: new Map(),
  missingJobs: new Set(),
  view: null,
  routeKey: null,
  modal: null,
  lastLiveAnnounce: 0,
};

const main = document.getElementById("main");
const titleEl = document.getElementById("page-title");
const bannerRegion = document.getElementById("banner-region");
const daemonStatus = document.getElementById("daemon-status");
const liveStatus = document.getElementById("live-status");
const liveRegion = document.getElementById("live-region");
const sidebar = document.getElementById("sidebar");
const menuButton = document.getElementById("menu-button");
const backdrop = document.getElementById("drawer-backdrop");
let modalRoot = document.getElementById("modal-root");
if (!modalRoot) {
  modalRoot = document.createElement("div");
  modalRoot.id = "modal-root";
  document.body.append(modalRoot);
}

const banners = new Map();

const NAV_BY_ROUTE = {
  dashboard: "dashboard",
  "add-job": "add-job",
  "edit-job": "add-job",
  "job-detail": "dashboard",
  activity: "activity",
  logs: "logs",
  diagnostics: "diagnostics",
};

function el(tag, options = {}, children = []) {
  const node = document.createElement(tag);
  if (options.className) node.className = options.className;
  if (options.text !== undefined) node.textContent = String(options.text);
  if (options.attrs) {
    for (const [key, value] of Object.entries(options.attrs)) {
      if (value === false || value === null || value === undefined) continue;
      node.setAttribute(key, value === true ? "" : String(value));
    }
  }
  if (options.props) {
    for (const [key, value] of Object.entries(options.props)) {
      if (key in node) node[key] = value;
    }
  }
  const list = Array.isArray(children) ? children.flat(Infinity) : [children];
  for (const child of list) {
    if (child === null || child === undefined || child === false) continue;
    node.append(child);
  }
  return node;
}

function setText(node, value) {
  if (!node) return;
  const text = String(value);
  if (node.textContent !== text) node.textContent = text;
}

function setAttr(node, name, value) {
  if (!node) return;
  const text = String(value);
  if (node.getAttribute(name) !== text) node.setAttribute(name, text);
}

function removeAttr(node, name) {
  if (node && node.hasAttribute(name)) node.removeAttribute(name);
}

let pendingNextRoute = null;

function safeNextRoute(value) {
  if (typeof value !== "string") return null;
  const next = value.trim();
  if (!next.startsWith("/") || next.startsWith("//")) return null;
  if (next.includes("://") || next.includes("\\")) return null;
  if (/[\u0000-\u001f]/.test(next)) return null;
  if (/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(next)) return null;
  return next;
}

function readAndClearToken() {
  const hash = location.hash;
  if (!hash.startsWith("#token=")) return null;
  const body = hash.slice(1);
  const amp = body.indexOf("&");
  const tokenPart = amp >= 0 ? body.slice(0, amp) : body;
  const rest = amp >= 0 ? body.slice(amp + 1) : "";
  let token = "";
  try {
    token = decodeURIComponent(tokenPart.slice("token=".length));
  } catch {
    token = tokenPart.slice("token=".length);
  }
  let next = null;
  if (rest) {
    try {
      next = safeNextRoute(new URLSearchParams(rest).get("next"));
    } catch {
      next = null;
    }
  }
  history.replaceState(null, "", location.pathname + location.search);
  pendingNextRoute = next;
  return token || null;
}

function setDaemonStatus(text, kind) {
  daemonStatus.textContent = text;
  if (kind) daemonStatus.dataset.state = kind;
  else delete daemonStatus.dataset.state;
}

function updateLiveStatus() {
  if (!liveStatus) return;
  const paused = state.liveFallback && !state.sessionExpired;
  liveStatus.hidden = !paused;
  setText(liveStatus, paused ? "Live updates paused — polling" : "");
}

function showBanner(kind, message, options = {}) {
  const key = options.key || `${kind}:${message}`;
  if (banners.has(key)) return;
  const children = [el("p", { text: message })];
  const actions = [];
  if (options.actionLabel && typeof options.onAction === "function") {
    const button = el("button", {
      className: "button",
      text: options.actionLabel,
      attrs: { type: "button" },
    });
    button.addEventListener("click", () => {
      removeBannerKey(key);
      options.onAction();
    });
    actions.push(button);
  }
  if (options.dismissible) {
    const dismiss = el("button", {
      className: "button",
      text: "Dismiss",
      attrs: { type: "button", "aria-label": "Dismiss notice" },
    });
    dismiss.addEventListener("click", () => removeBannerKey(key));
    actions.push(dismiss);
  }
  if (actions.length > 0) children.push(el("div", { className: "banner-actions" }, actions));
  const banner = el("div", {
    className: "banner",
    attrs: {
      "data-kind": kind,
      role: kind === "danger" ? "alert" : "status",
      "data-key": key,
    },
  }, children);
  banners.set(key, banner);
  bannerRegion.append(banner);
}

function removeBannerKey(key) {
  const node = banners.get(key);
  if (node) {
    node.remove();
    banners.delete(key);
  }
}

function clearBanners() {
  banners.clear();
  bannerRegion.replaceChildren();
}

function showSessionExpired() {
  if (state.sessionExpired) return;
  state.sessionExpired = true;
  closeModal();
  stopLiveUpdates();
  setDaemonStatus("Session expired", "down");
  updateLiveStatus();
  clearBanners();
  const notice = el("section", { className: "stub-card", attrs: { role: "alert" } }, [
    el("h2", { text: "Session expired" }),
    el("p", { text: "Re-open the URL printed by `sftpsync ui`. The bootstrap token is single-use for this server process." }),
  ]);
  main.replaceChildren(notice);
  setTitle("sftpsync");
}

function setTitle(title, focus = false) {
  titleEl.textContent = title;
  document.title = `sftpsync — ${title}`;
  if (focus) titleEl.focus({ preventScroll: false });
}

async function apiFetch(method, path, body, options = {}) {
  const headers = { ...(options.headers || {}) };
  let payload;
  if (body !== undefined) {
    if (options.raw) {
      headers["Content-Type"] = options.contentType || "text/plain";
      payload = body;
    } else {
      headers["Content-Type"] = "application/json";
      payload = JSON.stringify(body);
    }
  }
  if (method !== "GET" && method !== "HEAD" && state.csrfToken) {
    headers["X-CSRF-Token"] = state.csrfToken;
  }
  let response;
  try {
    response = await fetch(path, {
      method,
      headers,
      body: payload,
    });
  } catch (err) {
    showBanner("danger", "Cannot reach the sftpsync Web UI server. Retry the page.", {
      key: "webui-server",
      actionLabel: "Retry",
      onAction: () => connectLiveUpdates(),
    });
    throw err;
  }
  if (response.status === 401) {
    showSessionExpired();
    throw new Error("session expired");
  }
  if (response.status === 403) {
    showBanner("danger", "Session validation failed; reload from the `sftpsync ui` URL.", {
      key: "session-validation",
    });
    throw new Error("session validation failed");
  }
  return response;
}

function setDaemonDown(detail) {
  state.daemonDown = true;
  setDaemonStatus("Daemon unreachable", "down");
  const message = detail && detail.length > 0
    ? `Cannot reach sftpsyncd: ${detail}`
    : "Cannot reach sftpsyncd. Start the daemon and retry.";
  removeBannerKey("daemon-down");
  showBanner("danger", message, {
    key: "daemon-down",
    actionLabel: "Retry",
    onAction: () => connectLiveUpdates(),
  });
  updateCurrentView();
}

function clearDaemonDown() {
  const wasDown = state.daemonDown;
  state.daemonDown = false;
  removeBannerKey("daemon-down");
  setDaemonStatus("Daemon connected", "connected");
  if (wasDown) {
    for (const [id, entry] of [...state.configCache.entries()]) {
      if (!entry.ok) state.configCache.delete(id);
    }
  }
}

function jobIsActive(job) {
  const phase = job?.status?.phase;
  return phase === "scanning" || phase === "downloading";
}

function openJobsSSE() {
  if (state.sessionExpired || state.source) return;
  const source = new EventSource("/api/events?topic=jobs");
  state.source = source;
  source.addEventListener("jobs", (event) => {
    if (state.source !== source) return;
    let jobs;
    try {
      jobs = JSON.parse(event.data);
    } catch {
      showBanner("warning", "Received an unreadable job snapshot; keeping the last view.", {
        key: "unreadable-snapshot",
      });
      return;
    }
    removeBannerKey("unreadable-snapshot");
    state.jobs = Array.isArray(jobs) ? jobs : [];
    clearDaemonDown();
    stopPollingTimer();
    clearReconnectTimer();
    state.reconnectDelay = 2000;
    state.liveFallback = false;
    updateLiveStatus();
    onJobsSnapshot();
  });
  source.addEventListener("error", (event) => {
    if (state.source !== source) return;
    if (event && typeof event.data === "string" && event.data.length > 0) {
      setDaemonDown(event.data);
      return;
    }
    source.close();
    state.source = null;
    state.liveFallback = true;
    updateLiveStatus();
    startPollingFallback();
    scheduleReconnect();
  });
}

function connectLiveUpdates() {
  if (state.sessionExpired) return;
  stopLiveUpdates();
  removeBannerKey("webui-server");
  openJobsSSE();
}

function stopLiveUpdates() {
  if (state.source) {
    state.source.close();
    state.source = null;
  }
  stopPollingTimer();
  clearReconnectTimer();
}

function stopPollingTimer() {
  if (state.pollTimer) {
    clearTimeout(state.pollTimer);
    state.pollTimer = null;
  }
  state.pollGen += 1;
}

function clearReconnectTimer() {
  if (state.reconnectTimer) {
    clearTimeout(state.reconnectTimer);
    state.reconnectTimer = null;
  }
}

function scheduleReconnect() {
  if (state.sessionExpired || state.reconnectTimer) return;
  const delay = state.reconnectDelay || 2000;
  state.reconnectTimer = setTimeout(() => {
    state.reconnectTimer = null;
    if (state.sessionExpired) return;
    openJobsSSE();
  }, delay);
  state.reconnectDelay = Math.min((state.reconnectDelay || 2000) * 2, 30000);
}

function startPollingFallback() {
  if (state.sessionExpired) return;
  state.liveFallback = true;
  updateLiveStatus();
  if (state.pollTimer) return;
  const gen = state.pollGen;
  const tick = async () => {
    state.pollTimer = null;
    if (state.sessionExpired || gen !== state.pollGen) return;
    await pollJobsOnce();
    if (state.sessionExpired || gen !== state.pollGen) return;
    if (state.source && !state.liveFallback) return;
    const active = state.jobs.some(jobIsActive);
    state.pollTimer = setTimeout(tick, active ? 1000 : 30000);
  };
  tick();
}

async function pollJobsOnce() {
  try {
    const response = await apiFetch("GET", "/api/jobs");
    if (response.ok) {
      const data = await response.json();
      state.jobs = Array.isArray(data) ? data : [];
      clearDaemonDown();
      onJobsSnapshot();
    } else {
      setDaemonDown((await response.text()).trim());
    }
  } catch {
    if (!state.sessionExpired) setDaemonDown("");
  }
}

function onJobsSnapshot() {
  state.hasSnapshot = true;
  updateRates(state.jobs);
  cleanupRemovedJobs();
  if (state.modal && !getJob(state.modal.jobId)) closeModal();
  updateCurrentView();
  announceLiveSummary();
}

function cleanupRemovedJobs() {
  const ids = new Set(state.jobs.map((job) => job.id));
  for (const id of [...state.configCache.keys()]) {
    if (!ids.has(id)) state.configCache.delete(id);
  }
  for (const id of [...state.rates.keys()]) {
    if (!ids.has(id)) state.rates.delete(id);
  }
}

function announceLiveSummary() {
  const now = Date.now();
  if (now - state.lastLiveAnnounce < 5000) return;
  state.lastLiveAnnounce = now;
  const summary = summarize(state.jobs);
  setText(liveRegion, `Jobs updated: ${summary.jobs} jobs, ${summary.active} active, ${summary.errors} errors.`);
}

function updateRates(jobs) {
  const now = performance.now();
  for (const job of jobs) {
    const status = job.status || {};
    if (status.phase !== "downloading") {
      state.rates.delete(job.id);
      continue;
    }
    const key = `${status.started_at || ""}|${Number(status.batch_total || 0)}`;
    const bytes = Number(status.bytes_completed || 0);
    const prev = state.rates.get(job.id);
    if (!prev || prev.key !== key || bytes < prev.prevBytes) {
      state.rates.set(job.id, { key, prevBytes: bytes, prevTime: now, rate: 0 });
      continue;
    }
    const dt = (now - prev.prevTime) / 1000;
    if (dt < 0.2) continue;
    const instant = (bytes - prev.prevBytes) / dt;
    const rate = prev.rate > 0 ? prev.rate * 0.6 + instant * 0.4 : instant;
    state.rates.set(job.id, {
      key,
      prevBytes: bytes,
      prevTime: now,
      rate: Math.max(0, rate),
    });
  }
}

function jobRate(job) {
  if (!job || job.status?.phase !== "downloading") return 0;
  const entry = state.rates.get(job.id);
  return entry && entry.rate > 0 ? entry.rate : 0;
}

function summarize(jobs) {
  let active = 0;
  let errors = 0;
  let dlCompleted = 0;
  let dlTotal = 0;
  let dlRemaining = 0;
  let rate = 0;
  for (const job of jobs) {
    const status = job.status || {};
    if (jobIsActive(job)) active += 1;
    if (status.last_error) errors += 1;
    if (status.phase === "downloading") {
      const total = Number(status.bytes_total || 0);
      const completed = Number(status.bytes_completed || 0);
      dlTotal += total;
      dlCompleted += completed;
      dlRemaining += Math.max(0, total - completed);
      rate += jobRate(job);
    }
  }
  const eta = dlTotal > 0 && rate > 0 ? Math.max(0, dlRemaining) / rate : null;
  return {
    jobs: jobs.length,
    active,
    errors,
    dlCompleted,
    dlTotal,
    rate,
    eta,
  };
}

function formatBytes(bytes) {
  const n = Number(bytes);
  if (!Number.isFinite(n)) return "—";
  if (n < 1024) return `${Math.trunc(n)} B`;
  const units = ["KB", "MB", "GB", "TB", "PB"];
  let value = n;
  let index = -1;
  while (value >= 1024 && index < units.length - 1) {
    value /= 1024;
    index += 1;
  }
  return `${value.toFixed(1)} ${units[index]}`;
}

function percentOf(completed, total) {
  const c = Number(completed);
  const t = Number(total);
  if (!Number.isFinite(t) || t <= 0) return null;
  if (!Number.isFinite(c)) return 0;
  const clamped = Math.max(0, Math.min(t, c));
  return Math.max(0, Math.min(100, Math.floor((clamped * 100) / t)));
}

function bytePair(completed, total) {
  const c = Number(completed);
  const t = Number(total);
  if (!Number.isFinite(t) || t <= 0) return "—";
  const clamped = Math.max(0, Math.min(t, Number.isFinite(c) ? c : 0));
  const pct = percentOf(clamped, t);
  return `${formatBytes(clamped)} of ${formatBytes(t)} (${pct}%)`;
}

function formatSpeed(rate) {
  if (!Number.isFinite(rate) || rate <= 0) return "—";
  return `${formatBytes(Math.round(rate))}/s`;
}

function formatEta(seconds) {
  if (!Number.isFinite(seconds) || seconds < 0) return "—";
  const total = Math.max(0, Math.round(seconds));
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  const pad = (n) => String(n).padStart(2, "0");
  return `${pad(h)}:${pad(m)}:${pad(s)}`;
}

function jobEta(job) {
  const status = job?.status || {};
  if (status.phase !== "downloading") return null;
  const total = Number(status.bytes_total || 0);
  const completed = Number(status.bytes_completed || 0);
  const rate = jobRate(job);
  if (total <= 0 || rate <= 0) return null;
  return Math.max(0, total - completed) / rate;
}

function speedEtaText(job) {
  const speed = formatSpeed(jobRate(job));
  const eta = jobEta(job);
  return `Speed ${speed} · ETA ${eta === null ? "—" : formatEta(eta)}`;
}

function formatTime(value) {
  if (!value) return "never";
  const date = new Date(value);
  if (Number.isNaN(date.getTime()) || date.getUTCFullYear() <= 1) return "never";
  return date.toLocaleString();
}

function formatTimeOrDash(value) {
  const text = formatTime(value);
  return text === "never" ? "—" : text;
}

function basename(path) {
  if (!path) return "";
  const parts = String(path).split(/[\\/]/).filter((part) => part.length > 0);
  return parts.length > 0 ? parts[parts.length - 1] : String(path);
}

function phaseLabel(status) {
  const phase = status?.phase || "idle";
  if (status?.paused && phase !== "paused") return `${phase} (paused)`;
  return phase;
}

function jobDisplayName(job) {
  if (!job) return "Unnamed job";
  if (job.name) return job.name;
  if (job.config_path) {
    const base = basename(job.config_path);
    const dot = base.lastIndexOf(".");
    const stem = dot > 0 ? base.slice(0, dot) : base;
    if (stem) return stem;
  }
  return job.id || "Unnamed job";
}

function getJob(id) {
  return state.jobs.find((job) => job.id === id);
}

function mergeJob(updated) {
  if (!updated || !updated.id) return;
  const index = state.jobs.findIndex((job) => job.id === updated.id);
  if (index >= 0) state.jobs[index] = updated;
  else state.jobs.push(updated);
  state.missingJobs.delete(updated.id);
}

function removeJobFromState(id) {
  state.jobs = state.jobs.filter((job) => job.id !== id);
  state.rates.delete(id);
  state.configCache.delete(id);
  state.configLoading.delete(id);
}

function getConfigEntry(id) {
  const entry = state.configCache.get(id);
  if (!entry) return null;
  if (!entry.ok && Date.now() - entry.at > 15000) {
    state.configCache.delete(id);
    return null;
  }
  return entry;
}

function ensureConfig(id) {
  const existing = getConfigEntry(id);
  if (existing || state.configLoading.has(id) || state.daemonDown || state.sessionExpired) return;
  state.configLoading.add(id);
  (async () => {
    try {
      const response = await apiFetch("GET", `/api/jobs/${encodeURIComponent(id)}/config`);
      if (response.ok) {
        const cfg = await response.json();
        state.configCache.set(id, { ok: true, cfg });
      } else {
        state.configCache.set(id, { ok: false, at: Date.now() });
      }
    } catch {
      state.configCache.set(id, { ok: false, at: Date.now() });
    } finally {
      state.configLoading.delete(id);
      if (!state.sessionExpired) updateCurrentView();
    }
  })();
}

function configSubtitle(id) {
  const entry = getConfigEntry(id);
  if (!entry || !entry.ok || !entry.cfg || !entry.cfg.sftp) return "—";
  const sftp = entry.cfg.sftp;
  if (!sftp.host && !sftp.remote_path) return "—";
  const port = sftp.port || 22;
  const remote = sftp.remote_path || "";
  return `${sftp.host || "—"}:${port}${remote}`;
}

function configDetail(id) {
  const entry = getConfigEntry(id);
  if (!entry || !entry.ok || !entry.cfg || !entry.cfg.sftp) {
    return { host: "—", user: "—", remote: "—" };
  }
  const sftp = entry.cfg.sftp;
  const port = sftp.port || 22;
  return {
    host: sftp.host ? `${sftp.host}:${port}` : "—",
    user: sftp.user || "—",
    remote: sftp.remote_path || "—",
  };
}

function createBadge(kind) {
  const textEl = el("span", { className: "badge-text" });
  const dot = el("span", { className: "badge-dot", attrs: { "aria-hidden": "true" } });
  const attrs = {};
  if (kind === "schedule") attrs["data-kind"] = "schedule";
  const node = el("span", { className: "badge", attrs }, [dot, textEl]);
  return { node, textEl };
}

function updatePhaseBadge(badge, status) {
  const phase = status?.phase || "idle";
  setText(badge.textEl, phaseLabel(status));
  if (badge.node.dataset.phase !== phase) badge.node.dataset.phase = phase;
}

function createProgress() {
  const fill = el("div", { className: "progress-fill" });
  const track = el("div", {
    className: "progress-track",
    attrs: {
      role: "progressbar",
      "aria-valuemin": "0",
      "aria-valuemax": "100",
      "aria-label": "Byte progress",
    },
  }, [fill]);
  return { track, fill };
}

function updateProgress(progress, completed, total, label) {
  const pct = percentOf(completed, total);
  const text = bytePair(completed, total);
  progress.fill.style.width = pct === null ? "0%" : `${pct}%`;
  progress.fill.dataset.known = pct === null ? "false" : "true";
  setAttr(progress.track, "aria-label", label);
  if (pct === null) {
    removeAttr(progress.track, "aria-valuenow");
    setAttr(progress.track, "aria-valuetext", "Byte progress unavailable");
  } else {
    setAttr(progress.track, "aria-valuenow", String(pct));
    setAttr(progress.track, "aria-valuetext", text);
  }
  return text;
}

function createCopyButton(getText, label, announce) {
  const button = el("button", {
    className: "button",
    text: "Copy",
    attrs: { type: "button", "aria-label": label },
  });
  button.addEventListener("click", () => copyText(getText(), announce));
  return button;
}

async function copyText(text, announce) {
  const value = text || "";
  if (!value) {
    announce("Nothing to copy");
    return;
  }
  const active = document.activeElement;
  try {
    if (navigator.clipboard && typeof navigator.clipboard.writeText === "function") {
      await navigator.clipboard.writeText(value);
      announce("Copied");
      return;
    }
  } catch {
    // Fall through to the selection fallback below.
  }
  try {
    const area = document.createElement("textarea");
    area.value = value;
    area.setAttribute("readonly", "");
    area.style.position = "fixed";
    area.style.opacity = "0";
    document.body.append(area);
    area.select();
    const ok = document.execCommand("copy");
    area.remove();
    if (active && active.isConnected && typeof active.focus === "function") {
      active.focus({ preventScroll: true });
    }
    announce(ok ? "Copied" : "Copy failed — select the text to copy");
  } catch {
    announce("Copy failed — select the text to copy");
  }
}

function announceCopy(view, message) {
  setText(view.copyStatus, message);
}

function trapFocus(event, container) {
  const focusables = [...container.querySelectorAll('button, [href], input, select, textarea, [tabindex]:not([tabindex="-1"])')]
    .filter((node) => !node.disabled && !node.hidden && !node.closest("[hidden]"));
  if (focusables.length === 0) {
    event.preventDefault();
    return;
  }
  const first = focusables[0];
  const last = focusables[focusables.length - 1];
  const inside = container.contains(document.activeElement);
  if (event.shiftKey) {
    if (!inside || document.activeElement === first) {
      event.preventDefault();
      last.focus();
    }
  } else if (!inside || document.activeElement === last) {
    event.preventDefault();
    first.focus();
  }
}

function openRemoveModal(job) {
  closeModal();
  const name = jobDisplayName(job);
  const lastFocused = document.activeElement;
  const errorEl = el("p", { className: "modal-error", attrs: { role: "alert" } });
  errorEl.hidden = true;
  const cancelBtn = el("button", {
    className: "button",
    text: "Cancel",
    attrs: { type: "button" },
  });
  const removeBtn = el("button", {
    className: "button button-danger",
    text: `Remove ${name}`,
    attrs: { type: "button", "aria-label": `Confirm remove job ${name}` },
  });
  const titleId = "remove-modal-title";
  const dialog = el("div", {
    className: "modal",
    attrs: { role: "dialog", "aria-modal": "true", "aria-labelledby": titleId },
  }, [
    el("h2", { text: `Remove ${name}?`, attrs: { id: titleId } }),
    el("p", { text: "This removes the job from the daemon. Files already downloaded stay on disk." }),
    errorEl,
    el("div", { className: "modal-actions" }, [cancelBtn, removeBtn]),
  ]);
  const backdropEl = el("div", { className: "modal-backdrop" }, [dialog]);
  const onKeydown = (event) => {
    if (!state.modal || state.modal.el !== backdropEl) return;
    if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      closeModal();
    } else if (event.key === "Tab") {
      trapFocus(event, dialog);
    }
  };
  const modal = {
    el: backdropEl,
    jobId: job.id,
    lastFocused,
    onKeydown,
    pending: false,
    setPending(value) {
      modal.pending = value;
      cancelBtn.disabled = value;
      removeBtn.disabled = value;
      backdropEl.setAttribute("aria-busy", value ? "true" : "false");
    },
    setError(message) {
      errorEl.hidden = !message;
      setText(errorEl, message || "");
    },
  };
  state.modal = modal;
  modalRoot.replaceChildren(backdropEl);
  document.addEventListener("keydown", onKeydown, true);
  cancelBtn.addEventListener("click", closeModal);
  backdropEl.addEventListener("click", (event) => {
    if (event.target === backdropEl) closeModal();
  });
  removeBtn.addEventListener("click", () => confirmRemoveJob(job.id, modal));
  cancelBtn.focus();
}

function closeModal() {
  const modal = state.modal;
  if (!modal) return;
  state.modal = null;
  document.removeEventListener("keydown", modal.onKeydown, true);
  if (modal.el && modal.el.remove) modal.el.remove();
  if (modalRoot) modalRoot.replaceChildren();
  const target = modal.lastFocused;
  if (target && target.isConnected && typeof target.focus === "function") {
    target.focus({ preventScroll: true });
  } else if (!state.sessionExpired) {
    titleEl.focus({ preventScroll: true });
  }
}

async function confirmRemoveJob(jobId, modal) {
  if (modal.pending) return;
  modal.setPending(true);
  modal.setError("");
  try {
    const response = await apiFetch("DELETE", `/api/jobs/${encodeURIComponent(jobId)}`);
    if (response.status === 204 || response.ok) {
      removeJobFromState(jobId);
      closeModal();
      if (state.view?.name === "job-detail" && state.view.id === jobId) {
        location.hash = "#/";
      } else {
        updateCurrentView();
      }
      return;
    }
    const message = (await response.text()).trim() || `Remove failed (${response.status})`;
    if (response.status === 404) {
      removeJobFromState(jobId);
      closeModal();
      showBanner("warning", "Job no longer exists.", { key: "job-gone", dismissible: true });
      if (state.view?.name === "job-detail" && state.view.id === jobId) location.hash = "#/";
      else updateCurrentView();
      return;
    }
    modal.setError(`Remove failed: ${message}`);
    refreshJobsFromServer();
  } catch {
    if (!state.sessionExpired) modal.setError("Could not reach the daemon.");
  } finally {
    if (state.modal === modal) modal.setPending(false);
  }
}

function setViewError(message) {
  if (!state.view) return;
  state.view.error = message || "";
  updateCurrentView();
}

function updateViewError(view) {
  if (!view || !view.errorHost) return;
  const message = view.error || "";
  view.errorHost.hidden = !message;
  setText(view.errorHost, message);
}

async function refreshJobsFromServer() {
  try {
    const response = await apiFetch("GET", "/api/jobs");
    if (!response.ok) return;
    const data = await response.json();
    state.jobs = Array.isArray(data) ? data : [];
    clearDaemonDown();
    onJobsSnapshot();
  } catch {
    // apiFetch already surfaced the failure.
  }
}

async function jobAction(jobId, action) {
  if (!getJob(jobId) || state.pending.has(jobId)) return;
  state.pending.set(jobId, action);
  setViewError("");
  updateCurrentView();
  try {
    const response = await apiFetch("POST", `/api/jobs/${encodeURIComponent(jobId)}/${action}`);
    if (response.ok) {
      let updated = null;
      const text = await response.text();
      if (text.trim().length > 0) {
        try {
          updated = JSON.parse(text);
        } catch {
          updated = null;
        }
      }
      if (updated && updated.id) {
        mergeJob(updated);
        setViewError("");
      }
      if (action === "reload") {
        state.configCache.delete(jobId);
        ensureConfig(jobId);
      }
    } else {
      const message = (await response.text()).trim() || `Request failed (${response.status})`;
      if (response.status === 404) {
        removeJobFromState(jobId);
        showBanner("warning", "Job no longer exists.", { key: "job-gone", dismissible: true });
        if (state.view?.name === "job-detail" && state.view.id === jobId) {
          location.hash = "#/";
        }
      } else {
        setViewError(`${actionLabel(action)} failed: ${message}`);
        if (action === "pause" || action === "resume" || action === "sync") {
          refreshJobsFromServer();
        }
      }
    }
  } catch {
    // apiFetch handles session and network banners.
  } finally {
    state.pending.delete(jobId);
    updateCurrentView();
  }
}

function actionLabel(action) {
  switch (action) {
    case "pause":
      return "Pause";
    case "resume":
      return "Resume";
    case "sync":
      return "Sync Now";
    case "reload":
      return "Reload";
    case "open":
      return "Open Destination";
    default:
      return action;
  }
}

async function openDestination(jobId) {
  if (!getJob(jobId) || state.pending.has(jobId)) return;
  state.pending.set(jobId, "open");
  setViewError("");
  updateCurrentView();
  try {
    const response = await apiFetch("POST", `/api/jobs/${encodeURIComponent(jobId)}/open-destination`);
    if (!response.ok) {
      const message = (await response.text()).trim() || `Request failed (${response.status})`;
      setViewError(`Open Destination failed: ${message}`);
    }
  } catch {
    // apiFetch handles session and network banners.
  } finally {
    state.pending.delete(jobId);
    updateCurrentView();
  }
}

function setActiveNav(routeName) {
  const target = NAV_BY_ROUTE[routeName] || "dashboard";
  for (const link of document.querySelectorAll(".nav-link")) {
    if (link.dataset.nav === target) link.setAttribute("aria-current", "page");
    else link.removeAttribute("aria-current");
  }
}

function parseRoute() {
  const raw = location.hash || "#/";
  if (!raw.startsWith("#/")) return { name: "dashboard", params: [], query: {} };
  let path = raw.slice(1);
  const query = {};
  const qIndex = path.indexOf("?");
  if (qIndex >= 0) {
    const params = new URLSearchParams(path.slice(qIndex + 1));
    for (const [key, value] of params.entries()) query[key] = value;
    path = path.slice(0, qIndex);
  }
  const parts = path.split("/").filter((part) => part.length > 0);
  let decodedPart = (value) => {
    try {
      return decodeURIComponent(value);
    } catch {
      return value;
    }
  };
  if (parts.length === 0) return { name: "dashboard", params: [], query };
  if (parts[0] === "jobs" && parts[1] === "new") return { name: "add-job", params: [], query };
  if (parts[0] === "jobs" && parts.length >= 3 && parts[2] === "edit") {
    return { name: "edit-job", params: [decodedPart(parts[1])], query };
  }
  if (parts[0] === "jobs" && parts.length >= 2) {
    return { name: "job-detail", params: [decodedPart(parts[1])], query };
  }
  if (parts[0] === "activity") return { name: "activity", params: [], query };
  if (parts[0] === "logs") return { name: "logs", params: [], query };
  if (parts[0] === "diagnostics") return { name: "diagnostics", params: [], query };
  return { name: "not-found", params: [decodedPart(parts[0])], query };
}

function closeDrawer() {
  sidebar.dataset.open = "false";
  menuButton.setAttribute("aria-expanded", "false");
  backdrop.hidden = true;
}

function openDrawer() {
  sidebar.dataset.open = "true";
  menuButton.setAttribute("aria-expanded", "true");
  backdrop.hidden = false;
}

function setupShell() {
  menuButton.addEventListener("click", () => {
    if (sidebar.dataset.open === "true") closeDrawer();
    else openDrawer();
  });
  backdrop.addEventListener("click", closeDrawer);
  sidebar.addEventListener("click", (event) => {
    if (event.target.closest("a")) closeDrawer();
  });
  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape" && sidebar.dataset.open === "true" && !state.modal) {
      closeDrawer();
      menuButton.focus();
    }
  });
  window.addEventListener("hashchange", () => {
    if (!location.hash.startsWith("#/") && location.hash !== "") return;
    renderRoute();
  });
}

function routeKeyFor(route) {
  return `${route.name}|${route.params.join("|")}|${JSON.stringify(route.query)}`;
}

function wizardContext() {
  return {
    apiFetch,
    navigate(hashPath) {
      const next = typeof hashPath === "string" && hashPath.startsWith("/") ? hashPath : "/";
      location.hash = "#" + next;
    },
    mergeJob,
    invalidateConfig(id) {
      if (!id) return;
      state.configCache.delete(id);
      state.configLoading.delete(id);
    },
  };
}

function buildView(route) {
  switch (route.name) {
    case "dashboard":
      return buildDashboardView();
    case "job-detail":
      return buildDetailView(route.params[0]);
    case "edit-job":
      return buildWizardView({ mode: "edit", jobId: route.params[0] }, wizardContext());
    case "add-job":
      return buildWizardView({ mode: "add" }, wizardContext());
    case "activity":
      return buildStubView(
        "Activity / History",
        "Activity and transfer history",
        "Cross-job transfer history is planned for the next Web UI iteration (#57), backed by the daemon history endpoint.",
      );
    case "logs":
      return buildStubView(
        "Logs",
        "Daemon logs",
        route.query.job
          ? `The live log viewer with job and level filters is planned for the next Web UI iteration (#57). The selected job filter is ${route.query.job}.`
          : "The live log viewer with job and level filters is planned for the next Web UI iteration (#57). For now run `sftpsync logs` in a terminal.",
      );
    case "diagnostics":
      return buildStubView(
        "Diagnostics",
        "Diagnostics",
        "The visual doctor checklist is planned for the next Web UI iteration (#57). For now run `sftpsync doctor` in a terminal.",
      );
    default:
      return buildStubView(
        "Not found",
        "Page not found",
        "That route does not exist. Return to the dashboard to see your sync jobs.",
      );
  }
}

function buildStubView(pageTitle, heading, message, jobId) {
  const children = [el("h2", { text: heading }), el("p", { text: message })];
  if (jobId) {
    children.push(el("p", { className: "path", text: `Job id: ${jobId}` }));
    children.push(el("p", {}, [
      el("a", { href: `#/jobs/${encodeURIComponent(jobId)}`, text: "Back to job details" }),
    ]));
  }
  children.push(el("p", {}, [el("a", { href: "#/", text: "Back to dashboard" })]));
  const card = el("section", { className: "stub-card" }, children);
  const root = el("section", { className: "view" }, [card]);
  return { name: "stub", pageTitle, root };
}

function renderRoute() {
  if (state.sessionExpired) return;
  const route = parseRoute();
  const key = routeKeyFor(route);
  const changed = key !== state.routeKey;
  if (changed) {
    if (state.view && typeof state.view.destroy === "function") state.view.destroy();
    state.routeKey = key;
    closeModal();
    state.view = buildView(route);
    main.replaceChildren(state.view.root);
    const pageTitle = state.view.pageTitle || defaultPageTitle(route.name);
    setTitle(pageTitle, true);
    setActiveNav(route.name);
    afterViewBuilt(state.view, route);
  }
  updateCurrentView();
}

function defaultPageTitle(routeName) {
  switch (routeName) {
    case "dashboard":
      return "Dashboard";
    case "job-detail":
      return "Job details";
    case "add-job":
      return "Add Job";
    case "edit-job":
      return "Edit Job";
    case "activity":
      return "Activity / History";
    case "logs":
      return "Logs";
    case "diagnostics":
      return "Diagnostics";
    default:
      return "Not found";
  }
}

function afterViewBuilt(view, route) {
  if (view.name === "job-detail") {
    if (!getJob(view.id) && !state.missingJobs.has(view.id)) fetchJobOnce(view.id);
    loadHistory(view);
  }
  if (view.name === "dashboard") {
    for (const job of state.jobs) ensureConfig(job.id);
  }
  if (view.name === "wizard" && typeof view.activate === "function") view.activate();
  if (route.name === "logs" && route.query.job) {
    // Logs view is a stub until #57; keeping the parsed filter makes the link navigable.
  }
}

function fetchJobOnce(id) {
  if (state.daemonDown || state.sessionExpired || getJob(id)) return;
  (async () => {
    try {
      const response = await apiFetch("GET", `/api/jobs/${encodeURIComponent(id)}`);
      if (response.ok) {
        const job = await response.json();
        mergeJob(job);
        state.missingJobs.delete(id);
      } else if (response.status === 404) {
        state.missingJobs.add(id);
      }
    } catch {
      // apiFetch surfaced session/network failures.
    } finally {
      if (!state.sessionExpired) updateCurrentView();
    }
  })();
}

function updateCurrentView() {
  const view = state.view;
  if (!view) return;
  if (view.name === "dashboard") updateDashboard(view);
  else if (view.name === "job-detail") updateDetail(view);
}

function createStat(label, compact) {
  const valueEl = el("span", { className: compact ? "stat-value stat-value-compact" : "stat-value", text: "—" });
  const node = el("div", { className: "stat" }, [
    el("span", { className: "stat-label", text: label }),
    valueEl,
  ]);
  return { node, valueEl };
}

function buildDashboardView() {
  const root = el("section", { className: "view" });
  const errorHost = el("div", { className: "view-error", attrs: { role: "alert" } });
  errorHost.hidden = true;
  const summary = el("div", { className: "summary" });
  const statJobs = createStat("Jobs");
  const statActive = createStat("Active");
  const statErrors = createStat("Errors");
  const statProgress = createStat("Progress", true);
  const statThroughput = createStat("Throughput", true);
  const statEta = createStat("ETA", true);
  summary.append(
    statJobs.node,
    statActive.node,
    statErrors.node,
    statProgress.node,
    statThroughput.node,
    statEta.node,
  );

  const loading = el("section", { className: "empty-state" }, [
    el("h2", { text: "Loading jobs…" }),
    el("p", { text: "Connecting to the local daemon." }),
  ]);
  const unreachable = el("section", { className: "empty-state" }, [
    el("h2", { text: "sftpsyncd is not reachable" }),
    el("p", { text: "Start the daemon to load your sync jobs. This page will update when it reconnects." }),
  ]);
  const firstJobLink = el("a", {
    className: "button button-primary",
    href: "#/jobs/new",
    text: "Add your first job",
  });
  const empty = el("section", { className: "empty-state" }, [
    el("h2", { text: "No sync jobs yet" }),
    el("p", { text: "Add a job in four steps, test the connection, and save." }),
    firstJobLink,
    el("p", {}, [
      el("span", { text: "Prefer the terminal? Run " }),
      el("code", { text: "sftpsync init" }),
    ]),
  ]);
  empty.hidden = true;
  const list = el("ul", { className: "job-list" });
  root.append(errorHost, summary, loading, unreachable, empty, list);

  const view = {
    name: "dashboard",
    root,
    error: "",
    errorHost,
    summary,
    statJobs,
    statActive,
    statErrors,
    statProgress,
    statThroughput,
    statEta,
    loading,
    unreachable,
    empty,
    list,
    cards: new Map(),
  };
  return view;
}

function createJobCard(jobId) {
  const encodedId = encodeURIComponent(jobId);
  const nameLink = el("a", { href: `#/jobs/${encodedId}` });
  const badge = createBadge("phase");
  const scheduleBadge = createBadge("schedule");
  scheduleBadge.node.hidden = true;
  setText(scheduleBadge.textEl, "Paused by schedule");
  const jobIdText = el("span", { className: "job-id", text: jobId });
  const subtitle = el("p", { className: "job-subtitle", text: "—" });
  const destText = el("span", { className: "path", text: "—" });
  const filesText = el("span", { text: "—" });
  const progress = createProgress();
  const bytesText = el("span", { className: "progress-text", text: "—" });
  const speedText = el("span", { className: "progress-speed", text: "—" });
  const currentRow = el("div", { className: "current-file" });
  const currentLabel = el("span", { text: "Current:" });
  const currentName = el("span", { className: "path" });
  const currentBytes = el("span", { text: "—" });
  currentRow.append(currentLabel, currentName, currentBytes);
  currentRow.hidden = true;
  const lastSuccessText = el("span", { text: "Last success: never" });
  const errorRow = el("div", { className: "error-row" });
  const errorLabel = el("span", { text: "Error:" });
  const errorLink = el("a", { className: "error-preview", href: `#/jobs/${encodedId}` });
  errorRow.append(errorLabel, errorLink);
  errorRow.hidden = true;

  const pauseBtn = el("button", { className: "button", text: "Pause", attrs: { type: "button" } });
  const syncBtn = el("button", { className: "button", text: "Sync Now", attrs: { type: "button" } });
  const openBtn = el("button", { className: "button", text: "Open Destination", attrs: { type: "button" } });
  const editLink = el("a", {
    className: "button",
    href: `#/jobs/${encodedId}/edit`,
    text: "Edit",
    attrs: { "aria-label": "Edit job" },
  });
  const removeBtn = el("button", { className: "button", text: "Remove", attrs: { type: "button" } });
  const actions = el("div", { className: "card-actions" }, [pauseBtn, syncBtn, openBtn, editLink, removeBtn]);

  pauseBtn.addEventListener("click", () => {
    const job = getJob(jobId);
    if (!job) return;
    jobAction(jobId, job.status?.paused ? "resume" : "pause");
  });
  syncBtn.addEventListener("click", () => jobAction(jobId, "sync"));
  openBtn.addEventListener("click", () => openDestination(jobId));
  removeBtn.addEventListener("click", () => {
    const job = getJob(jobId);
    if (job) openRemoveModal(job);
  });

  const cardEl = el("li", { className: "job-card", attrs: { "data-job-id": jobId } }, [
    el("div", { className: "job-head" }, [
      el("h2", { className: "job-name" }, [nameLink]),
      badge.node,
      scheduleBadge.node,
      jobIdText,
    ]),
    subtitle,
    el("div", { className: "job-meta" }, [
      el("span", {}, [
        el("span", { text: "Destination: " }),
        destText,
      ]),
      filesText,
    ]),
    el("div", { className: "progress-row" }, [progress.track, bytesText, speedText]),
    currentRow,
    el("div", { className: "job-meta" }, [lastSuccessText]),
    errorRow,
    actions,
  ]);

  return {
    id: jobId,
    el: cardEl,
    nameLink,
    badge,
    scheduleBadge,
    subtitle,
    destText,
    filesText,
    progress,
    bytesText,
    speedText,
    currentRow,
    currentName,
    currentBytes,
    lastSuccessText,
    errorRow,
    errorLink,
    pauseBtn,
    syncBtn,
    openBtn,
    editLink,
    removeBtn,
    actions,
  };
}

function updateJobCard(card, job) {
  const status = job.status || {};
  const name = jobDisplayName(job);
  const paused = Boolean(status.paused);
  const pending = state.pending.has(job.id);
  const disabled = pending || state.daemonDown;

  setText(card.nameLink, name);
  setAttr(card.nameLink, "aria-label", `View details for job ${name}`);
  updatePhaseBadge(card.badge, status);
  card.scheduleBadge.node.hidden = !status.paused_by_schedule;

  setText(card.subtitle, configSubtitle(job.id));
  ensureConfig(job.id);

  setText(card.destText, job.local_path || "—");

  const batchTotal = Number(status.batch_total || 0);
  if (batchTotal > 0) {
    const completed = Number(status.completed || 0);
    const failed = Number(status.failed || 0);
    const skipped = Number(status.skipped || 0);
    const remaining = Number(status.remaining || 0);
    const handled = Math.min(batchTotal, completed + failed + skipped);
    setText(
      card.filesText,
      `Files: ${handled}/${batchTotal} complete, ${failed} failed, ${skipped} skipped, ${remaining} remaining`,
    );
  } else {
    setText(card.filesText, `Files discovered: ${Number(status.files_total || 0)}`);
  }

  const total = Number(status.bytes_total || 0);
  const completed = Number(status.bytes_completed || 0);
  const bytesLabel = updateProgress(card.progress, completed, total, `Byte progress for ${name}`);
  setText(card.bytesText, bytesLabel);
  setText(card.speedText, speedEtaText(job));

  if (status.current_file) {
    card.currentRow.hidden = false;
    const base = basename(status.current_file);
    setText(card.currentName, base);
    setAttr(card.currentName, "title", status.current_file);
    setText(card.currentBytes, bytePair(status.current_file_bytes_completed, status.current_file_bytes_total));
  } else {
    card.currentRow.hidden = true;
  }

  setText(card.lastSuccessText, `Last success: ${formatTime(status.last_successful_sync)}`);

  if (status.last_error) {
    card.errorRow.hidden = false;
    setText(card.errorLink, status.last_error);
    setAttr(card.errorLink, "title", status.last_error);
    setAttr(card.errorLink, "aria-label", `View error details for job ${name}`);
  } else {
    card.errorRow.hidden = true;
    setText(card.errorLink, "");
    removeAttr(card.errorLink, "title");
  }

  setText(card.pauseBtn, paused ? "Resume" : "Pause");
  setAttr(card.pauseBtn, "aria-label", `${paused ? "Resume" : "Pause"} job ${name}`);
  card.pauseBtn.disabled = disabled;

  card.syncBtn.disabled = disabled || paused;
  setAttr(card.syncBtn, "aria-label", `Sync job ${name} now`);
  if (paused) setAttr(card.syncBtn, "title", "Resume first");
  else removeAttr(card.syncBtn, "title");

  card.openBtn.disabled = disabled || !job.local_path;
  setAttr(card.openBtn, "aria-label", `Open destination for job ${name}`);

  setAttr(card.editLink, "aria-label", `Edit job ${name}`);
  card.removeBtn.disabled = disabled;
  setAttr(card.removeBtn, "aria-label", `Remove job ${name}`);

  if (pending) card.el.setAttribute("aria-busy", "true");
  else card.el.removeAttribute("aria-busy");
}

function updateDashboard(view) {
  updateViewError(view);
  const jobs = state.jobs;
  const loading = !state.hasSnapshot && !state.daemonDown;
  const unreachableEmpty = state.daemonDown && jobs.length === 0;
  const onboarding = state.hasSnapshot && !state.daemonDown && jobs.length === 0;

  view.loading.hidden = !loading;
  view.unreachable.hidden = !unreachableEmpty;
  view.empty.hidden = !onboarding;
  view.summary.hidden = loading || unreachableEmpty;
  view.list.hidden = jobs.length === 0;

  if (!view.summary.hidden) {
    const summary = summarize(jobs);
    setText(view.statJobs.valueEl, String(summary.jobs));
    setText(view.statActive.valueEl, String(summary.active));
    setText(view.statErrors.valueEl, String(summary.errors));
    setText(view.statProgress.valueEl, bytePair(summary.dlCompleted, summary.dlTotal));
    setText(view.statThroughput.valueEl, formatSpeed(summary.rate));
    setText(view.statEta.valueEl, summary.eta === null ? "—" : formatEta(summary.eta));
  }

  const seen = new Set();
  for (const job of jobs) {
    if (!job || !job.id) continue;
    seen.add(job.id);
    let card = view.cards.get(job.id);
    if (!card) {
      card = createJobCard(job.id);
      view.cards.set(job.id, card);
      view.list.append(card.el);
    }
    updateJobCard(card, job);
  }
  for (const [id, card] of [...view.cards.entries()]) {
    if (!seen.has(id)) {
      card.el.remove();
      view.cards.delete(id);
    }
  }

  if (jobs.length > 0) {
    const orderedNodes = jobs
      .filter((job) => job && job.id && view.cards.has(job.id))
      .map((job) => view.cards.get(job.id).el);
    for (let i = 0; i < orderedNodes.length; i += 1) {
      const current = view.list.children[i];
      if (current !== orderedNodes[i]) {
        view.list.insertBefore(orderedNodes[i], current || null);
      }
    }
  }
}

function buildDetailView(id) {
  const encodedId = encodeURIComponent(id);
  const root = el("section", { className: "view detail-view" });
  const backRow = el("p", { className: "back-row" }, [
    el("a", { className: "back-link", href: "#/", text: "Back to Dashboard" }),
  ]);
  const errorHost = el("div", { className: "view-error", attrs: { role: "alert" } });
  errorHost.hidden = true;

  const notFoundHeading = el("h2", { text: "Job not found" });
  const notFoundText = el("p", { text: "This job is not in the current daemon snapshot. It may have been removed." });
  const notFound = el("section", { className: "stub-card" }, [
    notFoundHeading,
    notFoundText,
    el("p", {}, [el("a", { href: "#/", text: "Back to Dashboard" })]),
  ]);
  notFound.hidden = true;

  const content = el("div", { className: "view" });

  let view;
  const copyStatus = el("span", { className: "copy-status", attrs: { "aria-live": "polite" } });
  const announce = (message) => announceCopy(view, message);

  const nameEl = el("h2", { className: "detail-name", text: id });
  const idText = el("span", { className: "path", text: id });
  const idCopy = createCopyButton(() => view.id, "Copy job ID", announce);
  const configText = el("span", { className: "path", text: "—" });
  const hostText = el("span", { className: "path", text: "—" });
  const userText = el("span", { className: "path", text: "—" });
  const remoteText = el("span", { className: "path", text: "—" });
  const destText = el("span", { className: "path", text: "—" });
  const destCopy = createCopyButton(() => getJob(view.id)?.local_path || "", "Copy destination path", announce);
  const openBtn = el("button", { className: "button", text: "Open Destination", attrs: { type: "button" } });
  openBtn.addEventListener("click", () => openDestination(view.id));

  const phaseBadge = createBadge("phase");
  const scheduleBadge = createBadge("schedule");
  scheduleBadge.node.hidden = true;
  setText(scheduleBadge.textEl, "Paused by schedule");

  const metrics = {};
  const metricGrid = el("div", { className: "metrics-grid" });
  for (const [key, label] of [
    ["started", "Batch started"],
    ["filesTotal", "Files total"],
    ["eligible", "Eligible files"],
    ["pending", "Pending"],
    ["completed", "Batch completed"],
    ["failed", "Failed"],
    ["skipped", "Skipped"],
    ["remaining", "Remaining"],
    ["lastSync", "Last sync"],
    ["lastSuccess", "Last success"],
  ]) {
    const valueEl = el("span", { className: "metric-value", text: "—" });
    metricGrid.append(el("div", { className: "metric" }, [
      el("span", { className: "metric-label", text: label }),
      valueEl,
    ]));
    metrics[key] = valueEl;
  }

  const progress = createProgress();
  const bytesText = el("span", { className: "progress-text", text: "—" });
  const speedText = el("span", { className: "progress-speed", text: "—" });
  const progressRow = el("div", { className: "progress-row detail-progress" }, [
    progress.track,
    bytesText,
    speedText,
  ]);

  const currentFileRow = el("div", { className: "current-file-row" });
  const currentLabel = el("span", { text: "Current file:" });
  const currentName = el("span", { className: "path" });
  const currentBytes = el("span", { text: "—" });
  currentFileRow.append(currentLabel, currentName, currentBytes);
  currentFileRow.hidden = true;

  const errorBody = el("pre", { className: "error-body" });
  const errorCopy = el("button", {
    className: "button",
    text: "Copy",
    attrs: { type: "button", "aria-label": "Copy error message" },
  });
  errorCopy.addEventListener("click", () => {
    const job = getJob(view.id);
    copyText(job?.status?.last_error || "", announce);
  });
  const errorBanner = el("div", { className: "error-banner", attrs: { role: "alert" } }, [
    el("div", { className: "error-banner-head" }, [
      el("strong", { text: "Error" }),
      errorCopy,
    ]),
    errorBody,
  ]);
  errorBanner.hidden = true;

  const pauseBtn = el("button", { className: "button", text: "Pause", attrs: { type: "button" } });
  const syncBtn = el("button", { className: "button", text: "Sync Now", attrs: { type: "button" } });
  const reloadBtn = el("button", { className: "button", text: "Reload", attrs: { type: "button" } });
  const editLink = el("a", {
    className: "button",
    href: `#/jobs/${encodedId}/edit`,
    text: "Edit",
    attrs: { "aria-label": "Edit job" },
  });
  const removeBtn = el("button", { className: "button", text: "Remove", attrs: { type: "button" } });
  const logsLink = el("a", {
    className: "button",
    href: `#/logs?job=${encodedId}`,
    text: "View logs for this job",
  });
  pauseBtn.addEventListener("click", () => {
    const job = getJob(view.id);
    if (!job) return;
    jobAction(view.id, job.status?.paused ? "resume" : "pause");
  });
  syncBtn.addEventListener("click", () => jobAction(view.id, "sync"));
  reloadBtn.addEventListener("click", () => jobAction(view.id, "reload"));
  removeBtn.addEventListener("click", () => {
    const job = getJob(view.id);
    if (job) openRemoveModal(job);
  });

  const detailCard = el("section", { className: "detail-card" }, [
    el("div", { className: "detail-head" }, [nameEl]),
    el("div", { className: "info-grid" }, [
      el("div", { className: "info-row" }, [
        el("span", { className: "info-label", text: "Job ID" }),
        el("span", { className: "info-value" }, [idText]),
        idCopy,
      ]),
      el("div", { className: "info-row" }, [
        el("span", { className: "info-label", text: "Config" }),
        el("span", { className: "info-value" }, [configText]),
      ]),
      el("div", { className: "info-row" }, [
        el("span", { className: "info-label", text: "Host" }),
        el("span", { className: "info-value" }, [hostText]),
        el("span", { className: "info-label", text: "User" }),
        el("span", { className: "info-value" }, [userText]),
        el("span", { className: "info-label", text: "Remote" }),
        el("span", { className: "info-value" }, [remoteText]),
      ]),
      el("div", { className: "info-row" }, [
        el("span", { className: "info-label", text: "Destination" }),
        el("span", { className: "info-value" }, [destText]),
        destCopy,
        openBtn,
      ]),
    ]),
    el("div", { className: "badge-row" }, [phaseBadge.node, scheduleBadge.node]),
    metricGrid,
    progressRow,
    currentFileRow,
    errorBanner,
    el("div", { className: "actions" }, [pauseBtn, syncBtn, reloadBtn, editLink, removeBtn, logsLink]),
    copyStatus,
  ]);

  const history = {
    outcome: "all",
    search: "",
    items: [],
    loading: false,
    loaded: false,
    error: "",
    seq: 0,
  };
  view = {
    name: "job-detail",
    id,
    root,
    error: "",
    errorHost,
    notFound,
    notFoundHeading,
    notFoundText,
    content,
    copyStatus,
    refs: {
      nameEl,
      idText,
      configText,
      hostText,
      userText,
      remoteText,
      destText,
      destCopy,
      openBtn,
      phaseBadge,
      scheduleBadge,
      metrics,
      progress,
      bytesText,
      speedText,
      currentFileRow,
      currentName,
      currentBytes,
      errorBanner,
      errorBody,
      errorCopy,
      pauseBtn,
      syncBtn,
      reloadBtn,
      editLink,
      removeBtn,
      logsLink,
    },
    history,
    historyRefs: null,
  };
  const historyRefs = buildHistorySection(view);
  view.historyRefs = historyRefs;
  content.append(detailCard, historyRefs.card);
  root.append(backRow, errorHost, notFound, content);
  return view;
}

function buildHistorySection(view) {
  const chips = [];
  const chipsHost = el("div", { className: "chips" });
  const outcomes = [
    ["all", "All"],
    ["imported", "Imported"],
    ["renamed", "Renamed"],
    ["skipped", "Skipped"],
    ["failed", "Failed"],
  ];
  for (const [value, label] of outcomes) {
    const chip = el("button", {
      className: "chip",
      text: label,
      attrs: { type: "button", "aria-pressed": value === view.history.outcome ? "true" : "false" },
    });
    chip.addEventListener("click", () => {
      view.history.outcome = value;
      for (const item of chips) {
        item.button.setAttribute("aria-pressed", item.value === value ? "true" : "false");
      }
      loadHistory(view);
    });
    chips.push({ value, label, button: chip });
    chipsHost.append(chip);
  }
  const fieldset = el("fieldset", { className: "filter-fieldset" }, [
    el("legend", { text: "Outcome" }),
    chipsHost,
  ]);

  const searchId = `history-search-${view.id}`;
  const searchInput = el("input", {
    className: "input",
    attrs: { type: "search", id: searchId, placeholder: "Path, outcome, or detail" },
  });
  searchInput.addEventListener("input", () => {
    view.history.search = searchInput.value;
    renderHistory(view);
  });
  const searchField = el("div", { className: "search-field" }, [
    el("label", { className: "field-label", text: "Search", attrs: { for: searchId } }),
    searchInput,
  ]);

  const loading = el("p", { className: "history-status", text: "Loading history…" });
  loading.hidden = true;
  const empty = el("p", { className: "history-status", text: "No history entries yet." });
  empty.hidden = true;
  const errorText = el("p", { text: "" });
  const retryBtn = el("button", { className: "button", text: "Retry", attrs: { type: "button" } });
  retryBtn.addEventListener("click", () => loadHistory(view));
  const errorBox = el("div", { className: "history-error", attrs: { role: "alert" } }, [errorText, retryBtn]);
  errorBox.hidden = true;

  const tbody = el("tbody");
  const table = el("table", { className: "history-table" }, [
    el("caption", { text: "Recent transfer history" }),
    el("thead", {}, [
      el("tr", {}, [
        el("th", { text: "Time", attrs: { scope: "col" } }),
        el("th", { text: "File", attrs: { scope: "col" } }),
        el("th", { text: "Outcome", attrs: { scope: "col" } }),
        el("th", { text: "Size", attrs: { scope: "col" } }),
        el("th", { text: "Detail", attrs: { scope: "col" } }),
      ]),
    ]),
    tbody,
  ]);
  table.hidden = true;

  const card = el("section", { className: "history-card" }, [
    el("h2", { text: "Recent transfer history" }),
    el("div", { className: "history-controls" }, [fieldset, searchField]),
    loading,
    empty,
    errorBox,
    table,
  ]);

  view.historyRefs = {
    card,
    chips,
    searchInput,
    loading,
    empty,
    errorBox,
    errorText,
    tbody,
    table,
  };
  return view.historyRefs;
}

async function loadHistory(view) {
  const history = view.history;
  const seq = ++history.seq;
  history.loading = true;
  history.error = "";
  renderHistory(view);
  const params = new URLSearchParams();
  params.set("limit", "200");
  if (history.outcome !== "all") params.set("outcome", history.outcome);
  try {
    const response = await apiFetch(
      "GET",
      `/api/jobs/${encodeURIComponent(view.id)}/history?${params.toString()}`,
    );
    if (seq !== history.seq) return;
    if (response.ok) {
      const page = await response.json();
      history.items = page && Array.isArray(page.items) ? page.items : [];
      history.loaded = true;
    } else if (response.status === 404) {
      history.items = [];
      history.loaded = true;
      history.error = "Job no longer exists.";
    } else {
      history.error = (await response.text()).trim() || `History request failed (${response.status})`;
    }
  } catch {
    if (seq !== history.seq) return;
    if (!state.sessionExpired) history.error = "Cannot reach the daemon.";
  } finally {
    if (seq === history.seq) {
      history.loading = false;
      renderHistory(view);
    }
  }
}

function filterHistoryItems(history) {
  const query = history.search.trim().toLowerCase();
  return history.items.filter((item) => {
    if (history.outcome !== "all" && item.outcome && item.outcome !== history.outcome) return false;
    if (!query) return true;
    const fields = [item.path, item.outcome, item.detail, item.error];
    return fields.some((field) => typeof field === "string" && field.toLowerCase().includes(query));
  });
}

function renderHistory(view) {
  const refs = view.historyRefs;
  const history = view.history;
  if (!refs) return;
  for (const chip of refs.chips) {
    chip.button.setAttribute("aria-pressed", chip.value === history.outcome ? "true" : "false");
  }
  refs.loading.hidden = !history.loading;
  if (history.error) {
    refs.errorBox.hidden = false;
    setText(refs.errorText, history.error);
    refs.empty.hidden = true;
    refs.table.hidden = true;
    return;
  }
  refs.errorBox.hidden = true;
  if (history.loading) {
    refs.empty.hidden = true;
    refs.table.hidden = true;
    return;
  }
  const items = filterHistoryItems(history);
  if (items.length === 0) {
    refs.table.hidden = true;
    refs.empty.hidden = false;
    if (history.search.trim()) {
      setText(refs.empty, "No history entries match your search.");
    } else if (history.outcome !== "all") {
      setText(refs.empty, `No ${history.outcome} transfers recorded yet.`);
    } else if (!history.loaded) {
      setText(refs.empty, "No history has been loaded yet.");
    } else {
      setText(refs.empty, "No history yet. Transfer outcomes will appear here as the job scans and downloads.");
    }
    return;
  }
  refs.empty.hidden = true;
  refs.table.hidden = false;
  refs.tbody.replaceChildren();
  for (const item of items) {
    const outcome = item.outcome || "—";
    const outcomeDot = el("span", { className: "badge-dot", attrs: { "aria-hidden": "true" } });
    const outcomeCell = el("span", {
      className: "outcome",
      attrs: { "data-outcome": item.outcome || "" },
    }, [outcomeDot, el("span", { text: outcome })]);
    const detailValue = item.error || item.detail || "—";
    const bytes = Number(item.bytes || 0);
    const sizeText = Number.isFinite(bytes) && bytes > 0 ? formatBytes(bytes) : "—";
    refs.tbody.append(el("tr", {}, [
      tableCell(formatTime(item.time), "Time"),
      tableCell(item.path || "—", "File"),
      tableCell(outcomeCell, "Outcome"),
      tableCell(sizeText, "Size"),
      tableCell(detailValue, "Detail"),
    ]));
  }
}

function tableCell(content, label) {
  const children = typeof content === "string" ? [el("span", { text: content })] : [content];
  return el("td", { attrs: { "data-label": label } }, children);
}

function updateDetail(view) {
  updateViewError(view);
  const job = getJob(view.id);
  if (!job) {
    view.content.hidden = true;
    view.notFound.hidden = false;
    if (state.daemonDown) {
      setText(view.notFoundHeading, "Cannot load this job right now");
      setText(view.notFoundText, "sftpsyncd is not reachable. This view will update when the daemon reconnects.");
    } else if (state.missingJobs.has(view.id) || state.hasSnapshot) {
      setText(view.notFoundHeading, "Job not found");
      setText(view.notFoundText, "This job is not in the current daemon snapshot. It may have been removed.");
    } else {
      setText(view.notFoundHeading, "Loading job…");
      setText(view.notFoundText, "");
    }
    return;
  }
  view.content.hidden = false;
  view.notFound.hidden = true;

  const status = job.status || {};
  const name = jobDisplayName(job);
  const paused = Boolean(status.paused);
  const pending = state.pending.has(view.id);
  const disabled = pending || state.daemonDown;
  const refs = view.refs;

  setText(refs.nameEl, name);
  setText(refs.idText, job.id);
  setText(refs.configText, job.config_path || "—");
  setText(refs.destText, job.local_path || "—");

  const connection = configDetail(view.id);
  setText(refs.hostText, connection.host);
  setText(refs.userText, connection.user);
  setText(refs.remoteText, connection.remote);
  ensureConfig(view.id);

  refs.destCopy.disabled = !job.local_path;
  refs.openBtn.disabled = disabled || !job.local_path;
  setAttr(refs.openBtn, "aria-label", `Open destination for job ${name}`);

  updatePhaseBadge(refs.phaseBadge, status);
  refs.scheduleBadge.node.hidden = !status.paused_by_schedule;

  setText(refs.metrics.started, formatTimeOrDash(status.started_at));
  setText(refs.metrics.filesTotal, String(Number(status.files_total || 0)));
  setText(refs.metrics.eligible, String(Number(status.eligible_files || 0)));
  setText(refs.metrics.pending, String(Number(status.pending || 0)));
  setText(refs.metrics.completed, String(Number(status.completed || 0)));
  setText(refs.metrics.failed, String(Number(status.failed || 0)));
  setText(refs.metrics.skipped, String(Number(status.skipped || 0)));
  setText(refs.metrics.remaining, String(Number(status.remaining || 0)));
  setText(refs.metrics.lastSync, formatTime(status.last_sync));
  setText(refs.metrics.lastSuccess, formatTime(status.last_successful_sync));

  const total = Number(status.bytes_total || 0);
  const completed = Number(status.bytes_completed || 0);
  const bytesLabel = updateProgress(refs.progress, completed, total, `Byte progress for ${name}`);
  setText(refs.bytesText, bytesLabel);
  setText(refs.speedText, speedEtaText(job));

  if (status.current_file) {
    refs.currentFileRow.hidden = false;
    setText(refs.currentName, basename(status.current_file));
    setAttr(refs.currentName, "title", status.current_file);
    setText(refs.currentBytes, bytePair(status.current_file_bytes_completed, status.current_file_bytes_total));
  } else {
    refs.currentFileRow.hidden = true;
  }

  const hasError = Boolean(status.last_error);
  refs.errorBanner.hidden = !hasError;
  refs.errorCopy.disabled = !hasError;
  setText(refs.errorBody, hasError ? status.last_error : "");

  setText(refs.pauseBtn, paused ? "Resume" : "Pause");
  setAttr(refs.pauseBtn, "aria-label", `${paused ? "Resume" : "Pause"} job ${name}`);
  refs.pauseBtn.disabled = disabled;

  refs.syncBtn.disabled = disabled || paused;
  setAttr(refs.syncBtn, "aria-label", `Sync job ${name} now`);
  if (paused) setAttr(refs.syncBtn, "title", "Resume first");
  else removeAttr(refs.syncBtn, "title");

  refs.reloadBtn.disabled = disabled;
  setAttr(refs.reloadBtn, "aria-label", `Reload config for job ${name}`);
  refs.removeBtn.disabled = disabled;
  setAttr(refs.removeBtn, "aria-label", `Remove job ${name}`);
  setAttr(refs.editLink, "aria-label", `Edit job ${name}`);
  setAttr(refs.logsLink, "aria-label", `View logs for job ${name}`);

  if (pending) view.content.setAttribute("aria-busy", "true");
  else view.content.removeAttribute("aria-busy");
}

async function start() {
  setupShell();
  const token = readAndClearToken();
  try {
    let response;
    if (token) {
      response = await fetch("/api/session", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ token }),
      });
    } else {
      response = await fetch("/api/session");
    }
    if (!response.ok) {
      showSessionExpired();
      return;
    }
    const data = await response.json();
    state.csrfToken = data.csrf_token;
    setDaemonStatus("Connecting…");
    const nextRoute = pendingNextRoute;
    pendingNextRoute = null;
    if (nextRoute) location.hash = "#" + nextRoute;
    renderRoute();
    connectLiveUpdates();
  } catch {
    showSessionExpired();
  }
}

start();
