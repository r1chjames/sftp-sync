// Views for Activity / History, Logs, and Diagnostics.
// All DOM is built with textContent and safe attributes; log lines and history
// fields are treated as untrusted text.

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

function tableCell(content, label) {
  const children = typeof content === "string" ? [el("span", { text: content })] : [content];
  return el("td", { attrs: { "data-label": label } }, children);
}

function optionNode(value, label) {
  return el("option", { text: label, attrs: { value } });
}

function createCopyStatus() {
  return el("span", { className: "copy-status", attrs: { "aria-live": "polite" } });
}

function announceTo(ctx, node, message) {
  setText(node, message);
  if (ctx && typeof ctx.announce === "function") ctx.announce(message);
}

// ---------------------------------------------------------------------------
// Activity / History
// ---------------------------------------------------------------------------

export function buildActivityView(ctx) {
  let destroyed = false;
  const state = {
    jobs: [],
    items: [],
    loading: false,
    loaded: false,
    error: "",
    partialErrors: [],
    jobFilter: "all",
    outcomeFilter: "all",
    search: "",
    seq: 0,
  };

  const outcomeOptions = [
    ["all", "All"],
    ["imported", "Imported"],
    ["renamed", "Renamed"],
    ["skipped", "Skipped"],
    ["failed", "Failed"],
  ];

  const refreshBtn = el("button", {
    className: "button",
    text: "Refresh",
    attrs: { type: "button", "aria-label": "Refresh activity history" },
  });
  refreshBtn.addEventListener("click", () => loadActivity());

  const jobSelectId = "activity-job-filter";
  const jobSelect = el("select", {
    className: "input select",
    attrs: { id: jobSelectId, "aria-label": "Filter activity by job" },
  });
  jobSelect.append(optionNode("all", "All jobs"));
  jobSelect.addEventListener("change", () => {
    state.jobFilter = jobSelect.value || "all";
    renderActivity();
  });
  const jobField = el("div", { className: "search-field" }, [
    el("label", { className: "field-label", text: "Job", attrs: { for: jobSelectId } }),
    jobSelect,
  ]);

  const chips = [];
  const chipsHost = el("div", { className: "chips" });
  for (const [value, label] of outcomeOptions) {
    const chip = el("button", {
      className: "chip",
      text: label,
      attrs: { type: "button", "aria-pressed": value === state.outcomeFilter ? "true" : "false" },
    });
    chip.addEventListener("click", () => {
      state.outcomeFilter = value;
      for (const entry of chips) {
        entry.button.setAttribute("aria-pressed", entry.value === value ? "true" : "false");
      }
      renderActivity();
    });
    chips.push({ value, label, button: chip });
    chipsHost.append(chip);
  }
  const outcomeFieldset = el("fieldset", { className: "filter-fieldset" }, [
    el("legend", { text: "Outcome" }),
    chipsHost,
  ]);

  const searchId = "activity-search";
  const searchInput = el("input", {
    className: "input",
    attrs: { type: "search", id: searchId, placeholder: "File, detail, or error" },
  });
  searchInput.addEventListener("input", () => {
    state.search = searchInput.value;
    renderActivity();
  });
  const searchField = el("div", { className: "search-field" }, [
    el("label", { className: "field-label", text: "Search", attrs: { for: searchId } }),
    searchInput,
  ]);

  const loading = el("p", { className: "history-status", text: "Loading activity…" });
  loading.hidden = true;
  const empty = el("p", { className: "history-status", text: "No activity yet." });
  empty.hidden = true;

  const errorText = el("p", { text: "" });
  const retryBtn = el("button", { className: "button", text: "Retry", attrs: { type: "button" } });
  retryBtn.addEventListener("click", () => loadActivity());
  const errorBox = el("div", { className: "history-error", attrs: { role: "alert" } }, [errorText, retryBtn]);
  errorBox.hidden = true;

  const partialNote = el("p", { className: "activity-note" });
  partialNote.hidden = true;

  const tbody = el("tbody");
  const table = el("table", { className: "history-table activity-table" }, [
    el("caption", { text: "Recent transfer outcomes across all jobs, newest first" }),
    el("thead", {}, [
      el("tr", {}, [
        el("th", { text: "Time", attrs: { scope: "col" } }),
        el("th", { text: "Job", attrs: { scope: "col" } }),
        el("th", { text: "File", attrs: { scope: "col" } }),
        el("th", { text: "Outcome", attrs: { scope: "col" } }),
        el("th", { text: "Size", attrs: { scope: "col" } }),
        el("th", { text: "Detail / error", attrs: { scope: "col" } }),
      ]),
    ]),
    tbody,
  ]);
  table.hidden = true;

  const card = el("section", { className: "history-card", attrs: { "aria-label": "Activity history" } }, [
    el("div", { className: "history-controls" }, [jobField, outcomeFieldset, searchField]),
    loading,
    empty,
    errorBox,
    partialNote,
    table,
  ]);

  const root = el("section", { className: "view view-activity" }, [
    el("div", { className: "view-head" }, [
      el("p", { className: "lede", text: "Recent file transfer outcomes across all sync jobs, newest first." }),
      el("div", { className: "view-actions" }, [refreshBtn]),
    ]),
    card,
  ]);

  const refs = {
    root,
    refreshBtn,
    jobSelect,
    chips,
    searchInput,
    loading,
    empty,
    errorBox,
    errorText,
    partialNote,
    table,
    tbody,
    card,
  };

  function timestamp(value) {
    const parsed = Date.parse(value);
    return Number.isFinite(parsed) ? parsed : 0;
  }

  function populateJobs() {
    const current = state.jobFilter;
    jobSelect.replaceChildren(optionNode("all", "All jobs"));
    let found = current === "all";
    for (const job of state.jobs) {
      if (!job || !job.id) continue;
      if (job.id === current) found = true;
      jobSelect.append(optionNode(job.id, ctx.jobDisplayName(job)));
    }
    if (!found) state.jobFilter = "all";
    jobSelect.value = state.jobFilter;
  }

  function visibleItems() {
    const query = state.search.trim().toLowerCase();
    return state.items.filter((item) => {
      if (state.jobFilter !== "all" && item.jobId !== state.jobFilter) return false;
      if (state.outcomeFilter !== "all" && item.outcome !== state.outcomeFilter) return false;
      if (!query) return true;
      const fields = [item.path, item.detail, item.error, item.outcome];
      return fields.some((field) => typeof field === "string" && field.toLowerCase().includes(query));
    });
  }

  function renderRows(items) {
    tbody.replaceChildren();
    for (const item of items) {
      const outcome = item.outcome || "—";
      const outcomeCell = el("span", {
        className: "outcome",
        attrs: { "data-outcome": item.outcome || "" },
      }, [
        el("span", { className: "badge-dot", attrs: { "aria-hidden": "true" } }),
        el("span", { text: outcome }),
      ]);
      const jobLabel = item.jobName || item.jobId;
      const jobLink = el("a", {
        href: `#/jobs/${encodeURIComponent(item.jobId)}`,
        text: jobLabel,
      });
      const detailValue = item.error || item.detail || "—";
      const bytes = Number(item.bytes || 0);
      const sizeText = Number.isFinite(bytes) && bytes > 0 ? ctx.formatBytes(bytes) : "—";
      const timeText = ctx.formatTimeOrDash ? ctx.formatTimeOrDash(item.time) : ctx.formatTime(item.time);
      tbody.append(el("tr", {}, [
        tableCell(timeText, "Time"),
        tableCell(jobLink, "Job"),
        tableCell(item.path || "—", "File"),
        tableCell(outcomeCell, "Outcome"),
        tableCell(sizeText, "Size"),
        tableCell(detailValue, "Detail / error"),
      ]));
    }
  }

  function setEmptyMessage() {
    if (state.search.trim() || state.outcomeFilter !== "all" || state.jobFilter !== "all") {
      setText(empty, "No transfer activity matches these filters.");
    } else if (state.jobs.length === 0) {
      setText(empty, "No sync jobs yet. Add a job to start recording transfer activity.");
    } else {
      setText(empty, "No transfer history yet. Outcomes will appear here as jobs scan and download.");
    }
  }

  function renderActivity() {
    refreshBtn.disabled = state.loading;
    for (const entry of chips) {
      entry.button.setAttribute("aria-pressed", entry.value === state.outcomeFilter ? "true" : "false");
    }
    loading.hidden = !state.loading;
    if (state.error) {
      errorBox.hidden = false;
      setText(errorText, state.error);
    } else {
      errorBox.hidden = true;
      setText(errorText, "");
    }
    if (state.partialErrors.length > 0) {
      partialNote.hidden = false;
      setText(partialNote, `Some job histories could not be loaded: ${state.partialErrors.join("; ")}`);
    } else {
      partialNote.hidden = true;
      setText(partialNote, "");
    }
    if (state.error) {
      table.hidden = true;
      empty.hidden = true;
      return;
    }
    if (state.loading && !state.loaded) {
      table.hidden = true;
      empty.hidden = true;
      return;
    }
    const items = visibleItems();
    if (items.length === 0) {
      table.hidden = true;
      if (state.loading) {
        empty.hidden = true;
      } else {
        empty.hidden = false;
        setEmptyMessage();
      }
      return;
    }
    empty.hidden = true;
    table.hidden = false;
    renderRows(items);
  }

  async function loadActivity() {
    const seq = ++state.seq;
    state.loading = true;
    state.error = "";
    state.partialErrors = [];
    renderActivity();
    let jobs;
    try {
      const response = await ctx.apiFetch("GET", "/api/jobs");
      if (seq !== state.seq || destroyed) return;
      if (!response.ok) {
        const message = (await response.text()).trim() || `Cannot load jobs (${response.status})`;
        if (seq !== state.seq || destroyed) return;
        state.error = message;
        state.items = [];
        state.loading = false;
        state.loaded = true;
        renderActivity();
        return;
      }
      const data = await response.json();
      jobs = Array.isArray(data) ? data : [];
    } catch {
      if (seq !== state.seq || destroyed) return;
      state.loading = false;
      state.loaded = true;
      state.error = ctx.isSessionExpired && ctx.isSessionExpired() ? "" : "Cannot reach the daemon.";
      renderActivity();
      return;
    }
    if (seq !== state.seq || destroyed) return;
    state.jobs = jobs;
    populateJobs();

    const results = await Promise.all(jobs.map(async (job) => {
      if (!job || !job.id) return { job, ok: true, items: [] };
      try {
        const response = await ctx.apiFetch(
          "GET",
          `/api/jobs/${encodeURIComponent(job.id)}/history?limit=100`,
        );
        if (!response.ok) {
          const message = (await response.text()).trim() || `History request failed (${response.status})`;
          return { job, ok: false, error: message };
        }
        const page = await response.json();
        const items = page && Array.isArray(page.items) ? page.items : [];
        return { job, ok: true, items };
      } catch {
        return { job, ok: false, error: "Cannot reach the daemon." };
      }
    }));
    if (seq !== state.seq || destroyed) return;

    const merged = [];
    const partial = [];
    for (const result of results) {
      if (result.ok) {
        for (const item of result.items) {
          if (!item || typeof item !== "object") continue;
          merged.push({
            ...item,
            jobId: result.job.id,
            jobName: ctx.jobDisplayName(result.job),
          });
        }
      } else if (!(ctx.isSessionExpired && ctx.isSessionExpired())) {
        partial.push(`${ctx.jobDisplayName(result.job)}: ${result.error}`);
      }
    }
    merged.sort((a, b) => timestamp(b.time) - timestamp(a.time));
    state.items = merged;
    state.partialErrors = partial;
    state.loading = false;
    state.loaded = true;
    renderActivity();
  }

  function activate() {
    populateJobs();
    loadActivity();
  }

  function destroy() {
    destroyed = true;
    state.seq += 1;
  }

  return {
    name: "activity",
    pageTitle: "Activity / History",
    root,
    refs,
    activate,
    destroy,
  };
}

