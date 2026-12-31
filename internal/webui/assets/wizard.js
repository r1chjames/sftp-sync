const AUTH_OPTIONS = [
  {
    value: "ssh-agent",
    label: "SSH agent",
    description: "Uses your running ssh-agent. No credential reference is stored in the config.",
  },
  {
    value: "key",
    label: "Private key",
    description: "Uses an SSH private key file with an optional passphrase file or keychain entry.",
  },
  {
    value: "password_file",
    label: "Password file",
    description: "Reads the SFTP password from a local file with restricted permissions.",
  },
  {
    value: "password_keychain",
    label: "Password keychain",
    description: "Reads the SFTP password from the OS keychain.",
  },
];

const AUTH_LABELS = {
  "ssh-agent": "SSH agent",
  key: "Private key",
  password_file: "Password file",
  password_keychain: "Password keychain",
  password: "Plaintext password (unsupported)",
};

const EXTENSION_PRESETS = [
  { id: "photos", label: "Photos", extensions: [".jpg", ".jpeg", ".png", ".heic", ".tiff"] },
  {
    id: "raw+jpeg",
    label: "RAW + JPEG",
    extensions: [".jpg", ".jpeg", ".heic", ".raw", ".cr2", ".cr3", ".arw", ".nef", ".dng", ".mov"],
  },
  { id: "videos", label: "Videos", extensions: [".mp4", ".mov", ".m4v", ".avi", ".mkv"] },
  { id: "all", label: "All files", extensions: [] },
  { id: "custom", label: "Custom", extensions: null },
];

const STEP_TITLES = ["Connection & auth", "Rules & schedule", "Test & preview", "Review & save"];

