const state = {
  csrfToken: null,
  jobs: [],
  source: null,
  pollTimer: null,
  sessionExpired: false,
  daemonDown: false,
  lastBannerKeys: new Set(),
};

const main = document.getElementById("main");
const titleEl = document.getElementById("page-title");
const bannerRegion = document.getElementById("banner-region");
const daemonStatus = document.getElementById("daemon-status");
const sidebar = document.getElementById("sidebar");
const menuButton = document.getElementById("menu-button");
const backdrop = document.getElementById("drawer-backdrop");

const NAV_BY_ROUTE = {
  dashboard: "dashboard",
  "add-job": "add-job",
  activity: "activity",
  logs: "logs",
  diagnostics: "diagnostics",
};

function el(tag, options = {}, children = []) {
  const node = document.createElement(tag);
  if (options.className) node.className = options.className;
  if (options.text !== undefined) node.textContent = options.text;
  if (options.attrs) {
    for (const [key, value] of Object.entries(options.attrs)) {
      if (value === false || value === null || value === undefined) continue;
      node.setAttribute(key, value === true ? "" : String(value));
    }
  }
  for (const child of children) {
    if (child === null || child === undefined) continue;
    node.append(child);
  }
  return node;
}

function readAndClearToken() {
  const hash = location.hash;
  if (!hash.startsWith("#token=")) return null;
  const token = decodeURIComponent(hash.slice("#token=".length));
  history.replaceState(null, "", location.pathname + location.search);
  return token;
}

function setDaemonStatus(text, kind) {
  daemonStatus.textContent = text;
  if (kind) daemonStatus.dataset.state = kind;
  else delete daemonStatus.dataset.state;
}

function showBanner(kind, message, options = {}) {
  const key = `${kind}:${message}`;
  if (state.lastBannerKeys.has(key)) return;
  state.lastBannerKeys.add(key);
  const text = el("p", { text: message });
  const children = [text];
  if (options.actionLabel && typeof options.onAction === "function") {
    const button = el("button", {
      className: "button",
      text: options.actionLabel,
      attrs: { type: "button" },
    });
    button.addEventListener("click", () => {
      removeBanner(kind, message);
      options.onAction();
    });
    children.push(button);
  }
  const banner = el("div", { className: "banner", attrs: { "data-kind": kind, role: kind === "danger" ? "alert" : "status" } }, children);
  banner.dataset.key = key;
  bannerRegion.append(banner);
}

function removeBanner(kind, message) {
  const key = `${kind}:${message}`;
  state.lastBannerKeys.delete(key);
  for (const node of bannerRegion.querySelectorAll(".banner")) {
    if (node.dataset.key === key) node.remove();
  }
}

function clearBanners() {
  state.lastBannerKeys.clear();
  bannerRegion.replaceChildren();
}

function showSessionExpired() {
  if (state.sessionExpired) return;
  state.sessionExpired = true;
  stopLiveUpdates();
  setDaemonStatus("Session expired", "down");
  clearBanners();
  const notice = el("section", { className: "stub-card", attrs: { role: "alert" } }, [
    el("h2", { text: "Session expired" }),
    el("p", { text: "Re-open the URL printed by `sftpsync ui`. The bootstrap token is single-use for this server process." }),
  ]);
  main.replaceChildren(notice);
  setTitle("sftpsync");
}

function setTitle(title) {
  titleEl.textContent = title;
  document.title = `sftpsync — ${title}`;
  titleEl.focus({ preventScroll: false });
}