// ---------------------------------------------------------------------------
// Logs Viewer
// ---------------------------------------------------------------------------

const LOG_LEVELS = [
  ["all", "All levels"],
  ["info", "Info"],
  ["warn", "Warn"],
  ["error", "Error"],
  ["debug", "Debug"],
];

const LOG_LINE_COUNTS = ["100", "250", "500", "1000"];

const REFRESH_INTERVAL_MS = 2000;

function normalizeLevel(value) {
  const level = String(value || "").trim().toLowerCase();
  switch (level) {
    case "warn":
    case "warning":
      return "warn";
    case "err":
    case "error":
      return "error";
    case "dbg":
    case "debug":
      return "debug";
    case "info":
      return "info";
    default:
      return "";
  }
}

function detectLogLevel(line) {
  const text = String(line || "");
  if (text.startsWith("{")) {
    try {
      const record = JSON.parse(text);
      if (record && typeof record === "object" && typeof record.level === "string") {
        const level = normalizeLevel(record.level);
        if (level) return level;
      }
    } catch {
      // Not JSON; fall through to text detection.
    }
  }
  const levelEq = text.match(/level\s*=\s*["']?(debug|info|warn|warning|err|error)["']?/i);
  if (levelEq) return normalizeLevel(levelEq[1]);
  const bracket = text.match(/\[(DEBUG|INFO|WARN|WARNING|ERR|ERROR)\]/i);
  if (bracket) return normalizeLevel(bracket[1]);
  const upper = text.match(/\b(DEBUG|INFO|WARN|WARNING|ERR|ERROR)\b/);
  if (upper) return normalizeLevel(upper[1]);
  return "";
}

function logLevelLabel(level) {
  switch (level) {
    case "debug":
      return "DEBUG";
    case "info":
      return "INFO";
    case "warn":
      return "WARN";
    case "error":
      return "ERROR";
    default:
      return "LOG";
  }
}

export function buildLogsView(options, ctx) {
  let destroyed = false;
  const initialJob = options && typeof options.job === "string" ? options.job : "";
  const state = {
    jobs: typeof ctx.getJobs === "function" ? ctx.getJobs() : [],
    job: initialJob,
    level: "all",
    lines: "100",
    auto: true,
    path: "",
    dataLines: [],
    missing: false,
    loading: false,
    loaded: false,
    error: "",
    updatedAt: null,
    seq: 0,
    timer: null,
  };

  const refreshBtn = el("button", {
    className: "button",
    text: "Refresh",
    attrs: { type: "button", "aria-label": "Refresh log lines" },
  });
  refreshBtn.addEventListener("click", () => loadLogs(true));

  const copyBtn = el("button", {
    className: "button",
    text: "Copy snippet",
    attrs: { type: "button", "aria-label": "Copy visible log lines to clipboard" },
  });
  const downloadBtn = el("button", {
    className: "button",
    text: "Download .log",
    attrs: { type: "button", "aria-label": "Download visible log lines as a .log file" },
  });

  const jobSelectId = "logs-job-filter";
  const jobSelect = el("select", {
    className: "input select",
    attrs: { id: jobSelectId, "aria-label": "Filter logs by job" },
  });
  jobSelect.addEventListener("change", () => {
    state.job = jobSelect.value || "";
    loadLogs(true);
  });

  const levelSelectId = "logs-level-filter";
  const levelSelect = el("select", {
    className: "input select",
    attrs: { id: levelSelectId, "aria-label": "Filter logs by level" },
  });
  for (const [value, label] of LOG_LEVELS) levelSelect.append(optionNode(value, label));
  levelSelect.value = state.level;
  levelSelect.addEventListener("change", () => {
    state.level = levelSelect.value || "all";
    loadLogs(true);
  });

  const linesSelectId = "logs-lines-count";
  const linesSelect = el("select", {
    className: "input select",
    attrs: { id: linesSelectId, "aria-label": "Number of log lines to show" },
  });
  for (const count of LOG_LINE_COUNTS) linesSelect.append(optionNode(count, `${count} lines`));
  linesSelect.value = state.lines;
  linesSelect.addEventListener("change", () => {
    state.lines = linesSelect.value || "100";
    loadLogs(true);
  });

  const autoId = "logs-auto-refresh";
  const autoInput = el("input", {
    attrs: { type: "checkbox", id: autoId },
    props: { checked: state.auto },
  });
  autoInput.addEventListener("change", () => {
    state.auto = autoInput.checked;
    if (state.auto) {
      loadLogs(false);
    } else {
      clearTimer();
      renderLogs();
    }
  });
  const autoField = el("div", { className: "checkbox-line logs-auto" }, [
    autoInput,
    el("label", { className: "field-label", text: "Auto-refresh (2s)", attrs: { for: autoId } }),
  ]);

  const jobField = el("div", { className: "search-field" }, [
    el("label", { className: "field-label", text: "Job", attrs: { for: jobSelectId } }),
    jobSelect,
  ]);
  const levelField = el("div", { className: "search-field" }, [
    el("label", { className: "field-label", text: "Level", attrs: { for: levelSelectId } }),
    levelSelect,
  ]);
  const linesField = el("div", { className: "search-field" }, [
    el("label", { className: "field-label", text: "Lines", attrs: { for: linesSelectId } }),
    linesSelect,
  ]);

  const pathText = el("code", { text: "—" });
  const pathRow = el("p", { className: "logs-path" }, [
    el("span", { text: "Log file: " }),
    pathText,
  ]);

  const helper = el("p", {
    className: "field-helper",
    text: "Job filtering matches log records tagged with the job ID. Some daemon log lines are untagged and appear only under All jobs.",
  });

  const statusLine = el("p", { className: "logs-status", attrs: { "aria-live": "polite", role: "status" } });
  const copyStatus = createCopyStatus();

  const viewer = el("div", {
    className: "logs-viewer",
    attrs: { role: "region", "aria-label": "Daemon log output", tabindex: "0" },
  });

  const errorText = el("p", { text: "" });
  const retryBtn = el("button", { className: "button", text: "Retry", attrs: { type: "button" } });
  retryBtn.addEventListener("click", () => loadLogs(true));
  const errorBox = el("div", { className: "history-error", attrs: { role: "alert" } }, [errorText, retryBtn]);
  errorBox.hidden = true;

  const toolbar = el("div", { className: "history-controls logs-controls" }, [
    jobField,
    levelField,
    linesField,
    autoField,
    el("div", { className: "logs-actions" }, [refreshBtn, copyBtn, downloadBtn]),
  ]);

  const card = el("section", { className: "history-card logs-card", attrs: { "aria-label": "Daemon logs" } }, [
    toolbar,
    pathRow,
    helper,
    el("div", { className: "logs-status-row" }, [statusLine, copyStatus]),
    errorBox,
    viewer,
  ]);

  const root = el("section", { className: "view view-logs" }, [
    el("div", { className: "view-head" }, [
      el("p", { className: "lede", text: "Live-tail the daemon log with job and level filters." }),
    ]),
    card,
  ]);

  const refs = {
    root,
    refreshBtn,
    copyBtn,
    downloadBtn,
    jobSelect,
    levelSelect,
    linesSelect,
    autoInput,
    pathText,
    statusLine,
    copyStatus,
    errorBox,
    errorText,
    viewer,
    card,
  };

  function clearTimer() {
    if (state.timer) {
      clearTimeout(state.timer);
      state.timer = null;
    }
  }

  function scheduleNext() {
    clearTimer();
    if (destroyed || !state.auto) return;
    if (ctx.isSessionExpired && ctx.isSessionExpired()) return;
    if (typeof document !== "undefined" && document.hidden) return;
    state.timer = setTimeout(() => {
      state.timer = null;
      if (destroyed || !state.auto || document.hidden) return;
      loadLogs(false);
    }, REFRESH_INTERVAL_MS);
  }

  function onVisibilityChange() {
    if (destroyed) return;
    if (document.hidden) {
      clearTimer();
      return;
    }
    if (state.auto && !state.loading) loadLogs(false);
  }
  document.addEventListener("visibilitychange", onVisibilityChange);

  function populateJobSelect() {
    const current = state.job;
    jobSelect.replaceChildren(optionNode("", "All jobs"));
    let found = current === "";
    for (const job of state.jobs) {
      if (!job || !job.id) continue;
      if (job.id === current) found = true;
      jobSelect.append(optionNode(job.id, ctx.jobDisplayName(job)));
    }
    if (!found && current) {
      jobSelect.append(optionNode(current, `${current} (selected)`));
    }
    jobSelect.value = current;
  }

  async function refreshJobs() {
    try {
      const response = await ctx.apiFetch("GET", "/api/jobs");
      if (destroyed || !response.ok) return;
      const jobs = await response.json();
      if (destroyed || !Array.isArray(jobs)) return;
      state.jobs = jobs;
      populateJobSelect();
    } catch {
      // The logs load path surfaces connection errors; keep the existing options.
    }
  }

  function copySnippet() {
    if (state.dataLines.length === 0) {
      announceTo(ctx, copyStatus, "No log lines to copy");
      return;
    }
    const text = state.dataLines.join("\n");
    ctx.copyText(text, (message) => announceTo(ctx, copyStatus, message));
  }

  function downloadSnippet() {
    if (state.dataLines.length === 0) {
      announceTo(ctx, copyStatus, "No log lines to download");
      return;
    }
    const content = state.dataLines.join("\n") + "\n";
    const scope = state.job ? state.job.replace(/[^a-zA-Z0-9_-]/g, "_") : "all";
    const stamp = new Date().toISOString().replace(/[:.]/g, "-");
    const blob = new Blob([content], { type: "text/plain;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const link = el("a", { attrs: { href: url, download: `sftpsync-logs-${scope}-${stamp}.log` } });
    link.style.display = "none";
    document.body.append(link);
    link.click();
    link.remove();
    setTimeout(() => URL.revokeObjectURL(url), 0);
    announceTo(ctx, copyStatus, "Download started");
  }
  copyBtn.addEventListener("click", copySnippet);
  downloadBtn.addEventListener("click", downloadSnippet);

  function renderViewer() {
    const nearBottom = viewer.scrollHeight - viewer.scrollTop - viewer.clientHeight < 40;
    viewer.replaceChildren();
    if (state.error) {
      viewer.append(el("p", { className: "logs-empty", text: "Log lines are unavailable while the request fails." }));
      return;
    }
    if (state.loading && !state.loaded) {
      viewer.append(el("p", { className: "logs-empty", text: "Loading log lines…" }));
      return;
    }
    if (state.missing) {
      viewer.append(el("p", { className: "logs-empty" }, [
        el("span", { text: "No daemon log yet at " }),
        el("code", { text: state.path || "the configured log path" }),
        el("span", { text: ". Start sftpsyncd to create it." }),
      ]));
      return;
    }
    if (state.dataLines.length === 0) {
      const filtered = state.job !== "" || state.level !== "all";
      viewer.append(el("p", {
        className: "logs-empty",
        text: filtered
          ? "No log lines match the current filters."
          : "The daemon log is empty.",
      }));
      return;
    }
    for (const line of state.dataLines) {
      const level = detectLogLevel(line);
      const badge = el("span", {
        className: "log-level",
        text: logLevelLabel(level),
        attrs: { "data-level": level || "unknown" },
      });
      const text = el("span", { className: "log-text", text: line });
      viewer.append(el("div", { className: "log-line", attrs: { "data-level": level || "unknown" } }, [
        badge,
        text,
      ]));
    }
    if (nearBottom) viewer.scrollTop = viewer.scrollHeight;
  }

  function renderStatus() {
    let message;
    if (state.error) {
      message = "Request failed";
    } else if (state.loading) {
      message = "Refreshing…";
    } else if (state.missing) {
      message = "No log file yet";
    } else if (state.loaded) {
      const time = state.updatedAt ? state.updatedAt.toLocaleTimeString() : "—";
      const suffix = state.auto ? " · auto-refresh on" : " · auto-refresh off";
      message = `Showing ${state.dataLines.length} line(s) · updated ${time}${suffix}`;
    } else {
      message = "Loading…";
    }
    setText(statusLine, message);
  }

  function renderLogs() {
    refreshBtn.disabled = state.loading;
    copyBtn.disabled = state.dataLines.length === 0;
    downloadBtn.disabled = state.dataLines.length === 0;
    setText(pathText, state.path || "—");
    if (state.error) {
      errorBox.hidden = false;
      setText(errorText, state.error);
    } else {
      errorBox.hidden = true;
      setText(errorText, "");
    }
    renderStatus();
    renderViewer();
  }

  async function loadLogs(manual) {
    clearTimer();
    const seq = ++state.seq;
    state.loading = true;
    if (manual) state.error = "";
    renderLogs();
    const params = new URLSearchParams();
    params.set("lines", state.lines);
    if (state.job) params.set("job", state.job);
    if (state.level && state.level !== "all") params.set("level", state.level);
    try {
      const response = await ctx.apiFetch("GET", `/api/logs?${params.toString()}`);
      if (seq !== state.seq || destroyed) return;
      if (!response.ok) {
        state.error = (await response.text()).trim() || `Log request failed (${response.status})`;
        state.dataLines = [];
        state.missing = false;
        state.loading = false;
        state.loaded = true;
        renderLogs();
        scheduleNext();
        return;
      }
      const data = await response.json();
      if (seq !== state.seq || destroyed) return;
      state.path = data && typeof data.path === "string" ? data.path : "";
      state.dataLines = data && Array.isArray(data.lines) ? data.lines.map((line) => String(line)) : [];
      state.missing = Boolean(data && data.missing);
      state.error = "";
      state.updatedAt = new Date();
      state.loaded = true;
    } catch {
      if (seq !== state.seq || destroyed) return;
      state.loading = false;
      state.loaded = true;
      state.error = ctx.isSessionExpired && ctx.isSessionExpired() ? "" : "Cannot reach the daemon.";
      renderLogs();
      scheduleNext();
      return;
    }
    state.loading = false;
    renderLogs();
    scheduleNext();
  }

  function activate() {
    populateJobSelect();
    loadLogs(true);
    refreshJobs();
  }

  function destroy() {
    destroyed = true;
    state.seq += 1;
    clearTimer();
    document.removeEventListener("visibilitychange", onVisibilityChange);
  }

  return {
    name: "logs",
    pageTitle: "Logs",
    root,
    refs,
    activate,
    destroy,
  };
}

// ---------------------------------------------------------------------------
// Diagnostics / Doctor
// ---------------------------------------------------------------------------

function checkStatusLabel(status) {
  switch (status) {
    case "ok":
      return "OK";
    case "warn":
      return "WARN";
    case "fail":
      return "FAIL";
    default:
      return String(status || "unknown").toUpperCase();
  }
}

function createStatusBadge(status, extraClass) {
  const className = extraClass ? `badge ${extraClass}` : "badge";
  return el("span", { className, attrs: { "data-status": status || "unknown" } }, [
    el("span", { className: "badge-dot", attrs: { "aria-hidden": "true" } }),
    el("span", { text: checkStatusLabel(status) }),
  ]);
}

export function buildDiagnosticsView(ctx) {
  let destroyed = false;
  const state = {
    report: null,
    loading: false,
    loaded: false,
    error: "",
    seq: 0,
  };

  const refreshBtn = el("button", {
    className: "button button-primary",
    text: "Re-run checks",
    attrs: { type: "button", "aria-label": "Re-run diagnostic checks" },
  });
  refreshBtn.addEventListener("click", () => loadReport());

  const copyBtn = el("button", {
    className: "button",
    text: "Copy report JSON",
    attrs: { type: "button", "aria-label": "Copy diagnostic report JSON" },
  });
  copyBtn.disabled = true;

  const overallBadgeHost = el("span", { className: "doctor-overall-badge" });
  const summaryLine = el("p", { className: "doctor-summary", attrs: { "aria-live": "polite" } });

  const copyStatus = createCopyStatus();
  copyBtn.addEventListener("click", () => {
    if (!state.report) {
      announceTo(ctx, copyStatus, "No report to copy");
      return;
    }
    const text = JSON.stringify(state.report, null, 2);
    ctx.copyText(text, (message) => announceTo(ctx, copyStatus, message));
  });

  const loading = el("p", { className: "history-status", text: "Running diagnostics…" });
  loading.hidden = true;

  const errorText = el("p", { text: "" });
  const retryBtn = el("button", { className: "button", text: "Retry", attrs: { type: "button" } });
  retryBtn.addEventListener("click", () => loadReport());
  const errorBox = el("div", { className: "history-error", attrs: { role: "alert" } }, [errorText, retryBtn]);
  errorBox.hidden = true;

  const checkList = el("ul", { className: "doctor-list" });
  const empty = el("p", { className: "history-status", text: "No diagnostic checks returned." });
  empty.hidden = true;

  const card = el("section", { className: "history-card doctor-card", attrs: { "aria-label": "Diagnostics report" } }, [
    el("div", { className: "doctor-head" }, [
      el("div", { className: "doctor-head-main" }, [overallBadgeHost, summaryLine]),
      el("div", { className: "view-actions" }, [refreshBtn, copyBtn]),
    ]),
    loading,
    errorBox,
    empty,
    checkList,
    el("div", { className: "copy-row" }, [copyStatus]),
  ]);

  const root = el("section", { className: "view view-diagnostics" }, [
    el("div", { className: "view-head" }, [
      el("p", {
        className: "lede",
        text: "Read-only health checks matching `sftpsync doctor`. Secret values are never included.",
      }),
      el("p", { className: "view-links" }, [
        el("a", { href: "#/logs", text: "Open logs" }),
        el("span", { text: " · " }),
        el("a", { href: "#/", text: "Back to dashboard" }),
      ]),
    ]),
    card,
  ]);

  const refs = {
    root,
    refreshBtn,
    copyBtn,
    overallBadgeHost,
    summaryLine,
    copyStatus,
    loading,
    errorBox,
    errorText,
    empty,
    checkList,
    card,
  };

  function countStatuses(checks) {
    const counts = { ok: 0, warn: 0, fail: 0 };
    for (const check of checks) {
      if (check && check.status === "ok") counts.ok += 1;
      else if (check && check.status === "warn") counts.warn += 1;
      else if (check && check.status === "fail") counts.fail += 1;
    }
    return counts;
  }

  function overallStatus(counts, report) {
    if (counts.fail > 0 || (report && report.ok === false)) return "fail";
    if (counts.warn > 0) return "warn";
    return "ok";
  }

  function renderReport() {
    refreshBtn.disabled = state.loading;
    copyBtn.disabled = !state.report || state.loading;
    loading.hidden = !state.loading;
    if (state.error) {
      errorBox.hidden = false;
      setText(errorText, state.error);
    } else {
      errorBox.hidden = true;
      setText(errorText, "");
    }
    if (!state.report) {
      overallBadgeHost.replaceChildren();
      setText(summaryLine, "");
      checkList.replaceChildren();
      empty.hidden = state.loading || Boolean(state.error);
      return;
    }
    const checks = Array.isArray(state.report.checks) ? state.report.checks : [];
    const counts = countStatuses(checks);
    const status = overallStatus(counts, state.report);
    overallBadgeHost.replaceChildren(createStatusBadge(status, "doctor-badge"));
    const version = state.report.version ? `sftpsync ${state.report.version}` : "sftpsync";
    setText(
      summaryLine,
      `${version} · ${checks.length} check(s): ${counts.ok} ok · ${counts.warn} warning(s) · ${counts.fail} failure(s)`,
    );
    checkList.replaceChildren();
    if (checks.length === 0) {
      empty.hidden = false;
      return;
    }
    empty.hidden = true;
    for (const check of checks) {
      const checkStatus = check && check.status ? check.status : "unknown";
      const header = el("div", { className: "doctor-check-head" }, [
        createStatusBadge(checkStatus, "doctor-badge"),
        el("code", { className: "doctor-name", text: check && check.name ? check.name : "check" }),
      ]);
      const detail = el("p", {
        className: "doctor-detail",
        text: check && check.detail ? check.detail : "No detail provided.",
      });
      const body = [header, detail];
      if (check && check.fix) {
        const copyFix = el("button", {
          className: "button",
          text: "Copy fix",
          attrs: { type: "button", "aria-label": `Copy suggestion for ${check.name || "check"}` },
        });
        copyFix.addEventListener("click", () => {
          ctx.copyText(check.fix, (message) => announceTo(ctx, copyStatus, message));
        });
        const fixText = el("code", { text: check.fix });
        body.push(el("div", { className: "doctor-fix" }, [
          el("span", { className: "field-label", text: "Suggested fix" }),
          fixText,
          copyFix,
        ]));
      }
      checkList.append(el("li", {
        className: "doctor-check",
        attrs: { "data-status": checkStatus },
      }, body));
    }
  }

  async function loadReport() {
    const seq = ++state.seq;
    state.loading = true;
    state.error = "";
    renderReport();
    try {
      const response = await ctx.apiFetch("GET", "/api/doctor");
      if (seq !== state.seq || destroyed) return;
      if (!response.ok) {
        state.error = (await response.text()).trim() || `Diagnostics request failed (${response.status})`;
        state.loading = false;
        state.loaded = true;
        renderReport();
        return;
      }
      const data = await response.json();
      if (seq !== state.seq || destroyed) return;
      state.report = data && typeof data === "object" ? data : null;
      state.loaded = true;
    } catch {
      if (seq !== state.seq || destroyed) return;
      state.loaded = true;
      state.error = ctx.isSessionExpired && ctx.isSessionExpired() ? "" : "Cannot reach the daemon.";
    }
    state.loading = false;
    renderReport();
  }

  function activate() {
    loadReport();
  }

  function destroy() {
    destroyed = true;
    state.seq += 1;
  }

  return {
    name: "diagnostics",
    pageTitle: "Diagnostics",
    root,
    refs,
    activate,
    destroy,
  };
}