const FIELD_IDS = {
  step1: [
    "wizard-name",
    "wizard-host",
    "wizard-port",
    "wizard-user",
    "wizard-auth",
    "wizard-key-path",
    "wizard-passphrase-file",
    "wizard-passphrase-keychain",
    "wizard-password-file",
    "wizard-password-keychain",
    "wizard-remote-path",
    "wizard-local-path",
  ],
  step2: [
    "wizard-extensions",
    "wizard-folder-structure",
    "wizard-group-sidecars",
    "wizard-include",
    "wizard-exclude",
    "wizard-since",
    "wizard-until",
    "wizard-collision-policy",
    "wizard-verify",
    "wizard-interval",
    "wizard-workers",
    "wizard-max-attempts",
    "wizard-max-bytes",
    "wizard-quiet-enabled",
    "wizard-quiet-start",
    "wizard-quiet-end",
    "wizard-quiet-timezone",
  ],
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

function optionNodes(options) {
  return options.map(([value, label]) => el("option", { text: label, attrs: { value } }));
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

function intValue(input) {
  const raw = input.value.trim();
  if (!/^-?\d+$/.test(raw)) return Number.NaN;
  return Number(raw);
}

function parseExtensions(value) {
  const out = [];
  const seen = new Set();
  for (const part of String(value).split(/[,\s]+/)) {
    let token = part.trim().toLowerCase();
    if (!token) continue;
    if (!token.startsWith(".")) token = "." + token;
    if (seen.has(token)) continue;
    seen.add(token);
    out.push(token);
  }
  return out;
}

function parsePatterns(value) {
  return String(value)
    .split(/\n+/)
    .map((part) => part.trim())
    .filter((part) => part.length > 0);
}

function parseGoDuration(value) {
  const s = String(value).trim();
  if (!s) return null;
  const units = { ns: 1e-9, us: 1e-6, "µs": 1e-6, "μs": 1e-6, ms: 1e-3, s: 1, m: 60, h: 3600 };
  const re = /(\d+(?:\.\d+)?)(ns|us|µs|μs|ms|s|m|h)/g;
  let total = 0;
  let index = 0;
  let matched = false;
  let match;
  while ((match = re.exec(s)) !== null) {
    if (match.index !== index) return null;
    index = re.lastIndex;
    total += Number(match[1]) * units[match[2]];
    matched = true;
  }
  if (!matched || index !== s.length) return null;
  return total;
}

function parseDateBound(value, endOfDay) {
  const v = String(value || "").trim();
  if (!v) return { ok: true, empty: true, time: null };
  if (/^\d{4}-\d{2}-\d{2}$/.test(v)) {
    const [year, month, day] = v.split("-").map(Number);
    const date = new Date(Date.UTC(year, month - 1, day));
    if (
      date.getUTCFullYear() !== year ||
      date.getUTCMonth() !== month - 1 ||
      date.getUTCDate() !== day
    ) {
      return { ok: false };
    }
    let time = date.getTime();
    if (endOfDay) time += 24 * 60 * 60 * 1000 - 1;
    return { ok: true, empty: false, time };
  }
  if (/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/.test(v)) {
    const time = Date.parse(v);
    if (Number.isNaN(time)) return { ok: false };
    return { ok: true, empty: false, time };
  }
  return { ok: false };
}

function validTimezone(tz) {
  try {
    new Intl.DateTimeFormat("en-US", { timeZone: tz });
    return true;
  } catch {
    return false;
  }
}

function mapAuthFromView(sftp) {
  switch (sftp.auth_method) {
    case "agent":
    case "":
      return "ssh-agent";
    case "key":
      return "key";
    case "keychain":
      return "password_keychain";
    case "password_file":
      return "password_file";
    case "password":
      return "password";
    default:
      return "ssh-agent";
  }
}

function setText(node, value) {
  if (!node) return;
  node.textContent = String(value);
}

function quoteYAML(value) {
  return JSON.stringify(String(value ?? ""));
}

function toYAML(payload) {
  const lines = [];
  lines.push(`name: ${quoteYAML(payload.name)}`);
  lines.push("sftp:");
  lines.push(`  host: ${quoteYAML(payload.sftp.host)}`);
  lines.push(`  port: ${Number.isInteger(payload.sftp.port) ? payload.sftp.port : 0}`);
  lines.push(`  user: ${quoteYAML(payload.sftp.user)}`);
  // Emit all reference keys explicitly: an unchanged value is sent as-is and
  // a cleared value is sent as "" instead of being omitted and preserved.
  for (const key of ["key_path", "password_file", "password_keychain", "passphrase_file", "passphrase_keychain"]) {
    lines.push(`  ${key}: ${quoteYAML(payload.sftp[key] || "")}`);
  }
  lines.push(`  remote_path: ${quoteYAML(payload.sftp.remote_path)}`);
  lines.push(`local_path: ${quoteYAML(payload.local_path)}`);
  lines.push("sync:");
  const sync = payload.sync;
  lines.push(`  interval: ${quoteYAML(sync.interval)}`);
  lines.push(`  workers: ${Number.isInteger(sync.workers) ? sync.workers : 0}`);
  if (sync.extensions.length > 0) lines.push(`  extensions: ${JSON.stringify(sync.extensions)}`);
  if (sync.include.length > 0) lines.push(`  include: ${JSON.stringify(sync.include)}`);
  if (sync.exclude.length > 0) lines.push(`  exclude: ${JSON.stringify(sync.exclude)}`);
  lines.push(`  folder_structure: ${quoteYAML(sync.folder_structure)}`);
  lines.push(`  collision_policy: ${quoteYAML(sync.collision_policy)}`);
  lines.push(`  max_attempts: ${Number.isInteger(sync.max_attempts) ? sync.max_attempts : 0}`);
  lines.push(`  verify: ${quoteYAML(sync.verify)}`);
  lines.push(`  group_sidecars: ${sync.group_sidecars ? "true" : "false"}`);
  lines.push(`  max_bytes_per_sec: ${Number.isInteger(sync.max_bytes_per_sec) ? sync.max_bytes_per_sec : 0}`);
  if (sync.since) lines.push(`  since: ${quoteYAML(sync.since)}`);
  if (sync.until) lines.push(`  until: ${quoteYAML(sync.until)}`);
  if (sync.quiet_hours) {
    lines.push("  quiet_hours:");
    lines.push(`    start: ${quoteYAML(sync.quiet_hours.start)}`);
    lines.push(`    end: ${quoteYAML(sync.quiet_hours.end)}`);
    lines.push(`    timezone: ${quoteYAML(sync.quiet_hours.timezone || "UTC")}`);
  }
  return lines.join("\n") + "\n";
}

export function buildWizardView(params, ctx) {
  const mode = params.mode === "edit" ? "edit" : "add";
  const jobId = mode === "edit" ? params.jobId : null;

  const root = el("section", { className: "view wizard-view" });
  const card = el("section", { className: "wizard-card" });

  const warningsHost = el("div", { className: "wizard-warnings", attrs: { role: "status" } });
  warningsHost.hidden = true;

  const loadingSection = el("div", { className: "wizard-loading", attrs: { role: "status" } });
  loadingSection.hidden = mode !== "edit";
  const loadingText = el("p", { text: "Loading job config…" });
  const loadingError = el("p", { className: "inline-error", attrs: { role: "alert" } });
  loadingError.hidden = true;
  const loadingRetry = el("button", { className: "button", text: "Retry", attrs: { type: "button" } });
  loadingRetry.hidden = true;
  loadingSection.append(loadingText, loadingError, loadingRetry);

  const formWrap = el("div", { className: "wizard-form-wrap" });
  formWrap.hidden = mode === "edit";

  const stepper = el("ol", { className: "stepper", attrs: { "aria-label": "Wizard steps" } });
  const stepItems = STEP_TITLES.map((title, index) => {
    const item = el("li", { className: "stepper-item" }, [
      el("span", { className: "stepper-index", text: String(index + 1), attrs: { "aria-hidden": "true" } }),
      el("span", { className: "stepper-label", text: title }),
    ]);
    stepper.append(item);
    return item;
  });

  const fieldInputs = new Map();
  const fieldErrors = new Map();

  function buildField(options) {
    const id = options.id;
    const attrs = { id, name: id };
    if (options.attrs) Object.assign(attrs, options.attrs);
    let input;
    if (options.multiline) {
      input = el("textarea", { className: "input", attrs: { ...attrs, rows: String(options.rows || 3) } });
    } else if (options.options) {
      input = el("select", { className: "input", attrs }, optionNodes(options.options));
    } else {
      input = el("input", { className: "input", attrs });
    }
    if (options.value !== undefined) {
      if (options.type === "checkbox") input.checked = Boolean(options.value);
      else input.value = String(options.value);
    }
    const describedBy = [];
    if (options.helper) describedBy.push(`${id}-helper`);
    describedBy.push(`${id}-error`);
    input.setAttribute("aria-describedby", describedBy.join(" "));
    const label = el("label", { className: "field-label", text: options.label, attrs: { for: id } });
    const helper = options.helper
      ? el("p", { className: "field-helper", text: options.helper, attrs: { id: `${id}-helper` } })
      : null;
    const errorEl = el("span", { className: "field-error", attrs: { id: `${id}-error`, role: "alert" } });
    errorEl.hidden = true;
    fieldInputs.set(id, input);
    fieldErrors.set(id, errorEl);
    if (options.type === "checkbox") {
      const row = el("div", { className: `field checkbox-field${options.wide ? " field-wide" : ""}` }, [
        el("div", { className: "checkbox-line" }, [input, label]),
        helper,
        errorEl,
      ]);
      input.addEventListener("change", options.onChange || (() => {}));
      return row;
    }
    const wrapper = el("div", { className: `field${options.wide ? " field-wide" : ""}` }, [
      label,
      input,
      helper,
      errorEl,
    ]);
    if (options.onChange) input.addEventListener("change", options.onChange);
    if (options.onInput) input.addEventListener("input", options.onInput);
    return wrapper;
  }

  function setFieldError(id, message) {
    const input = fieldInputs.get(id);
    const errorEl = fieldErrors.get(id);
    if (!input || !errorEl) return;
    if (message) {
      const describedBy = input.getAttribute("aria-describedby") || "";
      if (!describedBy.split(/\s+/).includes(`${id}-error`)) {
        input.setAttribute("aria-describedby", `${describedBy} ${id}-error`.trim());
      }
      errorEl.textContent = message;
      errorEl.hidden = false;
      input.setAttribute("aria-invalid", "true");
    } else {
      errorEl.textContent = "";
      errorEl.hidden = true;
      input.removeAttribute("aria-invalid");
    }
  }

  function clearStepErrors(index) {
    const ids = index === 0 ? FIELD_IDS.step1 : index === 1 ? FIELD_IDS.step2 : [];
    for (const id of ids) setFieldError(id, "");
    summaries[index].replaceChildren();
    summaries[index].hidden = true;
  }

  function renderStepErrors(index, errors) {
    clearStepErrors(index);
    if (errors.length === 0) return;
    const list = el("ul", { className: "error-summary-list" });
    for (const item of errors) {
      setFieldError(item.field, item.message);
      const link = el("button", {
        className: "link-button",
        text: item.message,
        attrs: { type: "button" },
      });
      link.addEventListener("click", () => {
        const input = fieldInputs.get(item.field);
        if (input && typeof input.focus === "function") input.focus();
      });
      list.append(el("li", {}, [link]));
    }
    const summary = summaries[index];
    summary.replaceChildren(
      el("strong", { text: "Fix these fields before continuing" }),
      list,
    );
    summary.hidden = false;
  }

  function makeSummary() {
    const node = el("div", { className: "error-summary", attrs: { role: "alert" } });
    node.hidden = true;
    return node;
  }

  const summary0 = makeSummary();
  const summary1 = makeSummary();
  const summary2 = makeSummary();
  const summary3 = makeSummary();
  const summaries = [summary0, summary1, summary2, summary3];

  // Step 1: connection and authentication.
  const nameField = buildField({
    id: "wizard-name",
    label: "Job name (optional)",
    attrs: { type: "text", autocomplete: "off", placeholder: "Sony A7IV" },
    helper: "Shown on the dashboard. Defaults to the config filename or job id when empty.",
    value: "",
  });
  const hostField = buildField({
    id: "wizard-host",
    label: "SFTP host",
    attrs: { type: "text", autocomplete: "off", placeholder: "photos.example.com" },
    value: "",
  });
  const portField = buildField({
    id: "wizard-port",
    label: "Port",
    attrs: { type: "number", min: "1", max: "65535", step: "1", inputmode: "numeric" },
    value: "22",
  });
  const userField = buildField({
    id: "wizard-user",
    label: "User",
    attrs: { type: "text", autocomplete: "off", placeholder: "alice" },
    value: "",
  });
  const authField = buildField({
    id: "wizard-auth",
    label: "Authentication method",
    options: AUTH_OPTIONS.map((opt) => [opt.value, opt.label]),
    value: "ssh-agent",
    helper: "Plaintext passwords are not accepted in the Web UI. Use ssh-agent, a private key, a password file, or an OS keychain entry.",
    wide: true,
    onChange: () => updateAuthVisibility(),
  });

  const keyPathField = buildField({
    id: "wizard-key-path",
    label: "Private key path",
    attrs: { type: "text", autocomplete: "off", placeholder: "~/.ssh/id_ed25519" },
    helper: "Path to the private key file. ~ is expanded by the daemon.",
    value: "",
  });
  const passphraseFileField = buildField({
    id: "wizard-passphrase-file",
    label: "Passphrase file (optional)",
    attrs: { type: "text", autocomplete: "off", placeholder: "~/.ssh/id_ed25519.passphrase" },
    helper: "Reads the key passphrase from a local file. Leave blank if the key is unencrypted or uses a keychain entry.",
    value: "",
  });
  const passphraseKeychainField = buildField({
    id: "wizard-passphrase-keychain",
    label: "Passphrase keychain entry (optional)",
    attrs: { type: "text", autocomplete: "off", placeholder: "sftpsync/work" },
    helper: "Set only one of passphrase file or passphrase keychain.",
    value: "",
  });
  const keySection = el("div", { className: "auth-section" }, [
    el("div", { className: "form-grid" }, [keyPathField, passphraseFileField, passphraseKeychainField]),
  ]);
  keySection.hidden = true;

  const passwordFileField = buildField({
    id: "wizard-password-file",
    label: "Password file",
    attrs: { type: "text", autocomplete: "off", placeholder: "~/.config/sftpsync/password" },
    helper: "Path to a local file containing the SFTP password. Use chmod 600 on the file.",
    value: "",
  });
  const passwordFileSection = el("div", { className: "auth-section" }, [passwordFileField]);
  passwordFileSection.hidden = true;

  const passwordKeychainField = buildField({
    id: "wizard-password-keychain",
    label: "Password keychain entry",
    attrs: { type: "text", autocomplete: "off", placeholder: "sftpsync/sony-a7iv" },
    helper: "Reference such as sftpsync/<slug> stored in the OS keychain.",
    value: "",
  });
  const passwordKeychainSection = el("div", { className: "auth-section" }, [passwordKeychainField]);
  passwordKeychainSection.hidden = true;

  const remotePathField = buildField({
    id: "wizard-remote-path",
    label: "Remote path",
    attrs: { type: "text", autocomplete: "off", placeholder: "/photos" },
    helper: "Directory on the SFTP server to scan.",
    value: "",
  });
  const localPathField = buildField({
    id: "wizard-local-path",
    label: "Local destination path",
    attrs: { type: "text", autocomplete: "off", placeholder: "~/Pictures/sftp-sync" },
    helper: "~ is expanded by the daemon. Files are written to a temp file and renamed atomically.",
    value: "",
  });

  const legacyWarning = el("div", { className: "inline-warning", attrs: { role: "alert" } }, [
    el("strong", { text: "Plaintext password in existing config" }),
    el("p", {
      text: "This job currently uses a plaintext sftp.password value. The Web UI cannot resubmit it. Choose SSH agent, a private key, a password file, or a password keychain before saving.",
    }),
  ]);
  legacyWarning.hidden = true;

  const panel0 = el("fieldset", { className: "wizard-panel" }, [
    el("legend", { className: "wizard-legend", text: `Step 1 of 4 — ${STEP_TITLES[0]}`, attrs: { tabindex: "-1" } }),
    el("p", { className: "lede", text: "Where the files come from and how to authenticate. Credentials stay on this machine." }),
    legacyWarning,
    summary0,
    el("div", { className: "form-grid" }, [nameField, hostField, portField, userField]),
    authField,
    keySection,
    passwordFileSection,
    passwordKeychainSection,
    el("div", { className: "form-grid" }, [remotePathField, localPathField]),
  ]);

  // Step 2: rules and schedule.
  const extensionsInputId = "wizard-extensions";
  const extensionsField = buildField({
    id: extensionsInputId,
    label: "Extensions",
    attrs: { type: "text", autocomplete: "off", placeholder: ".jpg, .jpeg, .png" },
    helper: "Comma-separated extensions, lowercase with a leading dot. Empty means all files.",
    value: EXTENSION_PRESETS[0].extensions.join(", "),
    wide: true,
    onInput: () => syncPresetChips(),
    onChange: () => syncPresetChips(),
  });
  const presetChips = EXTENSION_PRESETS.map((preset) => {
    const button = el("button", {
      className: "chip",
      text: preset.label,
      attrs: { type: "button", "aria-pressed": "false" },
    });
    button.addEventListener("click", () => {
      const input = fieldInputs.get(extensionsInputId);
      if (!input) return;
      if (preset.id === "custom") {
        input.focus();
        return;
      }
      input.value = preset.extensions.join(", ");
      formVersion += 1;
      markDirty();
      invalidateTest();
      syncPresetChips();
    });
    return { preset, button };
  });
  const presetRow = el("div", {
    className: "preset-row",
    attrs: { role: "group", "aria-label": "Extension presets" },
  }, presetChips.map((entry) => entry.button));

  function syncPresetChips() {
    const input = fieldInputs.get(extensionsInputId);
    if (!input) return;
    const current = parseExtensions(input.value);
    let matchedId = "custom";
    for (const preset of EXTENSION_PRESETS) {
      if (preset.extensions === null) continue;
      if (sameList(current, preset.extensions)) {
        matchedId = preset.id;
        break;
      }
    }
    for (const entry of presetChips) {
      entry.button.setAttribute("aria-pressed", entry.preset.id === matchedId ? "true" : "false");
    }
  }

  syncPresetChips();

  function sameList(a, b) {
    if (a.length !== b.length) return false;
    for (let i = 0; i < a.length; i += 1) {
      if (a[i] !== b[i]) return false;
    }
    return true;
  }

  const folderStructureField = buildField({
    id: "wizard-folder-structure",
    label: "Folder structure",
    options: [
      ["none", "none — keep the remote layout"],
      ["year", "year — YYYY"],
      ["year_month", "year_month — YYYY/MM"],
      ["year_month_day", "year_month_day — YYYY/MM/DD"],
    ],
    value: "year_month",
    helper: "Uses EXIF capture date when available.",
  });
  const groupSidecarsField = buildField({
    id: "wizard-group-sidecars",
    type: "checkbox",
    label: "Keep sidecar files together",
    value: true,
    helper: "Groups RAW+JPEG, Live Photos, and sidecar stems in the same folder.",
  });
  const includeField = buildField({
    id: "wizard-include",
    label: "Include globs",
    multiline: true,
    rows: 3,
    attrs: { placeholder: "**/*.jpg\nraw/**" },
    helper: "One glob per line. Empty includes all paths. Exclude wins over include.",
    value: "",
  });
  const excludeField = buildField({
    id: "wizard-exclude",
    label: "Exclude globs",
    multiline: true,
    rows: 3,
    attrs: { placeholder: "**/private/**\n**/*.tmp" },
    helper: "One glob per line. Matched paths are skipped before download.",
    value: "",
  });
  const sinceField = buildField({
    id: "wizard-since",
    label: "Since (optional)",
    attrs: { type: "text", autocomplete: "off", placeholder: "2024-01-01 or 2024-01-01T00:00:00Z" },
    helper: "Only import files modified on or after this date.",
    value: "",
  });
  const untilField = buildField({
    id: "wizard-until",
    label: "Until (optional)",
    attrs: { type: "text", autocomplete: "off", placeholder: "2024-12-31 or 2024-12-31T23:59:59Z" },
    helper: "Only import files modified on or before this date.",
    value: "",
  });
  const collisionPolicyField = buildField({
    id: "wizard-collision-policy",
    label: "Collision policy",
    options: [
      ["rename", "rename — keep both files"],
      ["skip", "skip — keep the existing file"],
      ["error", "error — fail the download"],
    ],
    value: "rename",
    helper: "What to do when a destination file already exists.",
  });
  const verifyField = buildField({
    id: "wizard-verify",
    label: "Verification",
    options: [
      ["size", "size — mtime and size"],
      ["sha256", "sha256 — verify digest"],
    ],
    value: "size",
    helper: "sha256 reads the remote file again to verify and store its digest.",
  });
  const intervalField = buildField({
    id: "wizard-interval",
    label: "Poll interval",
    attrs: { type: "text", autocomplete: "off", placeholder: "60s" },
    helper: "Go duration such as 60s, 5m, or 1h. Must be greater than zero.",
    value: "60s",
  });
  const workersField = buildField({
    id: "wizard-workers",
    label: "Download workers",
    attrs: { type: "number", min: "1", step: "1", inputmode: "numeric" },
    helper: "Concurrent downloads for this job. Default is 4.",
    value: "4",
  });
  const maxAttemptsField = buildField({
    id: "wizard-max-attempts",
    label: "Max attempts",
    attrs: { type: "number", min: "1", max: "10", step: "1", inputmode: "numeric" },
    helper: "Per-file transfer attempts, including the first. 1 to 10; default 3.",
    value: "3",
  });
  const maxBytesHelper = el("p", { className: "field-helper", attrs: { id: "wizard-max-bytes-helper" } });
  const maxBytesField = buildField({
    id: "wizard-max-bytes",
    label: "Bandwidth limit (bytes per second)",
    attrs: { type: "number", min: "0", step: "1", inputmode: "numeric" },
    helper: "0 means unlimited.",
    value: "0",
    onInput: () => updateMaxBytesHelper(),
    onChange: () => updateMaxBytesHelper(),
  });
  // Keep the dynamic equivalent appended after the static helper.
  maxBytesField.append(maxBytesHelper);
  const maxBytesInput = fieldInputs.get("wizard-max-bytes");
  const maxBytesDescribedBy = maxBytesInput.getAttribute("aria-describedby") || "";
  maxBytesInput.setAttribute("aria-describedby", `${maxBytesDescribedBy} wizard-max-bytes-helper`.trim());

  const quietStartField = buildField({
    id: "wizard-quiet-start",
    label: "Quiet hours start",
    attrs: { type: "text", autocomplete: "off", placeholder: "22:00", inputmode: "numeric" },
    helper: "24-hour HH:MM. A window with start after end wraps past midnight.",
    value: "22:00",
  });
  const quietEndField = buildField({
    id: "wizard-quiet-end",
    label: "Quiet hours end",
    attrs: { type: "text", autocomplete: "off", placeholder: "07:00", inputmode: "numeric" },
    helper: "Must differ from the start time.",
    value: "07:00",
  });
  const quietTimezoneField = buildField({
    id: "wizard-quiet-timezone",
    label: "Quiet hours timezone",
    attrs: { type: "text", autocomplete: "off", placeholder: "UTC" },
    helper: "IANA name such as Europe/London. Defaults to UTC when empty.",
    value: "UTC",
  });
  const quietSection = el("div", { className: "quiet-section" }, [
    el("div", { className: "form-grid" }, [quietStartField, quietEndField, quietTimezoneField]),
  ]);
  quietSection.hidden = true;
  const quietEnabledField = buildField({
    id: "wizard-quiet-enabled",
    type: "checkbox",
    label: "Enable quiet hours",
    value: false,
    helper: "During quiet hours every scan and download start is deferred (including Sync Now) and the job reports paused_by_schedule. Manual Pause is independent.",
    wide: true,
    onChange: () => {
      const enabled = fieldInputs.get("wizard-quiet-enabled").checked;
      quietSection.hidden = !enabled;
    },
  });
  const quietEnabledInput = fieldInputs.get("wizard-quiet-enabled");

  const panel1 = el("fieldset", { className: "wizard-panel" }, [
    el("legend", { className: "wizard-legend", text: `Step 2 of 4 — ${STEP_TITLES[1]}`, attrs: { tabindex: "-1" } }),
    el("p", { className: "lede", text: "Filter what is downloaded and decide how files are organised and scheduled." }),
    summary1,
    extensionsField,
    presetRow,
    el("div", { className: "form-grid" }, [
      folderStructureField,
      groupSidecarsField,
      includeField,
      excludeField,
      sinceField,
      untilField,
      collisionPolicyField,
      verifyField,
      intervalField,
      workersField,
      maxAttemptsField,
      maxBytesField,
      quietEnabledField,
    ]),
    quietSection,
  ]);

  // Step 3: connection test and dry-run preview.
  const testStatus = el("p", { className: "test-status", attrs: { "aria-live": "polite" } });
  const runTestBtn = el("button", {
    className: "button button-primary",
    text: "Run test",
    attrs: { type: "button" },
  });
  const resultHost = el("div", { className: "test-result" });
  const panel2 = el("fieldset", { className: "wizard-panel" }, [
    el("legend", { className: "wizard-legend", text: `Step 3 of 4 — ${STEP_TITLES[2]}`, attrs: { tabindex: "-1" } }),
    el("p", {
      className: "lede",
      text: "Connect to the SFTP server, count what matches your rules, and check the destination. No files are written to the destination.",
    }),
    summary2,
    el("div", { className: "test-actions" }, [runTestBtn]),
    testStatus,
    resultHost,
  ]);

  // Step 4: review and save.
  const reviewHost = el("div", { className: "review" });
  const saveAnywayWrap = el("div", { className: "field checkbox-field field-wide" });
  saveAnywayWrap.hidden = true;
  const saveAnywayInput = el("input", {
    className: "input",
    attrs: { id: "wizard-save-anyway", type: "checkbox" },
  });
  const saveAnywayLabel = el("label", {
    className: "field-label",
    text: "Save without a current successful connection test",
    attrs: { for: "wizard-save-anyway" },
  });
  saveAnywayWrap.append(el("div", { className: "checkbox-line" }, [saveAnywayInput, saveAnywayLabel]));
  saveAnywayInput.addEventListener("change", () => updateFooter());
  const saveErrorHost = el("div", { className: "inline-error", attrs: { role: "alert" } });
  saveErrorHost.hidden = true;
  const overwriteBtn = el("button", {
    className: "button",
    text: "Overwrite existing config",
    attrs: { type: "button" },
  });
  overwriteBtn.hidden = true;
  const fallbackHost = el("div", { className: "save-fallback", attrs: { role: "alert" } });
  fallbackHost.hidden = true;
  const panel3 = el("fieldset", { className: "wizard-panel" }, [
    el("legend", { className: "wizard-legend", text: `Step 4 of 4 — ${STEP_TITLES[3]}`, attrs: { tabindex: "-1" } }),
    el("p", {
      className: "lede",
      text: mode === "edit"
        ? "Review the changes. Saving replaces the config and reloads the job in place, keeping its id, history, and paused state."
        : "Review the job and save the config. Saved references stay as paths or keychain names; no secret values are shown here.",
    }),
    summary3,
    reviewHost,
    saveAnywayWrap,
    saveErrorHost,
    overwriteBtn,
    fallbackHost,
  ]);

  const panels = [panel0, panel1, panel2, panel3];
  panels.forEach((panel, index) => {
    panel.hidden = index !== 0;
  });

  const cancelBtn = el("button", { className: "button", text: "Cancel", attrs: { type: "button" } });
  const backBtn = el("button", { className: "button", text: "Back", attrs: { type: "button" } });
  const nextBtn = el("button", { className: "button button-primary", text: "Next", attrs: { type: "button" } });
  const saveBtn = el("button", {
    className: "button button-primary",
    text: mode === "edit" ? "Save changes" : "Save and add job",
    attrs: { type: "button" },
  });
  const footer = el("div", { className: "wizard-actions" }, [cancelBtn, backBtn, nextBtn, saveBtn]);

  formWrap.append(stepper, ...panels, footer);
  card.append(warningsHost, loadingSection, formWrap);
  root.append(card);

  let currentStep = 0;
  let dirty = false;
  let saving = false;
  let formVersion = 0;
  let destroyed = false;
  let legacyPassword = false;
  let testResult = null;
  let testDone = false;
  let testRunning = false;
  let testStale = false;
  let savedConfigPath = null;

  function updateAuthVisibility() {
    const auth = fieldInputs.get("wizard-auth").value;
    keySection.hidden = auth !== "key";
    passwordFileSection.hidden = auth !== "password_file";
    passwordKeychainSection.hidden = auth !== "password_keychain";
    legacyWarning.hidden = !legacyPassword || auth !== "password";
  }

  function updateMaxBytesHelper() {
    const value = intValue(maxBytesInput);
    if (!Number.isInteger(value) || value < 0) {
      setText(maxBytesHelper, "Enter 0 or a positive whole number of bytes per second.");
    } else if (value === 0) {
      setText(maxBytesHelper, "Unlimited — no bandwidth cap.");
    } else {
      setText(maxBytesHelper, `≈ ${formatBytes(value)}/s (${value} bytes per second).`);
    }
  }

  function readForm() {
    const value = (id) => fieldInputs.get(id).value.trim();
    const auth = fieldInputs.get("wizard-auth").value;
    const sftp = {
      host: value("wizard-host"),
      port: intValue(fieldInputs.get("wizard-port")),
      user: value("wizard-user"),
      remote_path: value("wizard-remote-path"),
      key_path: "",
      password_file: "",
      password_keychain: "",
      passphrase_file: "",
      passphrase_keychain: "",
    };
    if (auth === "key") {
      sftp.key_path = value("wizard-key-path");
      sftp.passphrase_file = value("wizard-passphrase-file");
      sftp.passphrase_keychain = value("wizard-passphrase-keychain");
    } else if (auth === "password_file") {
      sftp.password_file = value("wizard-password-file");
    } else if (auth === "password_keychain") {
      sftp.password_keychain = value("wizard-password-keychain");
    }
    const quietEnabled = fieldInputs.get("wizard-quiet-enabled").checked;
    return {
      name: value("wizard-name"),
      sftp,
      local_path: value("wizard-local-path"),
      sync: {
        interval: value("wizard-interval"),
        workers: intValue(fieldInputs.get("wizard-workers")),
        extensions: parseExtensions(fieldInputs.get("wizard-extensions").value),
        include: parsePatterns(fieldInputs.get("wizard-include").value),
        exclude: parsePatterns(fieldInputs.get("wizard-exclude").value),
        folder_structure: fieldInputs.get("wizard-folder-structure").value,
        collision_policy: fieldInputs.get("wizard-collision-policy").value,
        max_attempts: intValue(fieldInputs.get("wizard-max-attempts")),
        verify: fieldInputs.get("wizard-verify").value,
        group_sidecars: fieldInputs.get("wizard-group-sidecars").checked,
        max_bytes_per_sec: intValue(fieldInputs.get("wizard-max-bytes")),
        since: value("wizard-since"),
        until: value("wizard-until"),
        quiet_hours: quietEnabled
          ? {
              start: value("wizard-quiet-start"),
              end: value("wizard-quiet-end"),
              timezone: value("wizard-quiet-timezone") || "UTC",
            }
          : null,
      },
    };
  }

  function validateStepOne() {
    const errors = [];
    if (!fieldInputs.get("wizard-host").value.trim()) {
      errors.push({ field: "wizard-host", message: "SFTP host is required." });
    }
    const port = intValue(fieldInputs.get("wizard-port"));
    if (!Number.isInteger(port) || port < 1 || port > 65535) {
      errors.push({ field: "wizard-port", message: "Port must be a number between 1 and 65535." });
    }
    if (!fieldInputs.get("wizard-user").value.trim()) {
      errors.push({ field: "wizard-user", message: "SFTP user is required." });
    }
    const auth = fieldInputs.get("wizard-auth").value;
    if (!["ssh-agent", "key", "password_file", "password_keychain"].includes(auth)) {
      errors.push({
        field: "wizard-auth",
        message: "Choose a supported authentication method. Plaintext passwords are not accepted.",
      });
    } else if (auth === "key") {
      if (!fieldInputs.get("wizard-key-path").value.trim()) {
        errors.push({ field: "wizard-key-path", message: "Private key path is required for key authentication." });
      }
      if (
        fieldInputs.get("wizard-passphrase-file").value.trim() &&
        fieldInputs.get("wizard-passphrase-keychain").value.trim()
      ) {
        errors.push({
          field: "wizard-passphrase-keychain",
          message: "Set only one of passphrase file or passphrase keychain.",
        });
      }
    } else if (auth === "password_file") {
      if (!fieldInputs.get("wizard-password-file").value.trim()) {
        errors.push({ field: "wizard-password-file", message: "Password file path is required." });
      }
    } else if (auth === "password_keychain") {
      if (!fieldInputs.get("wizard-password-keychain").value.trim()) {
        errors.push({ field: "wizard-password-keychain", message: "Keychain entry is required." });
      }
    }
    if (!fieldInputs.get("wizard-remote-path").value.trim()) {
      errors.push({ field: "wizard-remote-path", message: "Remote path is required." });
    }
    if (!fieldInputs.get("wizard-local-path").value.trim()) {
      errors.push({ field: "wizard-local-path", message: "Local destination path is required." });
    }
    return errors;
  }

  function validateStepTwo() {
    const errors = [];
    if (!["none", "year", "year_month", "year_month_day"].includes(fieldInputs.get("wizard-folder-structure").value)) {
      errors.push({ field: "wizard-folder-structure", message: "Choose a folder structure." });
    }
    if (!["rename", "skip", "error"].includes(fieldInputs.get("wizard-collision-policy").value)) {
      errors.push({ field: "wizard-collision-policy", message: "Choose a collision policy." });
    }
    if (!["size", "sha256"].includes(fieldInputs.get("wizard-verify").value)) {
      errors.push({ field: "wizard-verify", message: "Choose a verification method." });
    }
    const interval = parseGoDuration(fieldInputs.get("wizard-interval").value);
    if (interval === null || interval <= 0) {
      errors.push({ field: "wizard-interval", message: "Poll interval must be a positive duration such as 60s or 5m." });
    }
    const workers = intValue(fieldInputs.get("wizard-workers"));
    if (!Number.isInteger(workers) || workers < 1) {
      errors.push({ field: "wizard-workers", message: "Workers must be a whole number of at least 1." });
    }
    const attempts = intValue(fieldInputs.get("wizard-max-attempts"));
    if (!Number.isInteger(attempts) || attempts < 1 || attempts > 10) {
      errors.push({ field: "wizard-max-attempts", message: "Max attempts must be between 1 and 10." });
    }
    const maxBytes = intValue(fieldInputs.get("wizard-max-bytes"));
    if (!Number.isInteger(maxBytes) || maxBytes < 0) {
      errors.push({ field: "wizard-max-bytes", message: "Bandwidth limit must be 0 or a positive whole number." });
    }
    const since = parseDateBound(fieldInputs.get("wizard-since").value, false);
    if (!since.ok) {
      errors.push({ field: "wizard-since", message: "Since must be YYYY-MM-DD or RFC3339." });
    }
    const until = parseDateBound(fieldInputs.get("wizard-until").value, true);
    if (!until.ok) {
      errors.push({ field: "wizard-until", message: "Until must be YYYY-MM-DD or RFC3339." });
    }
    if (since.ok && until.ok && !since.empty && !until.empty && since.time > until.time) {
      errors.push({ field: "wizard-until", message: "Until must be on or after Since." });
    }
    if (fieldInputs.get("wizard-quiet-enabled").checked) {
      const start = fieldInputs.get("wizard-quiet-start").value.trim();
      const end = fieldInputs.get("wizard-quiet-end").value.trim();
      const tz = fieldInputs.get("wizard-quiet-timezone").value.trim() || "UTC";
      const clock = /^([01]\d|2[0-3]):[0-5]\d$/;
      if (!clock.test(start)) {
        errors.push({ field: "wizard-quiet-start", message: "Quiet hours start must be HH:MM (24-hour)." });
      }
      if (!clock.test(end)) {
        errors.push({ field: "wizard-quiet-end", message: "Quiet hours end must be HH:MM (24-hour)." });
      }
      if (clock.test(start) && clock.test(end) && start === end) {
        errors.push({ field: "wizard-quiet-end", message: "Quiet hours start and end must differ." });
      }
      if (!validTimezone(tz)) {
        errors.push({ field: "wizard-quiet-timezone", message: "Timezone must be a valid IANA name such as UTC or Europe/London." });
      }
    }
    return errors;
  }

  function validateAllAndShow() {
    const step1 = validateStepOne();
    if (step1.length > 0) {
      renderStepErrors(0, step1);
      goStep(0);
      return false;
    }
    clearStepErrors(0);
    const step2 = validateStepTwo();
    if (step2.length > 0) {
      renderStepErrors(1, step2);
      goStep(1);
      return false;
    }
    clearStepErrors(1);
    return true;
  }

  function goStep(index) {
    currentStep = index;
    panels.forEach((panel, i) => {
      panel.hidden = i !== index;
    });
    stepItems.forEach((item, i) => {
      item.dataset.state = i === index ? "current" : i < index ? "complete" : "upcoming";
      if (i === index) item.setAttribute("aria-current", "step");
      else item.removeAttribute("aria-current");
    });
    if (index === 3) renderReview();
    updateFooter();
    const legend = panels[index].querySelector(".wizard-legend");
    if (legend && typeof legend.focus === "function") legend.focus({ preventScroll: true });
    if (index === 2 && !testRunning && (!testResult || testStale)) {
      runTest();
    }
  }

  function needsSaveConfirmation() {
    if (!testResult || testStale) return true;
    return !testResult.ok || !testResult.connected || Boolean(testResult.error);
  }

  function updateFooter() {
    backBtn.hidden = currentStep === 0;
    nextBtn.hidden = currentStep === 3;
    nextBtn.disabled = saving || (currentStep === 2 && testRunning);
    nextBtn.textContent = currentStep === 2 ? "Review & save" : "Next";
    saveBtn.hidden = currentStep !== 3;
    const confirmOk = !needsSaveConfirmation() || saveAnywayInput.checked;
    saveBtn.disabled = saving || !confirmOk;
    cancelBtn.disabled = saving;
    backBtn.disabled = saving;
    if (saving) card.setAttribute("aria-busy", "true");
    else card.removeAttribute("aria-busy");
  }

  function attemptNext() {
    if (currentStep === 0) {
      const errors = validateStepOne();
      renderStepErrors(0, errors);
      if (errors.length > 0) return;
      goStep(1);
      return;
    }
    if (currentStep === 1) {
      if (!validateAllAndShow()) return;
      goStep(2);
      return;
    }
    if (currentStep === 2) {
      if (!validateAllAndShow()) return;
      goStep(3);
    }
  }

  function markDirty() {
    if (!dirty) dirty = true;
  }

  function invalidateTest() {
    if (testDone && !testStale) testStale = true;
  }

  function onFormInput() {
    formVersion += 1;
    markDirty();
    invalidateTest();
    if (currentStep === 3) renderReview();
    updateFooter();
  }

  formWrap.addEventListener("input", onFormInput);
  formWrap.addEventListener("change", onFormInput);

  function testResultSummary(result) {
    const excluded =
      result.excluded_files !== undefined && result.excluded_files !== null
        ? Number(result.excluded_files)
        : Math.max(0, Number(result.remote_files || 0) - Number(result.eligible_files || 0));
    return [
      ["Connected", result.connected ? "Yes" : "No"],
      ["Remote files", String(Number(result.remote_files || 0))],
      ["Eligible files", String(Number(result.eligible_files || 0))],
      ["Excluded files", String(Number.isFinite(excluded) ? excluded : 0)],
      ["Eligible bytes", formatBytes(result.eligible_bytes || 0)],
      ["Destination writable", result.destination_writable ? "Yes" : "No"],
      ["Free space", result.free_space_known ? formatBytes(result.free_bytes || 0) : "Unknown"],
      ["Space sufficient", result.free_space_known ? (result.free_space_sufficient ? "Yes" : "No") : "Unknown"],
    ];
  }

  function renderTestResult() {
    resultHost.replaceChildren();
    if (!testResult) return;
    const result = testResult;
    const ok = Boolean(result.ok && result.connected && !result.error);
    if (result.error) {
      resultHost.append(el("div", { className: "inline-error", attrs: { role: "alert" } }, [
        el("strong", { text: "Connection test failed" }),
        el("p", { text: result.error }),
      ]));
    } else if (!ok) {
      resultHost.append(el("div", { className: "inline-warning", attrs: { role: "alert" } }, [
        el("p", { text: "The connection test did not succeed. Check the warnings and values above." }),
      ]));
    }
    const stats = el("div", { className: "preview-grid" });
    for (const [label, value] of testResultSummary(result)) {
      stats.append(el("div", { className: "preview-stat" }, [
        el("span", { className: "preview-stat-label", text: label }),
        el("span", { className: "preview-stat-value", text: value }),
      ]));
    }
    resultHost.append(stats);
    if (result.destination_path) {
      resultHost.append(el("p", { className: "preview-path" }, [
        el("span", { className: "field-label", text: "Destination: " }),
        el("span", { className: "path", text: result.destination_path }),
      ]));
    }
    const warnings = Array.isArray(result.warnings) ? result.warnings : [];
    if (warnings.length > 0) {
      resultHost.append(el("div", { className: "preview-warnings" }, [
        el("h3", { text: "Warnings" }),
        el("ul", {}, warnings.map((warning) => el("li", { text: warning }))),
      ]));
    }
    const sample = Array.isArray(result.sample) ? result.sample : [];
    if (sample.length > 0) {
      const tbody = el("tbody");
      for (const file of sample) {
        tbody.append(el("tr", {}, [
          el("td", { attrs: { "data-label": "Path" } }, [el("span", { className: "path", text: file.path || "—" })]),
          el("td", { attrs: { "data-label": "Size" } }, [el("span", { text: formatBytes(file.size || 0) })]),
        ]));
      }
      const table = el("table", { className: "preview-table" }, [
        el("caption", { text: "Sample eligible files (up to 10)" }),
        el("thead", {}, [
          el("tr", {}, [
            el("th", { text: "Path", attrs: { scope: "col" } }),
            el("th", { text: "Size", attrs: { scope: "col" } }),
          ]),
        ]),
        tbody,
      ]);
      resultHost.append(el("div", { className: "table-wrap" }, [table]));
    } else if (ok) {
      resultHost.append(el("p", { className: "lede", text: "No eligible files matched the current rules." }));
    }
  }

  async function runTest() {
    if (testRunning) return;
    if (!validateAllAndShow()) return;
    const payload = readForm();
    const startedVersion = formVersion;
    testRunning = true;
    testDone = false;
    runTestBtn.disabled = true;
    runTestBtn.textContent = "Testing…";
    setText(testStatus, "Testing the connection and scanning the remote path…");
    resultHost.setAttribute("aria-busy", "true");
    updateFooter();
    let result;
    try {
      const response = await ctx.apiFetch("POST", "/api/test", payload);
      const text = await response.text();
      let data = null;
      try {
        data = JSON.parse(text);
      } catch {
        data = null;
      }
      if (data && typeof data === "object") {
        result = data;
      } else {
        result = {
          ok: false,
          valid: false,
          connected: false,
          error: text.trim() || `Connection test failed (${response.status})`,
        };
      }
      if (!response.ok && result.ok !== false) result.ok = false;
    } catch {
      result = {
        ok: false,
        valid: false,
        connected: false,
        error: "Could not reach the Web UI server. Check that sftpsyncd and the Web UI are running, then retry.",
      };
    }
    if (destroyed) return;
    testRunning = false;
    testDone = true;
    testResult = result;
    testStale = formVersion !== startedVersion;
    runTestBtn.disabled = false;
    runTestBtn.textContent = "Run test again";
    resultHost.removeAttribute("aria-busy");
    setText(
      testStatus,
      result && result.ok && result.connected
        ? "Test complete."
        : "Test finished with errors. Review the details below or fix the settings and run the test again.",
    );
    renderTestResult();
    if (currentStep === 3) renderReview();
    updateFooter();
  }

  runTestBtn.addEventListener("click", () => runTest());

  function definitionList(rows) {
    const dl = el("dl", { className: "review-list" });
    for (const [label, value] of rows) {
      dl.append(el("dt", { text: label }), el("dd", { text: value }));
    }
    return dl;
  }

  function renderReview() {
    const payload = readForm();
    reviewHost.replaceChildren();
    const auth = fieldInputs.get("wizard-auth").value;
    const connectionRows = [
      ["Job name", payload.name || "(uses config filename or job id)"],
      ["Host", payload.sftp.host || "—"],
      ["Port", Number.isInteger(payload.sftp.port) ? String(payload.sftp.port) : "—"],
      ["User", payload.sftp.user || "—"],
      ["Authentication", AUTH_LABELS[auth] || auth || "—"],
    ];
    if (auth === "key") {
      connectionRows.push(["Private key", payload.sftp.key_path || "—"]);
      if (payload.sftp.passphrase_file) connectionRows.push(["Passphrase file", payload.sftp.passphrase_file]);
      if (payload.sftp.passphrase_keychain) connectionRows.push(["Passphrase keychain", payload.sftp.passphrase_keychain]);
    } else if (auth === "password_file") {
      connectionRows.push(["Password file", payload.sftp.password_file || "—"]);
    } else if (auth === "password_keychain") {
      connectionRows.push(["Password keychain", payload.sftp.password_keychain || "—"]);
    }
    connectionRows.push(["Remote path", payload.sftp.remote_path || "—"]);
    connectionRows.push(["Local destination", payload.local_path || "—"]);

    const sync = payload.sync;
    const quiet = sync.quiet_hours
      ? `${sync.quiet_hours.start}–${sync.quiet_hours.end} (${sync.quiet_hours.timezone || "UTC"})`
      : "Disabled";
    const limit =
      Number.isInteger(sync.max_bytes_per_sec) && sync.max_bytes_per_sec > 0
        ? `${formatBytes(sync.max_bytes_per_sec)}/s`
        : "Unlimited";
    const rulesRows = [
      ["Extensions", sync.extensions.length > 0 ? sync.extensions.join(", ") : "All files"],
      ["Folder structure", sync.folder_structure || "—"],
      ["Group sidecars", sync.group_sidecars ? "Yes" : "No"],
      ["Include globs", sync.include.length > 0 ? sync.include.join(", ") : "None"],
      ["Exclude globs", sync.exclude.length > 0 ? sync.exclude.join(", ") : "None"],
      ["Since", sync.since || "Any date"],
      ["Until", sync.until || "Any date"],
      ["Collision policy", sync.collision_policy || "—"],
      ["Verification", sync.verify || "—"],
      ["Poll interval", sync.interval || "—"],
      ["Download workers", Number.isInteger(sync.workers) ? String(sync.workers) : "—"],
      ["Max attempts", Number.isInteger(sync.max_attempts) ? String(sync.max_attempts) : "—"],
      ["Bandwidth limit", limit],
      ["Quiet hours", quiet],
    ];

    reviewHost.append(
      el("section", { className: "review-section" }, [
        el("h3", { text: "Connection" }),
        definitionList(connectionRows),
      ]),
      el("section", { className: "review-section" }, [
        el("h3", { text: "Rules & schedule" }),
        definitionList(rulesRows),
      ]),
    );

    const testSection = el("section", { className: "review-section" }, [el("h3", { text: "Connection test" })]);
    if (!testResult) {
      testSection.append(el("p", { className: "lede", text: "No connection test has been run for these settings." }));
    } else {
      if (testStale) {
        testSection.append(el("div", { className: "inline-warning", attrs: { role: "status" } }, [
          el("p", { text: "The settings changed after the last test. Run the test again for an up-to-date preview." }),
        ]));
      }
      if (testResult.error) {
        testSection.append(el("div", { className: "inline-error", attrs: { role: "alert" } }, [
          el("p", { text: testResult.error }),
        ]));
      }
      testSection.append(definitionList(testResultSummary(testResult)));
      const warnings = Array.isArray(testResult.warnings) ? testResult.warnings : [];
      if (warnings.length > 0) {
        testSection.append(el("ul", { className: "review-warnings" }, warnings.map((w) => el("li", { text: w }))));
      }
    }
    reviewHost.append(testSection);

    const needConfirm = needsSaveConfirmation();
    saveAnywayWrap.hidden = !needConfirm;
    if (!needConfirm) saveAnywayInput.checked = false;
    updateFooter();
  }

  function clearSaveError() {
    saveErrorHost.hidden = true;
    setText(saveErrorHost, "");
    overwriteBtn.hidden = true;
  }

  function showSaveError(message) {
    setText(saveErrorHost, message);
    saveErrorHost.hidden = false;
  }

  function showFallback(configPath, message) {
    savedConfigPath = configPath;
    fallbackHost.replaceChildren();
    fallbackHost.hidden = false;
    fallbackHost.append(
      el("p", { text: message }),
      el("p", {}, [
        el("span", { text: "Add it later from a terminal: " }),
        el("code", { text: `sftpsync add ${configPath}` }),
      ]),
    );
    const retry = el("button", { className: "button", text: "Retry adding job", attrs: { type: "button" } });
    retry.addEventListener("click", () => retryAddJob(configPath));
    fallbackHost.append(retry);
  }

  function setBusy(value) {
    saving = value;
    runTestBtn.disabled = value || testRunning;
    updateFooter();
  }

  async function retryAddJob(configPath) {
    if (saving) return;
    setBusy(true);
    try {
      const response = await ctx.apiFetch("POST", "/api/jobs", { config_path: configPath });
      if (!response.ok) {
        const text = (await response.text()).trim() || `Add job failed (${response.status})`;
        showFallback(configPath, `The config is saved, but the daemon could not add it: ${text}`);
        return;
      }
      const job = await response.json();
      fallbackHost.hidden = true;
      if (job && job.id) {
        ctx.mergeJob(job);
        dirty = false;
        ctx.navigate(`/jobs/${encodeURIComponent(job.id)}`);
      } else {
        dirty = false;
        ctx.navigate("/");
      }
    } catch {
      showFallback(configPath, "The config is saved, but the daemon could not be reached.");
    } finally {
      setBusy(false);
      updateFooter();
    }
  }

  async function saveAdd(overwrite) {
    clearSaveError();
    fallbackHost.hidden = true;
    if (needsSaveConfirmation() && !saveAnywayInput.checked) {
      showSaveError("Confirm you want to save without a current successful connection test.");
      return;
    }
    const payload = readForm();
    if (overwrite) payload.overwrite = true;
    setBusy(true);
    let configPath = null;
    try {
      const response = await ctx.apiFetch("POST", "/api/configs", payload);
      if (!response.ok) {
        const text = (await response.text()).trim() || `Save failed (${response.status})`;
        if (response.status === 409) {
          showSaveError(text);
          overwriteBtn.hidden = false;
        } else {
          showSaveError(`Save failed: ${text}`);
        }
        return;
      }
      const created = await response.json();
      configPath = created.config_path;
      savedConfigPath = configPath;
    } catch {
      showSaveError("Save failed: cannot reach the Web UI server.");
      return;
    } finally {
      setBusy(false);
    }
    if (!configPath) return;
    setBusy(true);
    try {
      const response = await ctx.apiFetch("POST", "/api/jobs", { config_path: configPath });
      if (!response.ok) {
        const text = (await response.text()).trim() || `Add job failed (${response.status})`;
        showFallback(configPath, `The config was saved, but the daemon could not add it: ${text}`);
        return;
      }
      const job = await response.json();
      if (job && job.id) {
        ctx.mergeJob(job);
        dirty = false;
        ctx.navigate(`/jobs/${encodeURIComponent(job.id)}`);
      } else {
        dirty = false;
        ctx.navigate("/");
      }
    } catch {
      showFallback(configPath, "The config was saved, but the daemon could not be reached.");
    } finally {
      setBusy(false);
      updateFooter();
    }
  }

  async function saveEdit() {
    clearSaveError();
    fallbackHost.hidden = true;
    if (needsSaveConfirmation() && !saveAnywayInput.checked) {
      showSaveError("Confirm you want to save without a current successful connection test.");
      return;
    }
    if (!jobId) {
      showSaveError("Missing job id for this edit.");
      return;
    }
    const yaml = toYAML(readForm());
    setBusy(true);
    try {
      const response = await ctx.apiFetch("PUT", `/api/jobs/${encodeURIComponent(jobId)}/config`, yaml, {
        raw: true,
        contentType: "application/x-yaml",
      });
      if (!response.ok) {
        const text = (await response.text()).trim() || `Save failed (${response.status})`;
        if (response.status === 404) {
          showSaveError(`Job no longer exists: ${text}`);
        } else {
          showSaveError(`Save failed: ${text}. The existing config and running job are untouched.`);
        }
        return;
      }
      let job = null;
      const text = await response.text();
      if (text.trim()) {
        try {
          job = JSON.parse(text);
        } catch {
          job = null;
        }
      }
      ctx.invalidateConfig(jobId);
      if (job && job.id) ctx.mergeJob(job);
      dirty = false;
      ctx.navigate(`/jobs/${encodeURIComponent(jobId)}`);
    } catch {
      showSaveError("Save failed: cannot reach the Web UI server. The existing job is untouched.");
    } finally {
      setBusy(false);
      updateFooter();
    }
  }

  overwriteBtn.addEventListener("click", () => saveAdd(true));

  nextBtn.addEventListener("click", attemptNext);
  backBtn.addEventListener("click", () => {
    if (currentStep > 0) goStep(currentStep - 1);
  });
  saveBtn.addEventListener("click", () => {
    if (saving) return;
    if (!validateAllAndShow()) return;
    if (mode === "edit") saveEdit();
    else saveAdd(false);
  });
  cancelBtn.addEventListener("click", () => {
    if (saving) return;
    if (dirty && !window.confirm("Discard unsaved changes?")) return;
    dirty = false;
    if (mode === "edit" && jobId) ctx.navigate(`/jobs/${encodeURIComponent(jobId)}`);
    else ctx.navigate("/");
  });

  function beforeUnload(event) {
    if (!dirty || saving) return undefined;
    event.preventDefault();
    event.returnValue = "";
    return "";
  }
  window.addEventListener("beforeunload", beforeUnload);

  function onDocumentClick(event) {
    if (!dirty || saving) return;
    const target = event.target;
    if (!target || typeof target.closest !== "function") return;
    const link = target.closest('a[href^="#/"]');
    if (!link) return;
    const href = link.getAttribute("href") || "";
    const current = location.hash || "#/";
    if (href === current) return;
    if (!window.confirm("Leave this wizard and discard unsaved changes?")) {
      event.preventDefault();
      event.stopPropagation();
      return;
    }
    dirty = false;
  }
  document.addEventListener("click", onDocumentClick, true);

  function populateFromView(view) {
    const sftp = view.sftp || {};
    const sync = view.sync || {};
    fieldInputs.get("wizard-name").value = view.name || "";
    fieldInputs.get("wizard-host").value = sftp.host || "";
    fieldInputs.get("wizard-port").value = String(sftp.port || 22);
    fieldInputs.get("wizard-user").value = sftp.user || "";
    fieldInputs.get("wizard-key-path").value = sftp.key_path || "";
    fieldInputs.get("wizard-passphrase-file").value = sftp.passphrase_file || "";
    fieldInputs.get("wizard-passphrase-keychain").value = sftp.passphrase_keychain || "";
    fieldInputs.get("wizard-password-file").value = sftp.password_file || "";
    fieldInputs.get("wizard-password-keychain").value = sftp.password_keychain || "";
    fieldInputs.get("wizard-remote-path").value = sftp.remote_path || "";
    fieldInputs.get("wizard-local-path").value = view.local_path || "";

    legacyPassword = Boolean(view.has_plaintext_password) || sftp.auth_method === "password";
    const authSelect = fieldInputs.get("wizard-auth");
    const mappedAuth = mapAuthFromView(sftp);
    if (mappedAuth === "password") {
      if (!authSelect.querySelector('option[value="password"]')) {
        const legacyOption = el("option", {
          text: "Plaintext password (unsupported — choose a method)",
          attrs: { value: "password", disabled: true },
        });
        authSelect.append(legacyOption);
      }
      authSelect.value = "password";
    } else {
      authSelect.value = mappedAuth;
    }
    legacyWarning.hidden = !legacyPassword || authSelect.value !== "password";
    updateAuthVisibility();

    fieldInputs.get("wizard-extensions").value = Array.isArray(sync.extensions)
      ? sync.extensions.join(", ")
      : "";
    syncPresetChips();
    fieldInputs.get("wizard-folder-structure").value = sync.folder_structure || "year_month";
    fieldInputs.get("wizard-group-sidecars").checked = sync.group_sidecars !== false;
    fieldInputs.get("wizard-include").value = Array.isArray(sync.include)
      ? sync.include.join("\n")
      : "";
    fieldInputs.get("wizard-exclude").value = Array.isArray(sync.exclude)
      ? sync.exclude.join("\n")
      : "";
    fieldInputs.get("wizard-since").value = sync.since || "";
    fieldInputs.get("wizard-until").value = sync.until || "";
    fieldInputs.get("wizard-collision-policy").value = sync.collision_policy || "rename";
    fieldInputs.get("wizard-verify").value = sync.verify || "size";
    fieldInputs.get("wizard-interval").value = sync.interval || "60s";
    fieldInputs.get("wizard-workers").value = String(sync.workers || 4);
    fieldInputs.get("wizard-max-attempts").value = String(sync.max_attempts || 3);
    fieldInputs.get("wizard-max-bytes").value = String(sync.max_bytes_per_sec || 0);
    const quiet = sync.quiet_hours;
    quietEnabledInput.checked = Boolean(quiet);
    quietSection.hidden = !quiet;
    if (quiet) {
      fieldInputs.get("wizard-quiet-start").value = quiet.start || "22:00";
      fieldInputs.get("wizard-quiet-end").value = quiet.end || "07:00";
      fieldInputs.get("wizard-quiet-timezone").value = quiet.timezone || "UTC";
    } else {
      fieldInputs.get("wizard-quiet-start").value = "22:00";
      fieldInputs.get("wizard-quiet-end").value = "07:00";
      fieldInputs.get("wizard-quiet-timezone").value = "UTC";
    }
    updateMaxBytesHelper();

    const warnings = Array.isArray(view.warnings) ? view.warnings.filter((w) => typeof w === "string" && w) : [];
    warningsHost.replaceChildren();
    if (warnings.length > 0) {
      warningsHost.hidden = false;
      warningsHost.append(
        el("strong", { text: "Config warnings" }),
        el("ul", {}, warnings.map((warning) => el("li", { text: warning }))),
      );
    } else {
      warningsHost.hidden = true;
    }

    dirty = false;
    testResult = null;
    testDone = false;
    testStale = false;
  }

  async function loadEditConfig() {
    loadingText.hidden = false;
    setText(loadingText, "Loading job config…");
    loadingError.hidden = true;
    loadingRetry.hidden = true;
    loadingSection.hidden = false;
    formWrap.hidden = true;
    try {
      const response = await ctx.apiFetch("GET", `/api/jobs/${encodeURIComponent(jobId)}/config`);
      if (!response.ok) {
        const text = (await response.text()).trim() || `Load failed (${response.status})`;
        if (destroyed) return;
        loadingText.hidden = true;
        setText(loadingError, response.status === 404 ? "Job no longer exists." : `Could not load the job config: ${text}`);
        loadingError.hidden = false;
        loadingRetry.hidden = false;
        return;
      }
      const view = await response.json();
      if (destroyed) return;
      populateFromView(view);
      loadingSection.hidden = true;
      formWrap.hidden = false;
      formVersion += 1;
      dirty = false;
      goStep(0);
    } catch {
      if (destroyed) return;
      loadingText.hidden = true;
      setText(loadingError, "Could not load the job config. Check that the Web UI and daemon are running.");
      loadingError.hidden = false;
      loadingRetry.hidden = false;
    }
  }

  loadingRetry.addEventListener("click", () => loadEditConfig());

  function activate() {
    if (mode === "edit") loadEditConfig();
    else goStep(0);
  }

  function destroy() {
    destroyed = true;
    window.removeEventListener("beforeunload", beforeUnload);
    document.removeEventListener("click", onDocumentClick, true);
  }

  return {
    name: "wizard",
    pageTitle: mode === "edit" ? "Edit Job" : "Add Job",
    root,
    activate,
    destroy,
  };
}