async function apiFetch(method, path, body) {
  const headers = {};
  if (body !== undefined) headers["Content-Type"] = "application/json";
  if (method !== "GET" && method !== "HEAD" && state.csrfToken) {
    headers["X-CSRF-Token"] = state.csrfToken;
  }
  let response;
  try {
    response = await fetch(path, {
      method,
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch (err) {
    showBanner("danger", "Cannot reach the sftpsync Web UI server. Retry the page.", {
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
    showBanner("danger", "Session validation failed; reload from the `sftpsync ui` URL.");
    throw new Error("session validation failed");
  }
  return response;
}

async function connectLiveUpdates() {
  if (state.sessionExpired) return;
  stopLiveUpdates();
  removeBanner("danger", "Cannot reach sftpsyncd. Start the daemon and retry.");
  const source = new EventSource("/api/events?topic=jobs");
  state.source = source;
  source.addEventListener("jobs", (event) => {
    try {
      const jobs = JSON.parse(event.data);
      state.jobs = Array.isArray(jobs) ? jobs : [];
      state.daemonDown = false;
      setDaemonStatus("Daemon connected", "connected");
      removeBanner("danger", "Cannot reach sftpsyncd. Start the daemon and retry.");
      renderRoute();
    } catch {
      showBanner("warning", "Received an unreadable job snapshot; keeping the last view.");
    }
  });
  source.addEventListener("error", (event) => {
    if (event && typeof event.data === "string" && event.data.length > 0) {
      setDaemonDown(event.data);
      return;
    }
    // Native EventSource error: fall back to polling while it reconnects.
    startPollingFallback();
  });
}

function setDaemonDown(detail) {
  state.daemonDown = true;
  setDaemonStatus("Daemon unreachable", "down");
  const message = detail && detail.length > 0
    ? `Cannot reach sftpsyncd: ${detail}`
    : "Cannot reach sftpsyncd. Start the daemon and retry.";
  showBanner("danger", message, { actionLabel: "Retry", onAction: () => connectLiveUpdates() });
}

function stopLiveUpdates() {
  if (state.source) {
    state.source.close();
    state.source = null;
  }
  if (state.pollTimer) {
    clearTimeout(state.pollTimer);
    state.pollTimer = null;
  }
}

function startPollingFallback() {
  if (state.pollTimer || state.sessionExpired) return;
  setDaemonStatus("Reconnecting…", "down");
  const tick = async () => {
    state.pollTimer = null;
    if (state.sessionExpired) return;
    try {
      const response = await apiFetch("GET", "/api/jobs");
      if (response.ok) {
        const jobs = await response.json();
        state.jobs = Array.isArray(jobs) ? jobs : [];
        state.daemonDown = false;
        setDaemonStatus("Daemon connected", "connected");
        removeBanner("danger", "Cannot reach sftpsyncd. Start the daemon and retry.");
        renderRoute();
      } else {
        setDaemonDown(await response.text());
      }
    } catch {
      setDaemonDown(null);
    }
    if (!state.sessionExpired) {
      const active = state.jobs.some((job) => ["scanning", "downloading"].includes(job?.status?.phase));
      state.pollTimer = setTimeout(tick, active ? 1000 : 30000);
    }
  };
  state.pollTimer = setTimeout(tick, 1000);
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
  if (!raw.startsWith("#/")) return { name: "dashboard", params: [] };
  const path = raw.slice(1);
  const parts = path.split("/").filter((part) => part.length > 0);
  if (parts.length === 0) return { name: "dashboard", params: [] };
  if (parts[0] === "jobs" && parts[1] === "new") return { name: "add-job", params: [] };
  if (parts[0] === "jobs" && parts.length >= 2) return { name: "job-detail", params: [decodeURIComponent(parts[1])] };
  if (parts[0] === "activity") return { name: "activity", params: [] };
  if (parts[0] === "logs") return { name: "logs", params: [] };
  if (parts[0] === "diagnostics") return { name: "diagnostics", params: [] };
  return { name: "not-found", params: [] };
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
    if (event.key === "Escape" && sidebar.dataset.open === "true") {
      closeDrawer();
      menuButton.focus();
    }
  });
  window.addEventListener("hashchange", () => {
    if (!location.hash.startsWith("#/") && location.hash !== "") return;
    renderRoute();
  });
}

function renderRoute() {
  if (state.sessionExpired) return;
  const route = parseRoute();
  setActiveNav(route.name);
  switch (route.name) {
    case "dashboard":
      setTitle("Dashboard");
      renderDashboard();
      break;
    case "add-job":
      setTitle("Add Job");
      renderStub(
        "Add a sync job",
        "The four-step job wizard, connection test, and config save workflow are planned for the next Web UI iteration (#56). For now create a job from the terminal with `sftpsync init`.",
      );
      break;
    case "job-detail":
      setTitle("Job");
      renderJobStub(route.params[0]);
      break;
    case "activity":
      setTitle("Activity / History");
      renderStub(
        "Activity and transfer history",
        "Cross-job transfer history is planned for the next Web UI iteration (#57), backed by the daemon history endpoint.",
      );
      break;
    case "logs":
      setTitle("Logs");
      renderStub(
        "Daemon logs",
        "The live log viewer with job and level filters is planned for the next Web UI iteration (#57). For now run `sftpsync logs` in a terminal.",
      );
      break;
    case "diagnostics":
      setTitle("Diagnostics");
      renderStub(
        "Diagnostics",
        "The visual doctor checklist is planned for the next Web UI iteration (#57). For now run `sftpsync doctor` in a terminal.",
      );
      break;
    default:
      setTitle("Not found");
      renderStub("Page not found", "That route does not exist. Return to the dashboard to see your sync jobs.");
      break;
  }
}

function renderDashboard() {
  const jobs = state.jobs;
  const activeCount = jobs.filter((job) => ["scanning", "downloading"].includes(job?.status?.phase)).length;
  const errorCount = jobs.filter((job) => job?.status?.last_error).length;

  const summary = el("div", { className: "summary" }, [
    stat("Jobs", String(jobs.length)),
    stat("Active", String(activeCount)),
    stat("Errors", String(errorCount)),
  ]);

  if (jobs.length === 0) {
    if (state.daemonDown) {
      const card = el("section", { className: "empty-state" }, [
        el("h2", { text: "sftpsyncd is not reachable" }),
        el("p", { text: "Start the daemon to load your sync jobs. This page will update when it reconnects." }),
      ]);
      main.replaceChildren(el("section", { className: "view" }, [summary, card]));
      return;
    }
    const empty = el("section", { className: "empty-state" }, [
      el("h2", { text: "No sync jobs yet" }),
      el("p", { text: "Add a job from the terminal with `sftpsync init`, then it will appear here with live progress." }),
    ]);
    main.replaceChildren(el("section", { className: "view" }, [summary, empty]));
    return;
  }

  const list = el("ul", { className: "job-list" });
  for (const job of jobs) {
    list.append(renderJobCard(job));
  }
  main.replaceChildren(
    el("section", { className: "view" }, [
      el("p", { className: "lede", text: "Live job summaries from the local daemon. Actions and detailed views are coming in the next UI iteration." }),
      summary,
      list,
    ]),
  );
}

function stat(label, value) {
  return el("div", { className: "stat" }, [
    el("span", { className: "stat-label", text: label }),
    el("span", { className: "stat-value", text: value }),
  ]);
}

function renderJobCard(job) {
  const status = job.status || {};
  const phase = status.phase || "idle";
  const head = el("div", { className: "job-head" }, [
    el("h2", { className: "job-name", text: job.name || job.id || "Unnamed job" }),
    el("span", { className: "badge", text: phaseLabel(status), attrs: { "data-phase": phase } }),
    status.paused_by_schedule ? el("span", { className: "badge", text: "Paused by schedule", attrs: { "data-kind": "schedule" } }) : null,
    el("span", { className: "job-id", text: job.id || "" }),
  ]);

  const meta = el("div", { className: "job-meta" });
  meta.append(el("span", {}, [
    el("span", { text: "Destination: " }),
    el("span", { className: "path", text: job.local_path || "—" }),
  ]));
  meta.append(el("span", {}, [
    el("span", { text: "Config: " }),
    el("span", { className: "path", text: job.config_path || "—" }),
  ]));
  meta.append(el("span", { text: `Last success: ${formatTime(status.last_successful_sync)}` }));

  const progressRow = el("div", { className: "progress-row" });
  const total = Number(status.bytes_total || 0);
  const completed = Number(status.bytes_completed || 0);
  const progress = el("progress");
  if (total > 0) {
    progress.max = 100;
    progress.value = Math.max(0, Math.min(100, (completed / total) * 100));
    progress.setAttribute("aria-label", `Byte progress: ${percentLabel(completed, total)}`);
    progressRow.append(progress, el("span", { text: `${formatBytes(completed)} of ${formatBytes(total)} (${percentLabel(completed, total)})` }));
  } else {
    progress.max = 100;
    progress.value = 0;
    progress.setAttribute("aria-label", "Byte progress unavailable");
    progressRow.append(el("span", { text: "Byte progress: —" }));
  }

  const batchTotal = Number(status.batch_total || 0);
  const filesText = batchTotal > 0
    ? `Files: ${Number(status.completed || 0)}/${batchTotal} complete, ${Number(status.failed || 0)} failed, ${Number(status.remaining || 0)} remaining`
    : `Files discovered: ${Number(status.files_total || 0)}`;

  const rows = [
    head,
    meta,
    el("div", { className: "job-meta" }, [
      el("span", { text: filesText }),
      status.current_file ? el("span", {}, [el("span", { text: "Current file: " }), el("span", { className: "path", text: status.current_file })]) : null,
    ]),
    progressRow,
  ];
  if (status.last_error) {
    rows.push(el("p", { className: "error-text", text: status.last_error, attrs: { role: "alert" } }));
  }
  return el("li", { className: "job-card" }, rows);
}

function renderJobStub(id) {
  const job = state.jobs.find((entry) => entry.id === id);
  const card = el("section", { className: "stub-card" });
  if (job) {
    card.append(
      el("h2", { text: job.name || job.id }),
      el("p", { className: "path", text: `Job id: ${job.id}` }),
      el("p", { text: "Detailed job progress, controls, and history arrive in the next UI iteration (#55 and #57)." }),
    );
  } else {
    card.append(
      el("h2", { text: "Job not found" }),
      el("p", { text: "This job is not in the current daemon snapshot. It may have been removed." }),
    );
  }
  const back = el("p", {}, [el("a", { href: "#/", text: "Back to dashboard" })]);
  card.append(back);
  main.replaceChildren(el("section", { className: "view" }, [card]));
}

function renderStub(heading, message) {
  const card = el("section", { className: "stub-card" }, [
    el("h2", { text: heading }),
    el("p", { text: message }),
    el("p", {}, [el("a", { href: "#/", text: "Back to dashboard" })]),
  ]);
  main.replaceChildren(el("section", { className: "view" }, [card]));
}

function phaseLabel(status) {
  const phase = status.phase || "idle";
  if (status.paused && ["scanning", "downloading"].includes(phase)) return `${phase} (paused)`;
  if (status.paused) return "paused";
  return phase;
}

function formatTime(value) {
  if (!value) return "never";
  const date = new Date(value);
  if (Number.isNaN(date.getTime()) || date.getUTCFullYear() <= 1) return "never";
  return date.toLocaleString();
}

function formatBytes(bytes) {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let value = bytes;
  let index = 0;
  while (value >= 1024 && index < units.length - 1) {
    value /= 1024;
    index += 1;
  }
  const digits = index === 0 ? 0 : 1;
  return `${value.toFixed(digits)} ${units[index]}`;
}

function percentLabel(completed, total) {
  if (!Number.isFinite(total) || total <= 0) return "—";
  return `${Math.max(0, Math.min(100, Math.round((completed / total) * 100)))}%`;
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
    renderRoute();
    connectLiveUpdates();
  } catch {
    showSessionExpired();
  }
}

start();
