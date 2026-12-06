// Haul — a restic + rsync backup schedule manager (NSH, single-file TSX app).
// Not React: component bodies run once; signals are read inside bindings.
// M5: the Stitch design ported 1:1 (left sidebar shell, hero dashboard,
// table-first Jobs with detail panel, remote cards + editor modal, run log).

import process from "process";
import os from "os";
import fs from "fs/promises";
import {
  computed,
  effect,
  mount,
  Overlay,
  safeArea,
  Scroll,
  signal,
  Text,
  View,
} from "nsh";
import {
  AlertDialog,
  Button,
  Dialog,
  Input,
  Menu,
  MenuItem,
  MenuSeparator,
  Select,
  Switch,
  Toast,
  ToastManager,
  ToastStack,
} from "nsh/base";
import { Window } from "nsh/desktop";
import type { JSX } from "nsh";
import type { ToastEntry } from "nsh/base";

// If and Each are globals; no import needed.

// ---------------------------------------------------------------------------
// Design tokens (SPEC-M5 — literal values, used everywhere)
// ---------------------------------------------------------------------------

const C = {
  sidebar: "#14161c",
  sidebarText: "#9ba1ac",
  activeBg: "#24283a",
  white: "#ffffff",
  canvas: "#f7f7f4",
  card: "#ffffff",
  border: "#e5e5df",
  text: "#191b22",
  muted: "#6e7977",
  eyebrow: "#8a938f",
  primary: "#0f766e",
  primaryHover: "#0b5f58",
  healthy: "#15803d",
  warning: "#b45309",
  danger: "#b91c1c",
  chipBg: "#f3f3fc",
  chipBorder: "#ededf6",
  sidebarLine: "#2a2e3a",
  wordmarkText: "#f0f0f9",
};

const SHADOW = "0 1px 2px rgba(20,22,28,0.04)";
const APP_VERSION = "v1.0.0";

const cardStyle = {
  backgroundColor: C.card,
  borderColor: C.border,
  borderWidth: 1,
  borderRadius: 12,
  boxShadow: SHADOW,
};

const inputStyle = {
  backgroundColor: C.card,
  borderColor: C.border,
  borderWidth: 1,
  borderRadius: 10,
  paddingHorizontal: 12,
  paddingVertical: 8,
  fontSize: 13,
  color: C.text,
};

const eyebrowStyle = {
  fontSize: 11,
  fontWeight: 600,
  letterSpacing: 0.44, // 11px * 0.04em
  color: C.eyebrow,
};

const mono = "font-mono";

// ---------------------------------------------------------------------------
// Types
// ---------------------------------------------------------------------------

type Engine = "restic" | "rsync" | "zip";
type JobStatus = "ok" | "failed" | "unknown" | "paused" | "running";

type Source = {
  type: "local";
  path: string;
} | {
  type: "ssh";
  remote: string;
  path: string;
};

interface Job {
  id: string;
  name: string;
  engine: Engine;
  source: Source;
  dest: { type: "local"; path: string } | { type: "ssh"; remote: string; path: string };
  includes: string;
  excludes: string;
  chip: string;
  cron: string;
  paused: boolean;
  skipNext: boolean; // armed one-shot marker from state/skip-next.json (via CLI)
  health: "ok" | "failed" | "unknown";
  lastTs: string;
  nextInMin: number | null;
  retention: { daily: number; weekly: number; monthly: number };
  rsync: { archive: boolean; del: boolean; compress: boolean; bw: string };
  zipPasswordRef?: string;
}

interface Remote {
  id: string;
  alias: string;
  host: string;
  port: number;
  user: string;
  keyPath: string;
  auth: "key" | "password";
  passwordSet: boolean;
}

interface Run {
  id: string;
  jobId: string;
  jobName: string;
  engine: Engine;
  ts: string;
  when: string;
  status: "ok" | "failed" | "running";
  bytes: number;
  size: string;
  duration: string;
  trigger: string; // "" = manual run, "schedule" = daemon (from the state entry)
  snapshot?: string;
  error?: string;
}

// Raw shapes returned by the haul CLI (verify defensively at the boundary).

type CliSource = string | { kind?: string; remote?: string; path?: string };

interface CliJob {
  name: string;
  engine: string;
  source: CliSource;
  dest?: { kind?: string; remote?: string; path?: string };
  cron?: string;
  paused?: boolean;
  skip_next?: boolean;
  includes?: string[];
  excludes?: string[];
  keep?: { daily?: number; weekly?: number; monthly?: number };
  rsync_opts?: string[];
  zip_password_ref?: string;
  last_status?: string;
  last_ts?: string;
  next_in_min?: number;
}

interface CliRemote {
  name: string;
  host: string;
  port?: number;
  user?: string;
  key?: string;
  auth?: string;
  password?: string; // "set" | "" — never the secret
}

interface CliCheck {
  icmp?: { status?: string; method?: string };
  tcp?: Record<string, boolean>;
  ssh_banner?: string;
  ssh_auth?: { status?: string; detail?: string; reason?: string };
  sftp?: { status?: string; reason?: string };
  smb?: { status?: string; detail?: string; reason?: string };
  smb_dialect?: string;
}

interface CliRun {
  ts: string;
  job: string;
  engine: string;
  status: string;
  exit?: number;
  duration_ms?: number;
  bytes?: number;
  trigger?: string;
  snapshot?: string;
  error?: string;
}

interface CliPlan {
  job: string;
  next?: string[];
}

// ---------------------------------------------------------------------------
// Haul CLI data layer (real actions only — no simulation)
// ---------------------------------------------------------------------------

// Resolve the haul binary: HAUL_BIN env if set, else bare "haul" from PATH.
const HAUL_BIN = process.env.HAUL_BIN || "haul";

const firstLine = (s: string): string => {
  const line = (s ?? "").trim().split("\n")[0] ?? "";
  return line.trim();
};

const tomlEscape = (s: string): string => s.replace(/\\/g, "\\\\").replace(/"/g, '\\"');

const haulRun = async (
  args: string[],
  timeoutMs = 120000,
): Promise<{ code: number; stdout: string; stderr: string }> => {
  try {
    const res = await process.run(HAUL_BIN, args, { timeoutMs });
    const r = (res ?? {}) as { code?: number; stdout?: string; stderr?: string };
    return { code: r.code ?? 0, stdout: r.stdout ?? "", stderr: r.stderr ?? "" };
  } catch (err) {
    const e = err as { code?: number; stdout?: string; stderr?: string; message?: string };
    if (e && typeof e === "object" && ("stdout" in e || "stderr" in e)) {
      return { code: e.code ?? -1, stdout: e.stdout ?? "", stderr: e.stderr ?? "" };
    }
    return { code: -1, stdout: "", stderr: e?.message ?? String(err) };
  }
};

// Fetch machine output; record stderr in loadError on any failure.
const haulJson = async <T,>(args: string[]): Promise<T | null> => {
  const res = await haulRun([...args, "--json"]);
  if (res.code !== 0) {
    loadError.set(firstLine(res.stderr) || `haul ${args[0]} exited ${res.code}`);
    return null;
  }
  try {
    return JSON.parse(res.stdout) as T;
  } catch {
    loadError.set(`haul ${args[0]}: invalid JSON output`);
    return null;
  }
};

const mapSource = (s: CliSource | undefined): Source => {
  if (typeof s === "string") return { type: "local", path: s };
  const o = s ?? {};
  if ((o.kind ?? "") === "ssh") {
    return { type: "ssh", remote: o.remote ?? "", path: o.path ?? "" };
  }
  return { type: "local", path: typeof o.path === "string" ? o.path : "" };
};

const mapJob = (r: CliJob, plan?: CliPlan): Job => {
  const dest = r.dest ?? { kind: "local", path: "" };
  const isSsh = (dest.kind ?? "") === "ssh";
  const opts = r.rsync_opts ?? [];
  const hasOpt = (f: string): boolean => opts.some((o) => o === f || o.startsWith(`${f}=`));
  let nextInMin: number | null =
    typeof r.next_in_min === "number" && r.next_in_min >= 0 ? r.next_in_min : null;
  if (nextInMin === null && plan?.next?.[0]) {
    const t = Date.parse(plan.next[0]);
    if (Number.isFinite(t)) nextInMin = Math.max(0, Math.round((t - Date.now()) / 60000));
  }
  const engine: Engine =
    r.engine === "restic" || r.engine === "rsync" || r.engine === "zip" ? r.engine : "restic";
  const bwOpt = opts.find((o) => o.startsWith("--bwlimit=")) ?? "";
  return {
    id: r.name,
    name: r.name,
    engine,
    source: mapSource(r.source),
    dest: isSsh
      ? { type: "ssh", remote: dest.remote ?? "", path: dest.path ?? "" }
      : { type: "local", path: dest.path ?? "" },
    includes: "",
    excludes: (r.excludes ?? []).join(", "),
    chip: r.cron ?? "",
    cron: r.cron ?? "",
    paused: !!r.paused,
    skipNext: !!r.skip_next,
    health: r.last_status === "ok" ? "ok" : r.last_status === "failed" ? "failed" : "unknown",
    lastTs: r.last_ts ?? "",
    nextInMin,
    retention: {
      daily: r.keep?.daily ?? 0,
      weekly: r.keep?.weekly ?? 0,
      monthly: r.keep?.monthly ?? 0,
    },
    rsync: {
      archive: hasOpt("--archive") || hasOpt("-a"),
      del: hasOpt("--delete"),
      compress: hasOpt("--compress") || hasOpt("-z"),
      bw: bwOpt.replace("--bwlimit=", ""),
    },
    zipPasswordRef: r.zip_password_ref || undefined,
  };
};

// Build a `[[job]]` TOML document from a Job-shaped value (editor + clone).
const jobToml = (j: Job): string => {
  const lines: string[] = [];
  lines.push(`name = "${tomlEscape(j.name)}"`);
  lines.push(`engine = "${j.engine}"`);
  if (j.source.type === "ssh") {
    lines.push(`source = { kind = "ssh", remote = "${tomlEscape(j.source.remote)}", path = "${tomlEscape(j.source.path)}" }`);
  } else {
    lines.push(`source = "${tomlEscape(j.source.path)}"`);
  }
  lines.push(`cron = "${tomlEscape(j.cron)}"`);
  lines.push(`paused = ${j.paused ? "true" : "false"}`);
  const includes = j.includes.split(",").map((s) => s.trim()).filter(Boolean);
  if (includes.length) {
    lines.push(`includes = [${includes.map((s) => `"${tomlEscape(s)}"`).join(", ")}]`);
  }
  const excludes = j.excludes.split(",").map((s) => s.trim()).filter(Boolean);
  if (excludes.length) {
    lines.push(`excludes = [${excludes.map((s) => `"${tomlEscape(s)}"`).join(", ")}]`);
  }
  if (j.engine === "rsync") {
    const opts: string[] = [];
    if (j.rsync.archive) opts.push("--archive");
    if (j.rsync.del) opts.push("--delete");
    if (j.rsync.compress) opts.push("--compress");
    if (j.rsync.bw) opts.push(`--bwlimit=${j.rsync.bw}`);
    if (opts.length) lines.push(`rsync_opts = [${opts.map((o) => `"${o}"`).join(", ")}]`);
  }
  if (j.engine === "zip" && j.zipPasswordRef) {
    lines.push(`zip_password_ref = "${tomlEscape(j.zipPasswordRef)}"`);
  }
  const dest = j.dest;
  if (dest.type === "ssh") {
    lines.push(`dest = { kind = "ssh", remote = "${tomlEscape(dest.remote)}", path = "${tomlEscape(dest.path)}" }`);
  } else {
    lines.push(`dest = { kind = "local", path = "${tomlEscape(dest.path)}" }`);
  }
  if (j.engine === "restic") {
    lines.push(
      `keep = { daily = ${j.retention.daily}, weekly = ${j.retention.weekly}, monthly = ${j.retention.monthly} }`,
    );
  }
  return lines.join("\n");
};

const refreshAll = async (): Promise<void> => {
  loadError.set("");
  const [jobsRes, remotesRes, logRes, planRes] = await Promise.all([
    haulJson<CliJob[]>(["jobs", "list"]),
    haulJson<CliRemote[]>(["remotes", "list"]),
    haulJson<CliRun[]>(["log", "--tail", "60"]),
    haulJson<CliPlan[]>(["plan", "--all"]),
  ]);
  if (jobsRes) jobs.set(jobsRes.map((j) => mapJob(j, planRes?.find((p) => p.job === j.name))));
  if (remotesRes) {
    remotes.set(
      remotesRes.map((r) => ({
        id: r.name,
        alias: r.name,
        host: r.host ?? "",
        port: r.port ?? 22,
        user: r.user ?? "root",
        keyPath: r.key ?? "",
        auth: r.auth === "password" ? "password" : "key",
        passwordSet: r.password === "set",
      })),
    );
  }
  if (logRes) {
    const mapped: Run[] = logRes.map((r, i) => ({
      id: `${r.ts ?? ""}-${r.job ?? ""}-${i}`,
      jobId: r.job ?? "",
      jobName: r.job ?? "",
      engine:
        r.engine === "restic" || r.engine === "rsync" || r.engine === "zip"
          ? (r.engine as Engine)
          : "restic",
      ts: r.ts ?? "",
      when: hhmmOf(r.ts ?? ""),
      status: r.status === "failed" ? "failed" : r.status === "running" ? "running" : "ok",
      bytes: typeof r.bytes === "number" && Number.isFinite(r.bytes) ? r.bytes : 0,
      size: humanBytes(r.bytes),
      duration: fmtDur(r.duration_ms ?? 0),
      trigger: r.trigger ?? "",
      snapshot: r.snapshot || undefined,
      error: r.error || undefined,
    }));
    // newest first (log returns oldest → newest)
    const order = logRes
      .map((r, i) => ({ i, t: Date.parse(r.ts ?? "") }))
      .sort((a, b) => {
        const diff = (Number.isFinite(b.t) ? b.t : 0) - (Number.isFinite(a.t) ? a.t : 0);
        return diff !== 0 ? diff : b.i - a.i;
      })
      .map((x) => x.i);
    runs.set(order.map((i) => mapped[i]));
  }
  loaded.set(true);
};

// ---------------------------------------------------------------------------
// Shared state
// ---------------------------------------------------------------------------

const clock = signal(Date.now());
const activeTab = signal("dashboard");
const editing = signal<string | null>(null); // null | "new" | job id
const jobFilter = signal("all"); // all | ok | paused | failed
const jobSearch = signal("");
const selectedJob = signal<string | null>(null); // Jobs table row selection
const detailTab = signal<"details" | "edit">("edit");
// per-job pending edits in the Jobs detail panel, keyed by job id
const detailEdits = signal<Record<string, { src: string; dst: string }>>({});
const historyStatus = signal("all");
const historySearch = signal("");
const historyRange = signal("7d"); // 7d | 30d | all
const historyPage = signal(0);
const running = signal<{ id: string; runId: string; startedAt: number }[]>([]);
const loaded = signal(false);
const loadError = signal("");
const jobs = signal<Job[]>([]);
const remotes = signal<Remote[]>([]);
const runs = signal<Run[]>([]);
const testingRemote = signal<string | null>(null);
const addRemoteOpen = signal(false);
// id of the remote being edited in the dialog; null = add mode
const editRemoteId = signal<string | null>(null);
// per-session last-check summary per remote id (from `remotes check --json`)
const lastChecks = signal<Record<string, string>>({});

// ---------------------------------------------------------------------------
// Derived state
// ---------------------------------------------------------------------------

const statusOf = (j: Job): JobStatus => {
  if (running().some((r) => r.id === j.id)) return "running";
  if (j.paused) return "paused";
  return j.health;
};

const statusColor = (s: JobStatus): string =>
  s === "ok" ? C.healthy
  : s === "failed" ? C.danger
  : s === "paused" ? C.muted
  : s === "running" ? C.warning
  : C.eyebrow;

const statusLabel = (s: JobStatus): string =>
  s === "ok" ? "on schedule"
  : s === "failed" ? "failed"
  : s === "paused" ? "paused"
  : s === "running" ? "running"
  : "pending";

const statusGlyph = (s: JobStatus): string =>
  s === "ok" ? "✓"
  : s === "failed" ? "✕"
  : s === "paused" ? "‖"
  : s === "running" ? "…"
  : "·";

const elapsedOf = (id: string): number => {
  const r = running().find((x) => x.id === id);
  return r ? Math.max(0, Math.floor((clock() - r.startedAt) / 1000)) : 0;
};

const withinDays = (ts: string, days: number): boolean => {
  const t = Date.parse(ts);
  if (!Number.isFinite(t)) return false;
  return t >= clock() - days * 86400000;
};

// Fleet tiles: Total jobs / Active / Paused / Failed in 7d.
const fleetTotal = computed(() => jobs().length);
const fleetActive = computed(() => jobs().filter((j) => !j.paused).length);
const fleetPaused = computed(() => jobs().filter((j) => j.paused).length);
const fleetFailed7d = computed(() => runs().filter((r) => r.status === "failed" && withinDays(r.ts, 7)).length);

const upcoming = computed(() =>
  jobs()
    .filter((j) => !j.paused && j.nextInMin != null)
    .sort((a, b) => (a.nextInMin as number) - (b.nextInMin as number))
    .slice(0, 5),
);

// The hero card backs the soonest scheduled job.
const heroJob = computed(() => upcoming()[0] ?? null);

// Dashboard schedule table + Jobs table both honour search + status filter.
const matchesQuery = (j: Job, q: string): boolean => {
  if (!q) return true;
  const hay = `${j.name} ${sourceLabel(j, remotes())} ${destLabel(j, remotes())} ${j.cron}`.toLowerCase();
  return hay.includes(q);
};

const filteredJobs = computed(() => {
  const q = jobSearch().trim().toLowerCase();
  const f = jobFilter();
  return jobs().filter((j) => {
    if (f === "ok" && statusOf(j) !== "ok") return false;
    if (f === "paused" && !j.paused) return false;
    if (f === "failed" && statusOf(j) !== "failed") return false;
    return matchesQuery(j, q);
  });
});

// True when a history row's job no longer exists in the config.
const jobDeleted = (jobName: string): boolean => {
  if (!jobName) return false;
  return !jobs().some((x) => x.name === jobName);
};

const shapeOf = (jobName: string): string => {
  const j = jobs().find((x) => x.name === jobName);
  if (!j) return "";
  return `${sourceLabel(j, remotes())} → ${destLabel(j, remotes())}`;
};

const HISTORY_RANGES = [
  { value: "7d", title: "Last 7 days" },
  { value: "30d", title: "Last 30 days" },
  { value: "all", title: "All time" },
];

const RUN_STATUS_ITEMS = [
  { value: "all", title: "All results" },
  { value: "ok", title: "ok" },
  { value: "failed", title: "failed" },
  { value: "running", title: "running" },
];

const JOB_STATUS_ITEMS = [
  { value: "all", title: "All statuses" },
  { value: "ok", title: "On schedule" },
  { value: "paused", title: "Paused" },
  { value: "failed", title: "Failed" },
];

const filteredRuns = computed(() => {
  const q = historySearch().trim().toLowerCase();
  const days = historyRange() === "7d" ? 7 : historyRange() === "30d" ? 30 : null;
  return runs().filter((r) => {
    if (historyStatus() !== "all" && r.status !== historyStatus()) return false;
    if (days != null && r.ts && !withinDays(r.ts, days)) return false;
    if (q) {
      const hay = `${r.jobName} ${shapeOf(r.jobName)} ${r.trigger} ${r.error ?? ""} ${r.ts}`.toLowerCase();
      if (!hay.includes(q)) return false;
    }
    return true;
  });
});

const PAGE_SIZE = 15;
const histPages = computed(() => Math.max(1, Math.ceil(filteredRuns().length / PAGE_SIZE)));
const histPageNow = computed(() => Math.min(historyPage(), histPages() - 1));
const pagedRuns = computed(() =>
  filteredRuns().slice(histPageNow() * PAGE_SIZE, (histPageNow() + 1) * PAGE_SIZE),
);

const runSummary = computed(() => {
  const all = runs();
  let bytes = 0;
  let ok = 0;
  let failed = 0;
  for (const r of all) {
    bytes += r.bytes;
    if (r.status === "ok") ok += 1;
    if (r.status === "failed") failed += 1;
  }
  // humanBytes is declared below this computed and NSH computeds evaluate
  // once eagerly at creation — guard the empty case so no TDZ hit occurs.
  return { total: all.length, ok, failed, volume: all.length ? humanBytes(bytes) : "0 B" };
});

// ---------------------------------------------------------------------------
// Formatting helpers
// ---------------------------------------------------------------------------

const rel = (min: number): string => {
  if (min < 60) return `${min}m`;
  const h = Math.floor(min / 60);
  if (h < 24) return `${h}h${min % 60 ? ` ${min % 60}m` : ""}`;
  const d = Math.floor(h / 24);
  return `${d}d${h % 24 ? ` ${h % 24}h` : ""}`;
};

const hhmm = (t: number): string => {
  const d = new Date(t);
  return `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
};

const wallClock = (minsFromNow: number): string => hhmm(clock() + minsFromNow * 60000);

const hhmmOf = (ts: string): string => {
  const t = Date.parse(ts);
  return Number.isFinite(t) ? hhmm(t) : ts;
};

// "Today, 02:59" / "Yesterday, 04:02" / "2d ago, 03:15"
const humanWhen = (ts: string): string => {
  const t = Date.parse(ts);
  if (!Number.isFinite(t)) return ts;
  const now = new Date(clock());
  const d = new Date(t);
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  const day = new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
  const diff = Math.round((today - day) / 86400000);
  const hm = hhmm(t);
  if (diff === 0) return `Today, ${hm}`;
  if (diff === 1) return `Yesterday, ${hm}`;
  return `${diff}d ago, ${hm}`;
};

// Relative time bound to the clock signal: "just now" / "5m ago" / "2h ago" / "3d ago".
const relTime = (ts: string): string => {
  if (!ts) return "never";
  const t = Date.parse(ts);
  if (!Number.isFinite(t)) return ts;
  const s = Math.floor((clock() - t) / 1000);
  if (s < 45) return "just now";
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ago`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h}h ago`;
  return `${Math.floor(h / 24)}d ago`;
};

const humanBytes = (n?: number | null): string => {
  if (n == null || !Number.isFinite(n) || n < 0) return "—";
  if (n < 1024) return `${Math.round(n)} B`;
  const units = ["KB", "MB", "GB", "TB"];
  let v = n;
  let i = -1;
  do {
    v /= 1024;
    i += 1;
  } while (v >= 1024 && i < units.length - 1);
  return `${v >= 10 ? Math.round(v) : v.toFixed(1)} ${units[i]}`;
};

const fmtDur = (ms: number): string => {
  const s = Math.max(0, Math.round(ms / 1000));
  if (s < 60) return `${s}s`;
  return `${Math.floor(s / 60)}m ${String(s % 60).padStart(2, "0")}s`;
};

const genId = (): string => Math.random().toString(36).slice(2, 10);

const toInt = (s: string, fallback: number): number => {
  const n = parseInt(s, 10);
  return Number.isFinite(n) && n >= 0 ? n : fallback;
};

const destLabel = (j: Job, rs: Remote[]): string => {
  const dest = j.dest;
  if (dest.type === "ssh") return `${remoteAliasById(rs, dest.remote)}:${dest.path}`;
  return `local:${dest.path}`;
};

const remoteAliasById = (rs: Remote[], id: string): string => rs.find((r) => r.id === id)?.alias ?? "?";

const sourceLabel = (j: Job, rs: Remote[]): string => {
  const src = j.source;
  if (src.type === "ssh") return `${remoteAliasById(rs, src.remote)}:${src.path}`;
  return `local:${src.path}`;
};

const CRON_RE = /^(\S+\s+){4}\S+$/;

const PRESETS = [
  { key: "hourly", label: "Hourly", chip: "hourly", cron: "0 * * * *" },
  { key: "every6h", label: "Every 6h", chip: "0 */6 * * *", cron: "0 */6 * * *" },
  { key: "daily3", label: "Daily 03:00", chip: "daily 03:00", cron: "0 3 * * *" },
  { key: "nightly4", label: "Nightly 04:30", chip: "daily 04:30", cron: "30 4 * * *" },
  { key: "weeklySun", label: "Weekly Sun 02:00", chip: "weekly Sun 02:00", cron: "0 2 * * 0" },
  { key: "custom", label: "Custom cron", chip: "", cron: "" },
];

const cronHuman = (cron: string): string => {
  const p = PRESETS.find((x) => x.key !== "custom" && x.cron === cron);
  return p ? p.label : "custom cron";
};

// ---------------------------------------------------------------------------
// Actions (real, via the haul CLI)
// ---------------------------------------------------------------------------

const startRun = async (jobId: string) => {
  if (running().some((r) => r.id === jobId)) return;
  const job = jobs().find((j) => j.id === jobId);
  if (!job) return;
  const runId = genId();
  const startedAt = Date.now();
  running.update((rs) => [...rs, { id: jobId, runId, startedAt }]);
  runs.update((rs) => [
    {
      id: runId,
      jobId,
      jobName: job.name,
      engine: job.engine,
      ts: new Date(startedAt).toISOString(),
      when: hhmm(startedAt),
      status: "running",
      bytes: 0,
      size: "—",
      duration: "—",
      trigger: "",
    },
    ...rs,
  ]);
  const res = await haulRun(["run", job.name, "--json"], 600000);
  const dur = fmtDur(Date.now() - startedAt);
  running.set(running().filter((r) => r.id !== jobId));
  await refreshAll();
  if (res.code === 0) {
    toast(`${job.name} finished ok · ${dur}`);
  } else {
    const errLine = firstLine(res.stderr) || firstLine(res.stdout) || `exit ${res.code}`;
    toast(`${job.name} failed · ${errLine}`);
  }
};

const togglePause = async (id: string) => {
  const j = jobs().find((x) => x.id === id);
  if (!j) return;
  const res = await haulRun(["jobs", j.paused ? "resume" : "pause", j.name]);
  if (res.code !== 0) {
    toast(firstLine(res.stderr) || `${j.name}: command failed`);
    return;
  }
  await refreshAll();
  toast(j.paused ? `${j.name} paused` : `${j.name} resumed`);
};

// One-shot skip marker: the Go core owns state/skip-next.json; the GUI
// only asks the CLI to arm/cancel it and then re-reads job views.
const toggleSkipNext = async (id: string) => {
  const j = jobs().find((x) => x.id === id);
  if (!j) return;
  const args = ["jobs", "skip-next", j.name];
  if (j.skipNext) args.push("--clear");
  const res = await haulRun(args);
  if (res.code !== 0) {
    toast(firstLine(res.stderr) || `${j.name}: skip-next command failed`);
    return;
  }
  await refreshAll();
  toast(j.skipNext ? `Canceled skip for ${j.name}` : `Skipping next run of ${j.name}`);
};

const cloneJob = async (id: string) => {
  const j = jobs().find((x) => x.id === id);
  if (!j) return;
  const copy: Job = { ...j, name: `${j.name}-copy`, paused: true };
  const res = await haulRun(["jobs", "add", "--toml", jobToml(copy)]);
  if (res.code !== 0) {
    toast(firstLine(res.stderr) || `clone failed · exit ${res.code}`);
    return;
  }
  await refreshAll();
  toast(`Cloned to ${copy.name}`);
};

const deleteJob = async (id: string) => {
  const j = jobs().find((x) => x.id === id);
  if (!j) return;
  const res = await haulRun(["jobs", "del", j.name]);
  if (res.code !== 0) {
    toast(firstLine(res.stderr) || `delete failed · exit ${res.code}`);
    return;
  }
  await refreshAll();
  if (selectedJob() === id) selectedJob.set(null);
  toast(`Deleted ${j.name}`);
};

// summarize a layered `remotes check --json` result into a short label
const checkSummary = (c: CliCheck): string => {
  const parts: string[] = [];
  if (c.icmp?.status === "ok") parts.push("ping ok");
  const t = c.tcp ?? {};
  if (t.ssh) parts.push("tcp ssh ok");
  if (c.ssh_banner) parts.push("ssh banner");
  const a = c.ssh_auth ?? {};
  if (a.status) parts.push(`ssh auth ${a.status}${a.reason ? ` (${a.reason})` : ""}`);
  const s = c.sftp ?? {};
  if (s.status) parts.push(`sftp ${s.status}`);
  const m = c.smb ?? {};
  if (m.status && m.status !== "untested") parts.push(`smb ${m.status}`);
  return parts.join(" · ") || "unreachable";
};

const testRemote = async (id: string) => {
  if (testingRemote()) return;
  testingRemote.set(id);
  const res = await haulRun(["remotes", "check", id, "--json"], 30000);
  testingRemote.set(null);
  if (res.code !== 0) {
    toast(`${id}: ${firstLine(res.stderr) || "unreachable"}`);
    return;
  }
  let summary = "";
  try {
    summary = checkSummary(JSON.parse(res.stdout) as CliCheck);
  } catch {
    summary = firstLine(res.stdout);
  }
  lastChecks.update((m) => ({ ...m, [id]: summary }));
  toast(`${id}: ${summary}`);
};

const confirmDeleteRemote = async (id: string) => {
  const r = remotes().find((x) => x.id === id);
  if (!r) return;
  const { action } = await AlertDialog.show({
    title: `Delete ${r.alias}?`,
    description: "Jobs pointing at this remote will need a new destination. This cannot be undone.",
    actions: [
      { label: "Cancel", role: "cancel", id: "cancel" },
      { label: "Delete", role: "destructive", id: "delete" },
    ],
  });
  if (action === "delete") {
    const res = await haulRun(["remotes", "del", r.id]);
    if (res.code !== 0) {
      toast(firstLine(res.stderr) || `delete failed · exit ${res.code}`);
      return;
    }
    await refreshAll();
    toast(`Removed ${r.alias}`);
  }
};

const openNewJob = () => {
  editing.set("new");
  activeTab.set("jobs");
};

// Parse a detail-panel path field into a source/dest value. A leading
// `<alias>:` that names a known remote means SSH; anything else is local.
const parsePathField = (
  raw: string,
): { type: "local"; path: string } | { type: "ssh"; remote: string; path: string } | null => {
  const s = raw.trim();
  if (!s) return null;
  const m = /^([^:/\s]+):(.*)$/.exec(s);
  if (m && remotes().some((r) => r.id === m[1])) return { type: "ssh", remote: m[1], path: m[2] };
  return { type: "local", path: s };
};

// Save the Jobs detail panel's edited Source/Destination via the CLI.
const saveDetailPaths = async (j: Job) => {
  const e = detailEdits()[j.id];
  const srcRaw = e?.src ?? sourceLabel(j, remotes());
  const dstRaw = e?.dst ?? destLabel(j, remotes());
  const src = parsePathField(srcRaw);
  const dst = parsePathField(dstRaw);
  if (!src || !dst) {
    toast("Source and destination are required");
    return;
  }
  if (j.engine === "restic" && src.type === "ssh") {
    toast("restic jobs back up local paths only");
    return;
  }
  const updated: Job = { ...j, source: src, dest: dst };
  const res = await haulRun(["jobs", "set", j.id, "--toml", jobToml(updated)]);
  if (res.code !== 0) {
    toast(firstLine(res.stderr) || `save failed · exit ${res.code}`);
    return;
  }
  detailEdits.update((m) => {
    const next = { ...m };
    delete next[j.id];
    return next;
  });
  await refreshAll();
  detailTab.set("details");
  toast(`${j.name} saved`);
};

// Export the filtered run log as JSON to the user's home directory.
const exportHistory = async () => {
  const data = filteredRuns().map((r) => ({
    ts: r.ts,
    job: r.jobId,
    engine: r.engine,
    status: r.status,
    bytes: r.bytes,
    size: r.size,
    duration: r.duration,
    trigger: r.trigger === "schedule" ? "schedule" : "manual",
    snapshot: r.snapshot ?? "",
    error: r.error ?? "",
  }));
  const path = `${os.homedir()}/haul-history-export.json`;
  try {
    await fs.writeFile(path, `${JSON.stringify(data, null, 2)}\n`);
    toast(`Exported ${data.length} runs to ${path}`);
  } catch (err) {
    toast(`Export failed · ${(err as Error)?.message ?? String(err)}`);
  }
};

// Runs the CLI with a secret fed on stdin (`--password-stdin` style):
// spawn with a piped stdin, write once, close — the secret never rides
// on argv and never appears in any log.
const haulRunWithStdin = async (
  args: string[],
  stdinText: string,
  timeoutMs = 30000,
): Promise<{ code: number; stdout: string; stderr: string }> => {
  return new Promise((resolve) => {
    let child: import("process").ChildProcess;
    try {
      child = process.spawn(HAUL_BIN, args, { stdin: "pipe", timeoutMs });
    } catch (err) {
      resolve({ code: -1, stdout: "", stderr: (err as Error)?.message ?? String(err) });
      return;
    }
    let out = "";
    let errOut = "";
    let done = false;
    child.on("stdout", (t: string) => {
      out += t;
    });
    child.on("stderr", (t: string) => {
      errOut += t;
    });
    child.on("exit", (r: import("process").ExitResult) => {
      if (done) return;
      done = true;
      try {
        child.dispose();
      } catch {
        // already disposed
      }
      resolve({ code: r.code ?? -1, stdout: out, stderr: errOut });
    });
    child.write(stdinText);
    child.end();
  });
};

// ---------------------------------------------------------------------------
// Toasts
// ---------------------------------------------------------------------------

const toastManager = new ToastManager();
const toasts = signal<ToastEntry[]>([]);
const toastsExpanded = signal(false);
const syncToasts = () => toasts.set(toastManager.visible(3));
const toast = (title: string) => {
  toastManager.push(crypto.randomUUID(), { title }, { timeout: 4000 });
  syncToasts();
};

function Toaster() {
  effect(() => {
    const id = setInterval(() => {
      if (toastManager.advance(toastsExpanded()).changed) syncToasts();
    }, 100);
    return () => clearInterval(id);
  });
  return (
    <Overlay class="inset-x-0 bottom-0 items-center p-4" style={{ paddingBottom: safeArea().bottom + 16 }}>
      <ToastStack
        placement="bottomCenter"
        class="w-80 max-w-full"
        onExpandedChange={({ expanded }) => toastsExpanded.set(expanded)}
        onCancel={() => {
          const newest = toasts().filter((t) => t.status !== "ending").at(-1);
          if (newest) {
            toastManager.dismiss(newest.id);
            syncToasts();
          }
        }}
      >
        <Each of={toasts()} key={(t: ToastEntry) => t.id}>
          {(t) => (
            <Toast
              transitionStatus={t().status}
              accessibilityLabel={(t().value as { title: string }).title}
              onDismissRequest={() => {
                toastManager.dismiss(t().id);
                syncToasts();
              }}
              class="rounded-xl border border-border bg-card px-4 py-3 shadow-lg transition-all duration-200"
              startingClass="opacity-0 translate-y-4"
              endingClass="opacity-0 scale-95"
            >
              <Text class="text-sm font-medium text-card-foreground">{(t().value as { title: string }).title}</Text>
            </Toast>
          )}
        </Each>
      </ToastStack>
    </Overlay>
  );
}

// ---------------------------------------------------------------------------
// Small shared components (design tokens)
// ---------------------------------------------------------------------------

function StatusDot(props: { status: JobStatus; size?: number }) {
  const size = props.size ?? 10;
  return (
    <View
      class="shrink-0 rounded-full"
      style={{ width: size, height: size, backgroundColor: statusColor(props.status) }}
    />
  );
}

// Status pill: icon glyph + label + colour (healthy / warning / danger / muted).
function StatusPill(props: { status: JobStatus }) {
  const c = statusColor(props.status);
  return (
    <View
      class="flex-row shrink-0 items-center gap-1 rounded-full"
      style={{ paddingHorizontal: 10, paddingVertical: 2, backgroundColor: `${c}1a` }}
    >
      <Text style={{ fontSize: 11, color: c }}>{statusGlyph(props.status)}</Text>
      <Text style={{ fontSize: 12, fontWeight: 500, color: c }}>{statusLabel(props.status)}</Text>
    </View>
  );
}

function EngineChip(props: { engine: Engine }) {
  return (
    <View
      class="shrink-0 rounded-lg"
      style={{
        backgroundColor: C.canvas,
        borderColor: C.border,
        borderWidth: 1,
        paddingHorizontal: 8,
        paddingVertical: 1,
      }}
    >
      <Text class={mono} style={{ fontSize: 10, fontWeight: 600, letterSpacing: 0.4, color: C.muted, textTransform: "uppercase" }}>
        {props.engine}
      </Text>
    </View>
  );
}

function Chip(props: { text: string; mono?: boolean; color?: string; bg?: string; border?: string }) {
  return (
    <View
      class="shrink-0 rounded-lg"
      style={{
        backgroundColor: props.bg ?? C.chipBg,
        borderColor: props.border ?? C.chipBorder,
        borderWidth: 1,
        paddingHorizontal: 8,
        paddingVertical: 1,
      }}
    >
      <Text
        class={props.mono ? mono : ""}
        style={{ fontSize: 11, color: props.color ?? C.muted, numberOfLines: 1 }}
      >
        {props.text}
      </Text>
    </View>
  );
}

// Last-check chips from a `remotes check` summary string ("ping ok · tcp ssh ok · …").
function CheckChips(props: { summary: string }) {
  const tokens = props.summary.split(" · ").filter(Boolean);
  return (
    <View class="flex-row flex-wrap items-center gap-1.5">
      <Each of={tokens} key={(t: string, i: number) => `${props.summary}-${i}`}>
        {(t) => {
          const ok = !/fail|unreachable/i.test(t());
          const c = ok ? C.healthy : C.danger;
          return (
            <View
              class="flex-row items-center gap-1 rounded-lg"
              style={{
                backgroundColor: `${c}14`,
                borderColor: `${c}33`,
                borderWidth: 1,
                paddingHorizontal: 8,
                paddingVertical: 2,
              }}
            >
              <Text style={{ fontSize: 10, color: c }}>{ok ? "✓" : "✕"}</Text>
              <Text class={mono} style={{ fontSize: 11, color: c }}>{t()}</Text>
            </View>
          );
        }}
      </Each>
    </View>
  );
}

// Table cell text (mono for machine strings by default).
function Cell(props: { text: string; color?: string; weight?: number; size?: number; align?: "left" | "right"; lines?: number; mono?: boolean }) {
  return (
    <Text
      class={props.mono === false ? "" : mono}
      style={{
        fontSize: props.size ?? 12,
        fontWeight: props.weight ?? 400,
        color: props.color ?? C.muted,
        textAlign: props.align ?? "left",
        numberOfLines: props.lines ?? 1,
      }}
    >
      {props.text}
    </Text>
  );
}

function Eyebrow(props: { text: string }) {
  return <Text style={eyebrowStyle}>{props.text}</Text>;
}

function ButtonPrimary(props: { label: string; onPress: () => void; disabled?: boolean; accessibilityLabel?: string }) {
  return (
    <Button
      onPress={props.onPress}
      disabled={props.disabled}
      accessibilityLabel={props.accessibilityLabel ?? props.label}
      class="rounded-[10px] active:opacity-90 disabled:opacity-40"
      style={{ backgroundColor: C.primary, borderRadius: 10, paddingHorizontal: 16, paddingVertical: 8 }}
    >
      <Text style={{ fontSize: 12, fontWeight: 500, color: C.white }}>{props.label}</Text>
    </Button>
  );
}

function ButtonOutline(props: { label: string; onPress: () => void; disabled?: boolean; accessibilityLabel?: string; color?: string }) {
  return (
    <Button
      onPress={props.onPress}
      disabled={props.disabled}
      accessibilityLabel={props.accessibilityLabel ?? props.label}
      class="rounded-[10px] active:bg-[#f7f7f4] disabled:opacity-40"
      style={{
        backgroundColor: C.card,
        borderColor: C.border,
        borderWidth: 1,
        borderRadius: 10,
        paddingHorizontal: 14,
        paddingVertical: 8,
      }}
    >
      <Text style={{ fontSize: 12, fontWeight: 500, color: props.color ?? C.text }}>{props.label}</Text>
    </Button>
  );
}

function SectionCard(props: { title?: string; children?: JSX.Element }) {
  return (
    <View class="overflow-hidden" style={cardStyle}>
      <If when={!!props.title}>
        <View
          style={{
            paddingHorizontal: 24,
            paddingTop: 18,
            paddingBottom: 14,
            borderBottomWidth: 1,
            borderBottomColor: C.border,
          }}
        >
          <Text style={{ fontSize: 18, fontWeight: 600, color: C.text }}>{props.title}</Text>
        </View>
      </If>
      {props.children}
    </View>
  );
}

function TableHeader(props: { cols: { label: string; width?: number; flex?: number; minWidth?: number; align?: "left" | "right" }[] }) {
  return (
    <View
      class="flex-row items-center"
      style={{ paddingHorizontal: 20, paddingVertical: 10, backgroundColor: C.canvas, borderBottomWidth: 1, borderBottomColor: C.border }}
    >
      <Each of={props.cols} key={(c, i: number) => `${props.cols}-${i}`}>
        {(c) => (
          <View style={{ width: c().width, flex: c().flex, minWidth: 0, paddingRight: 8 }}>
            <Text style={{ ...eyebrowStyle, textAlign: c().align ?? "left", textTransform: "uppercase", numberOfLines: 1 }}>
              {c().label}
            </Text>
          </View>
        )}
      </Each>
    </View>
  );
}

function Page(props: { title: string; children?: JSX.Element; controls?: JSX.Element }) {
  return (
    <View class="flex-1">
      <View
        class="flex-row flex-wrap items-center justify-between gap-3"
        style={{ paddingHorizontal: 24, paddingTop: 16, paddingBottom: 12 }}
      >
        <Text style={{ fontSize: 18, fontWeight: 600, color: C.text }}>{props.title}</Text>
        <View class="flex-row flex-wrap items-center gap-2">{props.controls}</View>
      </View>
      <Scroll class="flex-1">
        <View style={{ paddingHorizontal: 24, paddingTop: 4, paddingBottom: 24, gap: 20, maxWidth: 1200, width: "100%" }}>
          {props.children}
        </View>
      </Scroll>
    </View>
  );
}

function SearchBox(props: { value: string; onChange: (v: string) => void; placeholder: string; label: string }) {
  return (
    <Input
      value={props.value}
      onChange={({ value }) => props.onChange(value)}
      placeholder={props.placeholder}
      accessibilityLabel={props.label}
      autoCorrect={false}
      autoCapitalize="none"
      style={{ ...inputStyle, width: 220 }}
    />
  );
}

function SelectTrigger(props: { label: string }) {
  return (
    <Button
      class="h-9 min-w-36 max-w-full flex-row items-center justify-between gap-2 rounded-[10px] active:bg-[#f7f7f4]"
      style={{ backgroundColor: C.card, borderColor: C.border, borderWidth: 1, borderRadius: 10, paddingHorizontal: 12 }}
    >
      <Text class="min-w-0 flex-1 text-left" style={{ fontSize: 12, color: C.text, numberOfLines: 1 }}>
        {props.label}
      </Text>
      <Text class="shrink-0" style={{ fontSize: 10, color: C.muted }}>▾</Text>
    </Button>
  );
}

function Pick(props: { items: { value: string; title: string }[]; value: string; onChange: (v: string) => void; label: string }) {
  return (
    <Select
      items={props.items}
      value={props.value}
      onChange={({ value }) => props.onChange(value ?? props.value)}
      accessibilityLabel={props.label}
      offset={4}
      popupClass="min-w-44 rounded-lg border border-border bg-popover p-1 shadow-lg"
      itemClass="rounded-md px-2 py-1.5 text-sm focus:bg-accent focus:text-accent-foreground"
      trigger={<SelectTrigger label={props.label} />}
    />
  );
}

function Spinner() {
  return (
    <View
      class="size-3 rounded-full border-2 border-muted-foreground/40 border-t-muted-foreground"
      style={{ animationName: "spin", animationDuration: 800, animationIterationCount: "infinite", animationTimingFunction: "linear" }}
    />
  );
}

function SwitchRow(props: { label: string; checked: boolean; onChange: (v: boolean) => void }) {
  return (
    <Switch
      checked={props.checked}
      onChange={({ checked }) => props.onChange(checked)}
      class="flex-row items-center justify-between gap-3"
      trackClass="w-10 rounded-full bg-muted p-0.5 transition-colors checked:bg-primary"
      thumbClass="size-4 rounded-full bg-background shadow-sm transition-transform checked:translate-x-5"
    >
      <Text class="font-mono" style={{ fontSize: 13, color: C.text }}>{props.label}</Text>
    </Switch>
  );
}

function MenuRow(props: { label: string; danger?: boolean; disabled?: boolean; onSelect: () => void }) {
  return (
    <MenuItem
      disabled={props.disabled}
      onSelect={props.onSelect}
      class="rounded-md px-3 py-2 hover:bg-accent focus:bg-accent active:bg-accent"
    >
      <Text class={`text-sm ${props.danger ? "text-destructive" : "text-foreground"}`}>{props.label}</Text>
    </MenuItem>
  );
}

function Field(props: { label: string; children?: JSX.Element }) {
  return (
    <View style={{ gap: 6 }}>
      <Text style={{ fontSize: 12, fontWeight: 500, color: C.muted }}>{props.label}</Text>
      {props.children}
    </View>
  );
}

// Full-page job editor cards (shared Card look for the editor form).
function Card(props: { title: string; children?: JSX.Element }) {
  return (
    <View style={{ ...cardStyle, padding: 16, gap: 12 }}>
      <Text style={{ ...eyebrowStyle, textTransform: "uppercase" }}>{props.title}</Text>
      {props.children}
    </View>
  );
}

// ---------------------------------------------------------------------------
// Screen 1 — App shell (left sidebar)
// ---------------------------------------------------------------------------

const NAV = [
  { key: "dashboard", label: "Dashboard", glyph: "▦" },
  { key: "jobs", label: "Jobs", glyph: "▤" },
  { key: "remotes", label: "Remotes", glyph: "⇧" },
  { key: "history", label: "History", glyph: "↺" },
];

function Sidebar() {
  return (
    <View class="shrink-0" style={{ width: 220, backgroundColor: C.sidebar, paddingHorizontal: 16, paddingVertical: 20, gap: 24 }}>
      <View style={{ gap: 24 }}>
        <View class="flex-row items-center gap-2.5" style={{ paddingHorizontal: 4 }}>
          <View
            class="items-center justify-center rounded-xl"
            style={{ width: 28, height: 28, borderRadius: 12, backgroundColor: C.primary }}
          >
            <Text style={{ fontSize: 14, color: C.white }}>▣</Text>
          </View>
          <Text style={{ fontSize: 18, fontWeight: 600, letterSpacing: -0.2, color: C.wordmarkText }}>Haul</Text>
        </View>
        <View style={{ gap: 4 }}>
          <Each of={NAV} key={(n) => n.key}>
            {(n) => {
              // NSH component bodies run once: the active state must stay a signal
              // read inside bindings (computed), otherwise the highlight freezes.
              const isActive = computed(() => activeTab() === n().key);
              return (
                <Button
                  onPress={() => activeTab.set(n().key)}
                  accessibilityLabel={n().label}
                  class="flex-row items-center gap-2.5 rounded-xl px-3 py-2"
                  style={isActive() ? { backgroundColor: C.activeBg, borderRadius: 12 } : { borderRadius: 12 }}
                >
                  <View style={{ width: 4, height: 16, borderRadius: 2, backgroundColor: isActive() ? C.primary : "transparent" }} />
                  <Text style={{ fontSize: 13, color: isActive() ? C.white : C.sidebarText }}>{n().glyph}</Text>
                  <Text
                    style={{
                      fontSize: 13,
                      fontWeight: isActive() ? 600 : 400,
                      color: isActive() ? C.white : C.sidebarText,
                    }}
                  >
                    {n().label}
                  </Text>
                </Button>
              );
            }}
          </Each>
        </View>
      </View>
      <View style={{ marginTop: "auto", borderTopWidth: 1, borderTopColor: C.sidebarLine, paddingTop: 12, gap: 4, paddingHorizontal: 4 }}>
        <View class="flex-row items-center gap-2">
          <View class="shrink-0 rounded-full" style={{ width: 8, height: 8, backgroundColor: C.healthy }} />
          <Text style={{ fontSize: 12, color: C.sidebarText }}>daemon running · 30s tick</Text>
        </View>
        <Text class={mono} style={{ fontSize: 11, color: C.sidebarText, paddingLeft: 16 }}>{APP_VERSION}</Text>
      </View>
    </View>
  );
}

// ---------------------------------------------------------------------------
// Screen 2 — Dashboard
// ---------------------------------------------------------------------------

function HeroCard() {
  return (
    <View style={{ ...cardStyle, padding: 24 }}>
      <If
        when={!!heroJob()}
        else={
          <View style={{ gap: 4 }}>
            <Eyebrow text="NEXT BACKUP" />
            <Text style={{ fontSize: 18, fontWeight: 600, color: C.text }}>Nothing scheduled</Text>
            <Text style={{ fontSize: 13, color: C.muted }}>
              Every job is paused or has no next fire — resume one from Jobs.
            </Text>
          </View>
        }
      >
        <View class="flex-row flex-wrap items-center justify-between gap-4">
          <View class="flex-row flex-wrap items-center gap-6">
            <View style={{ gap: 2, paddingRight: 24, borderRightWidth: 1, borderRightColor: C.border }}>
              <Eyebrow text="NEXT BACKUP" />
              <Text class={mono} style={{ fontSize: 28, fontWeight: 600, letterSpacing: -0.5, color: C.text }}>
                {`in ${rel(heroJob() ? (heroJob() as Job).nextInMin ?? 0 : 0)}`}
              </Text>
              <Text class={mono} style={{ fontSize: 12, color: C.muted }}>
                {wallClock(heroJob() ? (heroJob() as Job).nextInMin ?? 0 : 0)}
              </Text>
            </View>
            <If when={!!heroJob()}>
              <View style={{ gap: 6, minWidth: 0, flex: 1 }}>
                <View class="flex-row flex-wrap items-center gap-2.5">
                  <Text style={{ fontSize: 18, fontWeight: 600, color: C.text }}>{(heroJob() as Job).name}</Text>
                  <EngineChip engine={(heroJob() as Job).engine} />
                  <StatusPill status={statusOf(heroJob() as Job)} />
                  <If when={(heroJob() as Job).skipNext}>
                    <Chip text="skipping next" color={C.warning} bg="#b4530914" border="#b4530933" />
                  </If>
                </View>
                <Cell
                  text={`${sourceLabel(heroJob() as Job, remotes())} → ${destLabel(heroJob() as Job, remotes())}`}
                  size={13}
                />
              </View>
            </If>
          </View>
          <If when={!!heroJob()}>
            <View class="flex-row shrink-0 items-center gap-2">
              <ButtonPrimary
                label="Run now"
                disabled={statusOf(heroJob() as Job) === "running"}
                accessibilityLabel={`Run now ${(heroJob() as Job).name}`}
                onPress={() => startRun((heroJob() as Job).id)}
              />
              <ButtonOutline
                label={(heroJob() as Job).skipNext ? "Cancel skip" : "Skip next"}
                color={(heroJob() as Job).skipNext ? C.warning : C.text}
                accessibilityLabel={(heroJob() as Job).skipNext ? `Cancel skip for ${(heroJob() as Job).name}` : `Skip next run of ${(heroJob() as Job).name}`}
                onPress={() => toggleSkipNext((heroJob() as Job).id)}
              />
            </View>
          </If>
        </View>
      </If>
    </View>
  );
}

function FleetTile(props: { label: string; value: number; color?: string }) {
  return (
    <View class="flex-1" style={{ ...cardStyle, padding: 20, gap: 4, minWidth: 150 }}>
      <Eyebrow text={props.label} />
      <Text class={mono} style={{ fontSize: 28, fontWeight: 600, color: props.color ?? C.text }}>
        {String(props.value)}
      </Text>
    </View>
  );
}

function ScheduleTable() {
  return (
    <SectionCard title="Schedule">
      <TableHeader
        cols={[
          { label: "Job", width: 160 },
          { label: "Engine", width: 86 },
          { label: "Cadence", width: 120 },
          { label: "Backup src → dst", flex: 1, minWidth: 0 },
          { label: "Next", width: 90 },
          { label: "Status", width: 140 },
          { label: "Actions", width: 48, align: "right" },
        ]}
      />
      <If when={filteredJobs().length === 0}>
        <Text style={{ padding: 20, fontSize: 13, color: C.muted }}>No jobs match this filter.</Text>
      </If>
      <Each of={filteredJobs()} key={(j) => j.id}>
        {(j) => (
          <View
            class="flex-row items-center"
            style={{ paddingHorizontal: 20, paddingVertical: 12, borderBottomWidth: 1, borderBottomColor: C.border }}
          >
            <View style={{ width: 160, minWidth: 0, paddingRight: 8 }}>
              <Text style={{ fontSize: 13, fontWeight: 600, color: C.text, numberOfLines: 1 }}>{j().name}</Text>
            </View>
            <View style={{ width: 86, paddingRight: 8 }}>
              <EngineChip engine={j().engine} />
            </View>
            <View style={{ width: 120, minWidth: 0, paddingRight: 8 }}>
              <Cell text={j().cron} />
            </View>
            <View style={{ flex: 1, minWidth: 0, paddingRight: 8 }}>
              <Cell text={`${sourceLabel(j(), remotes())} → ${destLabel(j(), remotes())}`} />
            </View>
            <View style={{ width: 90, paddingRight: 8 }}>
              <Cell text={j().paused || j().nextInMin == null ? "—" : wallClock(j().nextInMin ?? 0)} color={j().nextInMin != null && !j().paused ? C.text : C.muted} />
            </View>
            <View style={{ width: 140, paddingRight: 8, gap: 6 }}>
              <StatusPill status={statusOf(j())} />
              <If when={j().skipNext}>
                <Chip text="skipping next" color={C.warning} bg="#b4530914" border="#b4530933" />
              </If>
              <If when={statusOf(j()) === "running"}>
                <Cell text={`${elapsedOf(j().id)}s`} color={C.warning} />
              </If>
            </View>
            <View class="items-end" style={{ width: 48 }}>
              <JobMenu job={j} />
            </View>
          </View>
        )}
      </Each>
    </SectionCard>
  );
}

function ActivityRow(props: { run: () => Run }) {
  const deleted = jobDeleted(props.run().jobName);
  const runStatus = props.run().status;
  const shape = shapeOf(props.run().jobName);
  return (
    <View
      class="flex-row flex-wrap items-center gap-3"
      style={{ paddingHorizontal: 24, paddingVertical: 12, borderBottomWidth: 1, borderBottomColor: C.border }}
    >
      <View class="flex-row flex-wrap items-center gap-3" style={{ flex: 1, minWidth: 0 }}>
        <View style={{ width: 96 }}>
          <StatusPill status={runStatus === "running" ? "running" : runStatus === "failed" ? "failed" : "ok"} />
        </View>
        <Text class={mono} style={{ fontSize: 12, color: deleted ? C.eyebrow : C.muted, width: 130 }}>
          {humanWhen(props.run().ts)}
        </Text>
        <Text style={{ fontSize: 13, fontWeight: 600, color: deleted ? C.eyebrow : C.text, numberOfLines: 1 }}>
          {deleted ? "(job deleted)" : props.run().jobName}
        </Text>
        <If when={deleted}>
          <Chip text="job deleted" />
        </If>
        <If when={!!shape}>
          <View style={{ flex: 1, minWidth: 120 }}>
            <Cell text={shape} color={deleted ? C.eyebrow : C.muted} />
          </View>
        </If>
      </View>
      <View class="flex-row shrink-0 items-center gap-3">
        <Cell text={props.run().size} color={deleted ? C.eyebrow : C.muted} />
        <Cell text={props.run().duration} color={deleted ? C.eyebrow : C.muted} />
        <Chip text={props.run().trigger === "schedule" ? "schedule" : "manual"} mono color={deleted ? C.eyebrow : C.text} />
      </View>
    </View>
  );
}

function Dashboard() {
  return (
    <Page
      title="Dashboard"
      controls={
        <>
          <SearchBox value={jobSearch()} onChange={jobSearch.set} placeholder="Search jobs, paths..." label="Search jobs and paths" />
          <ButtonPrimary label="New backup job" onPress={openNewJob} />
        </>
      }
    >
      <HeroCard />
      <View class="flex-row flex-wrap gap-4">
        <FleetTile label="TOTAL JOBS" value={fleetTotal()} />
        <FleetTile label="ACTIVE" value={fleetActive()} color={C.healthy} />
        <FleetTile label="PAUSED" value={fleetPaused()} color={C.warning} />
        <FleetTile label="FAILED IN 7D" value={fleetFailed7d()} />
      </View>
      <ScheduleTable />
      <SectionCard title="Recent activity">
        <If when={runs().length === 0}>
          <Text style={{ padding: 20, fontSize: 13, color: C.muted }}>No runs recorded yet.</Text>
        </If>
        <Each of={runs().slice(0, 6)} key={(r) => r.id}>
          {(r) => <ActivityRow run={r} />}
        </Each>
      </SectionCard>
      <View class="flex-row items-center gap-2">
        <Text style={{ fontSize: 12, color: C.muted }}>ⓘ</Text>
        <Text style={{ fontSize: 12, color: C.muted }}>
          Tip: use Run now for an ad-hoc backup; Skip next skips only the next scheduled fire.
        </Text>
      </View>
    </Page>
  );
}

// ---------------------------------------------------------------------------
// Screen 3 — Jobs (table + full-width detail panel)
// ---------------------------------------------------------------------------

function JobMenu(props: { job: () => Job }) {
  return (
    <Menu
      offset={4}
      popupClass="min-w-44 rounded-lg border border-border bg-popover p-1 shadow-lg"
      trigger={
        <Button hitSlop={8} class="size-8 shrink-0 items-center justify-center rounded-lg active:bg-[#f7f7f4]">
          <Text class="text-lg leading-none" style={{ color: C.muted }}>⋯</Text>
        </Button>
      }
    >
      <MenuRow label="Run now" disabled={statusOf(props.job()) === "running"} onSelect={() => startRun(props.job().id)} />
      <MenuRow label={props.job().paused ? "Resume" : "Pause"} onSelect={() => togglePause(props.job().id)} />
      <MenuSeparator class="my-1 h-px bg-muted" />
      <MenuRow label="Edit" onSelect={() => { editing.set(props.job().id); activeTab.set("jobs"); }} />
      <MenuRow label="Clone" onSelect={() => cloneJob(props.job().id)} />
      <MenuRow label="Delete" danger onSelect={() => deleteJob(props.job().id)} />
    </Menu>
  );
}

function JobRow(props: { job: () => Job }) {
  const selected = computed(() => selectedJobId() === props.job().id);
  const j = props.job;
  return (
    <View
      onPress={() => selectedJob.set(j().id)}
      role="button"
      class="flex-row items-center active:bg-[#f7f7f4]"
      style={{
        paddingHorizontal: 20,
        paddingVertical: 12,
        borderBottomWidth: 1,
        borderBottomColor: C.border,
        backgroundColor: selected() ? C.chipBg : C.card,
      }}
    >
      <View class="flex-row items-center gap-2" style={{ width: 140, minWidth: 0, paddingRight: 8 }}>
        <StatusDot status={statusOf(j())} size={7} />
        <Text style={{ fontSize: 13, fontWeight: 600, color: C.text, numberOfLines: 1 }}>{j().name}</Text>
      </View>
      <View style={{ width: 72, paddingRight: 8 }}>
        <EngineChip engine={j().engine} />
      </View>
      <View style={{ flex: 1, minWidth: 0, paddingRight: 8 }}>
        <Cell text={`${sourceLabel(j(), remotes())} → ${destLabel(j(), remotes())}`} color={C.muted} />
      </View>
      <View style={{ width: 100, minWidth: 0, paddingRight: 8 }}>
        <Chip text={j().cron} mono />
      </View>
      <View style={{ width: 150, paddingRight: 8 }}>
        <StatusPill status={statusOf(j())} />
      </View>
      <View style={{ width: 140, minWidth: 0, paddingRight: 8 }}>
        <If when={statusOf(j()) === "running"}>
          <Cell text={`running… ${elapsedOf(j().id)}s`} color={C.warning} />
        </If>
        <If when={statusOf(j()) !== "running"}>
          <Cell
            text={`${relTime(j().lastTs)} · ${j().health === "failed" ? "failed" : j().health === "ok" ? "ok" : "never"}`}
            color={j().health === "failed" ? C.danger : C.muted}
          />
        </If>
      </View>
      <View class="flex-row items-center gap-1.5" style={{ width: 200, justifyContent: "flex-end" }}>
        <ButtonOutline label="Run now" disabled={statusOf(j()) === "running"} accessibilityLabel={`Run now ${j().name}`} onPress={() => startRun(j().id)} />
        <ButtonOutline
          label="Edit"
          accessibilityLabel={`Edit ${j().name}`}
          onPress={() => {
            selectedJob.set(j().id);
            detailTab.set("edit");
          }}
        />
        <ButtonOutline
          label={j().paused ? "Resume" : "Pause"}
          accessibilityLabel={`${j().paused ? "Resume" : "Pause"} ${j().name}`}
          onPress={() => togglePause(j().id)}
        />
        <JobMenu job={j} />
      </View>
    </View>
  );
}

// The selected job for the detail panel: the clicked row, else the first visible.
const selectedJobId = computed(() => {
  const sel = selectedJob();
  if (sel && jobs().some((j) => j.id === sel)) return sel;
  return filteredJobs()[0]?.id ?? null;
});

function DetailField(props: { label: string; children?: JSX.Element }) {
  return (
    <View style={{ gap: 4, minWidth: 200 }}>
      <Text style={{ ...eyebrowStyle, textTransform: "uppercase", marginBottom: 2 }}>{props.label}</Text>
      {props.children}
    </View>
  );
}

function JobsDetailPanel(props: { job: () => Job }) {
  const j = props.job;
  const isEdit = computed(() => detailTab() === "edit");
  const edit = computed(() => detailEdits()[j().id]);
  const srcValue = computed(() => edit()?.src ?? sourceLabel(j(), remotes()));
  const dstValue = computed(() => edit()?.dst ?? destLabel(j(), remotes()));
  const setSrc = (v: string) =>
    detailEdits.update((m) => ({ ...m, [j().id]: { src: v, dst: edit()?.dst ?? destLabel(j(), remotes()) } }));
  const setDst = (v: string) =>
    detailEdits.update((m) => ({ ...m, [j().id]: { src: edit()?.src ?? sourceLabel(j(), remotes()), dst: v } }));
  const includes = j().includes.split(",").map((s) => s.trim()).filter(Boolean);
  const excludes = j().excludes.split(",").map((s) => s.trim()).filter(Boolean);
  const retention =
    j().engine === "restic"
      ? `${j().retention.daily} daily / ${j().retention.weekly} weekly / ${j().retention.monthly} monthly`
      : "—";

  return (
    <View style={{ ...cardStyle, padding: 20, gap: 14 }}>
      <View
        class="flex-row items-center justify-between gap-3"
        style={{ borderBottomWidth: 1, borderBottomColor: C.border, paddingBottom: 10 }}
      >
        <View class="flex-row items-center gap-2.5">
          <StatusDot status={statusOf(j())} size={8} />
          <Text style={{ fontSize: 14, fontWeight: 600, color: C.text }}>{j().name}</Text>
          <EngineChip engine={j().engine} />
        </View>
        <If when={j().skipNext}>
          <Chip text="skipping next" color={C.warning} bg="#b4530914" border="#b4530933" />
        </If>
      </View>

      <View
        class="flex-row p-1 rounded-xl"
        style={{ backgroundColor: C.canvas, borderColor: C.border, borderWidth: 1, borderRadius: 12 }}
      >
        <Button
          class="flex-1 items-center rounded-lg py-1.5"
          style={isEdit() ? {} : { backgroundColor: "#0f766e1a", borderRadius: 10 }}
          accessibilityLabel="Details tab"
          onPress={() => detailTab.set("details")}
        >
          <Text style={{ fontSize: 12, fontWeight: isEdit() ? 500 : 600, color: isEdit() ? C.muted : C.primary }}>Details</Text>
        </Button>
        <Button
          class="flex-1 items-center rounded-lg py-1.5"
          style={isEdit() ? { backgroundColor: "#0f766e1a", borderRadius: 10 } : {}}
          accessibilityLabel="Edit tab"
          onPress={() => detailTab.set("edit")}
        >
          <Text style={{ fontSize: 12, fontWeight: isEdit() ? 600 : 500, color: isEdit() ? C.primary : C.muted }}>Edit</Text>
        </Button>
      </View>

      <Text style={{ fontSize: 12, color: C.eyebrow }}>Loaded from selected job</Text>

      <View class="flex-row flex-wrap" style={{ gap: 16, columnGap: 24 }}>
        <View style={{ width: "47%", minWidth: 240 }}>
          <DetailField label="Source">
            <If
              when={isEdit()}
              else={<Cell text={srcValue()} color={C.text} size={13} />}
            >
              <Input
                value={srcValue()}
                onChange={({ value }) => setSrc(value)}
                accessibilityLabel={`Source path for ${j().name}`}
                autoCorrect={false}
                autoCapitalize="none"
                class={mono}
                style={inputStyle}
              />
            </If>
          </DetailField>
        </View>
        <View style={{ width: "47%", minWidth: 240 }}>
          <DetailField label="Destination">
            <If
              when={isEdit()}
              else={<Cell text={dstValue()} color={C.text} size={13} />}
            >
              <Input
                value={dstValue()}
                onChange={({ value }) => setDst(value)}
                accessibilityLabel={`Destination path for ${j().name}`}
                autoCorrect={false}
                autoCapitalize="none"
                class={mono}
                style={inputStyle}
              />
            </If>
          </DetailField>
        </View>
        <View style={{ width: "47%", minWidth: 240 }}>
          <DetailField label="Schedule">
            <View
              class="flex-row items-center justify-between rounded-xl"
              style={{ backgroundColor: C.canvas, borderColor: C.border, borderWidth: 1, borderRadius: 10, paddingHorizontal: 10, paddingVertical: 6 }}
            >
              <Cell text={j().cron} color={C.text} />
              <Text style={{ fontSize: 12, color: C.muted }}>{cronHuman(j().cron)}</Text>
            </View>
          </DetailField>
        </View>
        <View style={{ width: "47%", minWidth: 240 }}>
          <DetailField label="Includes / Excludes">
            <View class="flex-row flex-wrap gap-1.5">
              <Each of={includes} key={(s: string, i: number) => `i${i}-${s}`}>
                {(s) => <Chip text={`+ ${s()}`} mono color={C.healthy} bg="#15803d14" border="#15803d33" />}
              </Each>
              <Each of={excludes} key={(s: string, i: number) => `e${i}-${s}`}>
                {(s) => <Chip text={`- ${s()}`} mono />}
              </Each>
              <If when={includes.length === 0 && excludes.length === 0}>
                <Text style={{ fontSize: 12, color: C.muted }}>none</Text>
              </If>
            </View>
          </DetailField>
        </View>
        <View style={{ width: "47%", minWidth: 240 }}>
          <DetailField label="Retention">
            <Text style={{ fontSize: 13, color: C.text }}>{retention}</Text>
          </DetailField>
        </View>
      </View>

      <If when={isEdit()}>
        <View
          class="flex-row justify-end gap-2"
          style={{ borderTopWidth: 1, borderTopColor: C.border, paddingTop: 12 }}
        >
          <ButtonOutline
            label="Cancel"
            onPress={() => {
              detailEdits.update((m) => {
                const next = { ...m };
                delete next[j().id];
                return next;
              });
              detailTab.set("details");
            }}
          />
          <ButtonPrimary label="Save changes" onPress={() => saveDetailPaths(j())} />
        </View>
      </If>
    </View>
  );
}

function JobsList() {
  return (
    <Page
      title="Jobs"
      controls={
        <>
          <SearchBox value={jobSearch()} onChange={jobSearch.set} placeholder="Search jobs or paths..." label="Search jobs" />
          <Pick
            items={JOB_STATUS_ITEMS}
            value={jobFilter()}
            onChange={jobFilter.set}
            label={JOB_STATUS_ITEMS.find((i) => i.value === jobFilter())?.title ?? "All statuses"}
          />
          <ButtonPrimary label="New backup job" onPress={() => editing.set("new")} />
        </>
      }
    >
      <SectionCard>
        <TableHeader
          cols={[
            { label: "Job", width: 140 },
            { label: "Engine", width: 72 },
            { label: "Source → destination", flex: 1, minWidth: 0 },
            { label: "Cadence", width: 100 },
            { label: "Status", width: 150 },
            { label: "Last run", width: 140 },
            { label: "Actions", width: 200, align: "right" },
          ]}
        />
        <If when={filteredJobs().length === 0}>
          <Text style={{ padding: 20, fontSize: 13, color: C.muted }}>No jobs match this filter.</Text>
        </If>
        <Each of={filteredJobs()} key={(j) => j.id}>
          {(j) => <JobRow job={j} />}
        </Each>
      </SectionCard>

      <If when={!!selectedJobId()}>
        <JobsDetailPanel job={() => jobs().find((x) => x.id === (selectedJobId() as string)) as Job} />
      </If>
    </Page>
  );
}

// ---------------------------------------------------------------------------
// Job editor (full form — reached from the ⋯ menu / New backup job)
// ---------------------------------------------------------------------------

function Editor() {
  const id = editing() as string;
  const initial = id === "new" ? null : (jobs().find((j) => j.id === id) ?? null);
  const initialDest = initial
    ? {
        type: initial.dest.type,
        remote: initial.dest.type === "ssh" ? initial.dest.remote : "",
        path: initial.dest.path,
      }
    : { type: "ssh" as const, remote: "", path: "" };

  const name = signal(initial?.name ?? "");
  const engine = signal<Engine>(initial?.engine ?? "restic");
  const sourceType = signal<"local" | "ssh">(initial?.source.type === "ssh" ? "ssh" : "local");
  const sourceRemote = signal(initial?.source.type === "ssh" ? initial.source.remote : "");
  const sourcePath = signal(initial?.source.type === "ssh" ? initial.source.path : (initial?.source.type === "local" ? initial.source.path : ""));
  const destType = signal<"local" | "ssh">(initialDest.type);
  const remoteId = signal(initialDest.remote || remotes()[0]?.id || "");
  const destPath = signal(initialDest.path);
  const includes = signal(initial?.includes ?? "");
  const excludes = signal(initial?.excludes ?? "");
  const cron = signal(initial?.cron ?? "0 */6 * * *");
  const preset = signal(
    initial ? (PRESETS.find((p) => p.key !== "custom" && p.cron === initial.cron)?.key ?? "custom") : "daily3",
  );
  const keepDaily = signal(String(initial?.retention.daily ?? 7));
  const keepWeekly = signal(String(initial?.retention.weekly ?? 4));
  const keepMonthly = signal(String(initial?.retention.monthly ?? 6));
  const arch = signal(initial?.rsync.archive ?? true);
  const del = signal(initial?.rsync.del ?? false);
  const comp = signal(initial?.rsync.compress ?? true);
  const bw = signal(initial?.rsync.bw ?? "");
  const attempted = signal(false);

  const invalid = computed(() => {
    if (!name().trim() || !destPath().trim()) return true;
    // engine lock: restic always source local; rsync/zip may pull over ssh
    if (sourceType() === "ssh" && (engine() === "rsync" || engine() === "zip")) {
      return !sourcePath().trim() || !sourceRemote();
    }
    return !sourcePath().trim();
  });
  const cronOk = computed(() => CRON_RE.test(cron().trim()));
  const scheduleChip = computed(() => {
    const p = PRESETS.find((x) => x.key === preset());
    return p && p.key !== "custom" ? p.chip : cron().trim();
  });
  const remoteItems = computed(() => remotes().map((r) => ({ value: r.id, title: r.alias })));
  const remoteTitle = () => remotes().find((r) => r.id === remoteId())?.alias ?? "pick a remote";

  const save = async () => {
    if (invalid()) {
      attempted.set(true);
      return;
    }
    const p = PRESETS.find((x) => x.key === preset());
    const cronValue = p && p.key !== "custom" ? p.cron : cron().trim();
    const job: Job = {
      id: id === "new" ? name().trim() : id,
      name: name().trim(),
      engine: engine(),
      source:
        (engine() === "rsync" || engine() === "zip") && sourceType() === "ssh"
          ? { type: "ssh", remote: sourceRemote(), path: sourcePath().trim() }
          : { type: "local", path: sourcePath().trim() },
      dest:
        destType() === "ssh"
          ? { type: "ssh", remote: remoteId(), path: destPath().trim() }
          : { type: "local", path: destPath().trim() },
      includes: includes().split(",").map((s) => s.trim()).filter(Boolean).join(", "),
      excludes: excludes().split(",").map((s) => s.trim()).filter(Boolean).join(", "),
      chip: scheduleChip(),
      cron: cronValue,
      paused: initial?.paused ?? false,
      skipNext: initial?.skipNext ?? false,
      health: initial?.health ?? "unknown",
      lastTs: initial?.lastTs ?? "",
      nextInMin: initial?.nextInMin ?? null,
      retention: {
        daily: toInt(keepDaily(), 7),
        weekly: toInt(keepWeekly(), 4),
        monthly: toInt(keepMonthly(), 6),
      },
      rsync: { archive: arch(), del: del(), compress: comp(), bw: bw().trim() },
      zipPasswordRef: initial?.zipPasswordRef,
    };
    const res =
      id === "new"
        ? await haulRun(["jobs", "add", "--toml", jobToml(job)])
        : await haulRun(["jobs", "set", id, "--toml", jobToml(job)]);
    if (res.code !== 0) {
      toast(firstLine(res.stderr) || `save failed · exit ${res.code}`);
      return;
    }
    await refreshAll();
    editing.set(null);
    toast("Job saved");
  };

  return (
    <Page title={id === "new" ? "New backup job" : `Edit ${initial?.name ?? ""}`}>
      <Card title="Job">
        <Field label="Name">
          <Input
            value={name()}
            onChange={({ value }) => name.set(value)}
            placeholder="photos-mirror"
            autoCorrect={false}
            autoCapitalize="none"
            style={inputStyle}
          />
        </Field>
        <Field label="Engine">
          <View class="flex-row gap-2">
            <Button
              selected={engine() === "restic"}
              onPress={() => engine.set("restic")}
              class="flex-1 items-center rounded-[10px] border border-border px-3 py-2 selected:border-primary/60 selected:bg-primary/10"
            >
              <Text class={`font-mono ${engine() === "restic" ? "text-primary" : "text-muted-foreground"}`} style={{ fontSize: 13, fontWeight: 500 }}>restic</Text>
            </Button>
            <Button
              selected={engine() === "rsync"}
              onPress={() => engine.set("rsync")}
              class="flex-1 items-center rounded-[10px] border border-border px-3 py-2 selected:border-primary/60 selected:bg-primary/10"
            >
              <Text class={`font-mono ${engine() === "rsync" ? "text-primary" : "text-muted-foreground"}`} style={{ fontSize: 13, fontWeight: 500 }}>rsync</Text>
            </Button>
            <Button
              selected={engine() === "zip"}
              onPress={() => engine.set("zip")}
              class="flex-1 items-center rounded-[10px] border border-border px-3 py-2 selected:border-primary/60 selected:bg-primary/10"
            >
              <Text class={`font-mono ${engine() === "zip" ? "text-primary" : "text-muted-foreground"}`} style={{ fontSize: 13, fontWeight: 500 }}>zip</Text>
            </Button>
          </View>
        </Field>
        <Field label={engine() === "rsync" || engine() === "zip" ? "Source type" : "Source type (restic only · locked to local)"}>
          <If
            when={engine() === "rsync" || engine() === "zip"}
            else={
              <View class="flex-row items-center rounded-[10px] px-3 py-2" style={{ backgroundColor: C.canvas, borderColor: C.border, borderWidth: 1, borderRadius: 10 }}>
                <Text style={{ fontSize: 13, color: C.muted }}>Local path · restic only</Text>
              </View>
            }
          >
            <Pick
              items={SOURCE_TYPES}
              value={sourceType()}
              onChange={(v) => sourceType.set(v as "local" | "ssh")}
              label={sourceType() === "ssh" ? "SSH remote (pull)" : "Local path"}
            />
          </If>
        </Field>
        <If when={(engine() === "rsync" || engine() === "zip") && sourceType() === "ssh"}>
          <Field label="Source remote">
            <Pick items={remoteItems()} value={sourceRemote()} onChange={(v) => sourceRemote.set(v)} label={remotes().find((r) => r.id === sourceRemote())?.alias ?? "pick a remote"} />
          </Field>
        </If>
        <Field label={(engine() === "rsync" || engine() === "zip") && sourceType() === "ssh" ? "Path on source remote" : "Source path"}>
          <Input
            value={sourcePath()}
            onChange={({ value }) => sourcePath.set(value)}
            placeholder={engine() === "rsync" && sourceType() === "ssh" ? "/volume1/photos" : "/data/photos"}
            autoCorrect={false}
            autoCapitalize="none"
            class={mono}
            style={inputStyle}
          />
        </Field>
      </Card>

      <Card title="Destination">
        <Field label="Destination type">
          <Pick items={DEST_TYPES} value={destType()} onChange={(v) => destType.set(v as "local" | "ssh")} label={destType() === "ssh" ? "SSH remote" : "Local path"} />
        </Field>
        <If when={destType() === "ssh"}>
          <Field label="Remote">
            <Pick items={remoteItems()} value={remoteId()} onChange={(v) => remoteId.set(v)} label={remoteTitle()} />
          </Field>
        </If>
        <Field label={destType() === "ssh" ? "Path on remote" : "Destination path"}>
          <Input
            value={destPath()}
            onChange={({ value }) => destPath.set(value)}
            placeholder={destType() === "ssh" ? "/srv/repo" : "/mnt/nas-usb/photos"}
            autoCorrect={false}
            autoCapitalize="none"
            class={mono}
            style={inputStyle}
          />
        </Field>
      </Card>

      <Card title="Filters">
        <Field label="Includes (comma-separated)">
          <Input
            value={includes()}
            onChange={({ value }) => includes.set(value)}
            placeholder="*.png, raw/"
            autoCorrect={false}
            autoCapitalize="none"
            class={mono}
            style={inputStyle}
          />
        </Field>
        <Field label="Excludes (comma-separated)">
          <Input
            value={excludes()}
            onChange={({ value }) => excludes.set(value)}
            placeholder="node_modules, .venv"
            autoCorrect={false}
            autoCapitalize="none"
            class={mono}
            style={inputStyle}
          />
        </Field>
      </Card>

      <Card title="Schedule">
        <View class="flex-row flex-wrap gap-2">
          <Each of={PRESETS} key={(p) => p.key}>
            {(p) => (
              <Button
                selected={preset() === p().key}
                onPress={() => preset.set(p().key)}
                class="rounded-full border border-border px-3 py-1.5 selected:border-primary/60 selected:bg-primary/10"
              >
                <Text class={`font-mono ${preset() === p().key ? "text-primary" : "text-muted-foreground"}`} style={{ fontSize: 12 }}>{p().label}</Text>
              </Button>
            )}
          </Each>
        </View>
        <If when={preset() === "custom"}>
          <Field label="Cron expression">
            <Input
              value={cron()}
              onChange={({ value }) => cron.set(value)}
              placeholder="0 */6 * * *"
              autoCorrect={false}
              autoCapitalize="none"
              class={mono}
              style={inputStyle}
            />
            <Text class={mono} style={{ fontSize: 11, color: cronOk() ? C.muted : C.danger }}>
              {cronOk() ? "cron ok" : "5 space-separated fields · e.g. 0 */6 * * *"}
            </Text>
          </Field>
        </If>
        <Text class={mono} style={{ fontSize: 11, color: C.muted }}>{`chip: ${scheduleChip() || "—"}`}</Text>
      </Card>

      <If when={engine() === "restic"}>
        <Card title="Retention">
          <View class="flex-row gap-2">
            <View class="flex-1" style={{ gap: 4 }}>
              <Text class={mono} style={{ fontSize: 11, color: C.muted }}>keep daily</Text>
              <Input
                value={keepDaily()}
                onChange={({ value }) => keepDaily.set(value)}
                keyboardType="number-pad"
                class={mono}
                style={inputStyle}
              />
            </View>
            <View class="flex-1" style={{ gap: 4 }}>
              <Text class={mono} style={{ fontSize: 11, color: C.muted }}>keep weekly</Text>
              <Input
                value={keepWeekly()}
                onChange={({ value }) => keepWeekly.set(value)}
                keyboardType="number-pad"
                class={mono}
                style={inputStyle}
              />
            </View>
            <View class="flex-1" style={{ gap: 4 }}>
              <Text class={mono} style={{ fontSize: 11, color: C.muted }}>keep monthly</Text>
              <Input
                value={keepMonthly()}
                onChange={({ value }) => keepMonthly.set(value)}
                keyboardType="number-pad"
                class={mono}
                style={inputStyle}
              />
            </View>
          </View>
        </Card>
      </If>

      <If when={engine() === "rsync"}>
        <Card title="Transfer options">
          <SwitchRow label="--archive" checked={arch()} onChange={arch.set} />
          <SwitchRow label="--delete" checked={del()} onChange={del.set} />
          <SwitchRow label="--compress" checked={comp()} onChange={comp.set} />
          <Field label="Bandwidth limit (KB/s · empty = unlimited)">
            <Input
              value={bw()}
              onChange={({ value }) => bw.set(value)}
              keyboardType="number-pad"
              placeholder="unlimited"
              class={mono}
              style={inputStyle}
            />
          </Field>
        </Card>
      </If>

      <If when={attempted() && invalid()}>
        <Text style={{ fontSize: 12, color: C.danger }}>Name, source and destination are required.</Text>
      </If>

      <View class="flex-row justify-end gap-2">
        <ButtonOutline label="Cancel" onPress={() => editing.set(null)} />
        <ButtonPrimary label="Save" onPress={save} />
      </View>
    </Page>
  );
}

const DEST_TYPES = [
  { value: "local", title: "Local path" },
  { value: "ssh", title: "SSH remote" },
];

// Source types: ssh (pull) is selectable for engine = rsync or zip (zip packs on the remote, then uploads).
const SOURCE_TYPES = [
  { value: "local", title: "Local path" },
  { value: "ssh", title: "SSH remote (pull)" },
];

function Jobs() {
  return (
    <If when={editing() === null} else={<Editor />}>
      <JobsList />
    </If>
  );
}

// ---------------------------------------------------------------------------
// Screen 4 — Remotes + remote editor modal
// ---------------------------------------------------------------------------

function RemoteMenu(props: { remote: () => Remote }) {
  return (
    <Menu
      offset={4}
      popupClass="min-w-44 rounded-lg border border-border bg-popover p-1 shadow-lg"
      trigger={
        <Button hitSlop={8} class="size-8 shrink-0 items-center justify-center rounded-lg active:bg-[#f7f7f4]">
          <Text class="text-lg leading-none" style={{ color: C.muted }}>⋯</Text>
        </Button>
      }
    >
      <MenuRow label="Edit" onSelect={() => {
        editRemoteId.set(props.remote().id);
        addRemoteOpen.set(true);
      }} />
      <MenuRow
        label="Test connection"
        disabled={testingRemote() === props.remote().id}
        onSelect={() => testRemote(props.remote().id)}
      />
      <MenuRow label="Delete" danger onSelect={() => confirmDeleteRemote(props.remote().id)} />
    </Menu>
  );
}

function RemoteCard(props: { remote: () => Remote }) {
  const r = props.remote;
  return (
    <View style={{ ...cardStyle, padding: 20 }}>
      <View class="flex-row items-start justify-between gap-3">
        <View style={{ gap: 6, minWidth: 0, flex: 1 }}>
          <View class="flex-row flex-wrap items-center gap-2">
            <Text style={{ fontSize: 14, fontWeight: 600, color: C.text }}>{r().alias}</Text>
            <AuthChip auth={r().auth} />
            <If when={r().passwordSet}>
              <Text class={mono} style={{ fontSize: 10, color: C.muted }}>● password set</Text>
            </If>
          </View>
          <Cell text={`${r().user}@${r().host}:${r().port}`} size={12} />
          <If when={!!r().keyPath}>
            <Cell text={`key · ${r().keyPath}`} size={12} />
          </If>
          <If when={!!lastChecks()[r().id]}>
            <View style={{ marginTop: 4 }}>
              <CheckChips summary={lastChecks()[r().id]} />
            </View>
          </If>
          <If when={testingRemote() === r().id}>
            <View class="mt-0.5 flex-row items-center gap-2">
              <Spinner />
              <Text class={mono} style={{ fontSize: 11, color: C.muted }}>testing connection…</Text>
            </View>
          </If>
        </View>
        <RemoteMenu remote={r} />
      </View>
    </View>
  );
}

// Auth method chip — uppercase mono chip per the mockup.
function AuthChip(props: { auth: "key" | "password" }) {
  return (
    <View
      class="shrink-0 rounded-lg"
      style={{
        backgroundColor: C.canvas,
        borderColor: C.border,
        borderWidth: 1,
        paddingHorizontal: 8,
        paddingVertical: 1,
      }}
    >
      <Text class={mono} style={{ fontSize: 10, fontWeight: 600, letterSpacing: 0.4, color: C.muted, textTransform: "uppercase" }}>
        {props.auth === "key" ? "ssh key" : "password"}
      </Text>
    </View>
  );
}

// Remote dialog — add and full edit, per the Stitch remote-editor mockup.
// The password field is write-only (masked): blank in edit mode = unchanged;
// typed = overwrite. It is sent to `remotes ... --password-stdin` via the
// child's stdin (never argv, never a log); no secret is ever read back.
function RemoteDialog() {
  const editId = editRemoteId();
  const initial = editId ? (remotes().find((r) => r.id === editId) ?? null) : null;
  const alias = signal(initial?.id ?? "");
  const host = signal(initial?.host ?? "");
  const port = signal(initial ? String(initial.port) : "22");
  const user = signal(initial?.user ?? "");
  const keyPath = signal(initial?.keyPath ?? (initial ? "" : "~/.ssh/id_ed25519"));
  const auth = signal<"key" | "password">(initial?.auth ?? "key");
  const password = signal(""); // write-only: never prefilled, never shown back
  const attempted = signal(false);
  const saving = signal(false);

  const invalid = computed(() => !alias().trim() || !host().trim());
  // id of the remote being edited ("" in add mode) — keeps narrowing simple in JSX
  const probeId = computed(() => initial?.id ?? "");

  const reset = () => {
    attempted.set(false);
    password.set("");
  };

  const close = () => {
    addRemoteOpen.set(false);
    editRemoteId.set(null);
  };

  const save = async () => {
    if (invalid()) {
      attempted.set(true);
      return;
    }
    saving.set(true);
    const pwValue = password(); // sent to the child's stdin verbatim
    const name = alias().trim();
    let args: string[];
    if (initial === null) {
      args = [
        "remotes", "add",
        "--name", name,
        "--host", host().trim(),
        "--port", String(toInt(port(), 22)),
        "--user", user().trim() || "root",
        "--auth", auth(),
      ];
      if (keyPath().trim()) args = [...args, "--key", keyPath().trim()];
    } else {
      args = [
        "remotes", "edit", initial.id,
        "--host", host().trim(),
        "--port", String(toInt(port(), 22)),
        "--user", user().trim() || "root",
        "--auth", auth(),
      ];
      if (name !== initial.id) args = [...args, "--new-name", name];
      if (keyPath().trim() !== initial.keyPath) args = [...args, "--key", keyPath().trim()];
    }
    const res = pwValue
      ? await haulRunWithStdin([...args, "--password-stdin"], `${pwValue}\n`)
      : await haulRun(args);
    saving.set(false);
    if (res.code !== 0) {
      toast(firstLine(res.stderr) || `save failed · exit ${res.code}`);
      return;
    }
    await refreshAll();
    close();
    const warnings = firstLine(res.stderr);
    if (warnings) {
      toast(`Saved ${name} · ${warnings}`);
    } else {
      toast(initial === null ? `Added ${name}` : `Saved ${name}`);
    }
  };

  return (
    <Dialog
      open={addRemoteOpen()}
      animation="fade"
      onOpenChange={({ open }) => {
        addRemoteOpen.set(open);
        if (open) reset();
        if (!open) close();
      }}
      backdropClass="bg-black/40"
      class="m-auto gap-4"
      style={{
        width: 600,
        maxWidth: "92%",
        backgroundColor: C.card,
        borderColor: C.border,
        borderWidth: 1,
        borderRadius: 12,
        padding: 24,
        boxShadow: "0 12px 32px rgba(20,22,28,0.18)",
      }}
      accessibilityLabel={initial === null ? "Add remote" : `Edit remote — ${initial.id}`}
    >
      <View style={{ gap: 4 }}>
        <Text style={{ fontSize: 18, fontWeight: 600, color: C.text }}>
          {initial === null ? "Add remote" : `Edit remote — ${initial.id}`}
        </Text>
        <Text style={{ fontSize: 13, color: C.muted }}>
          SSH connection used by backup jobs. Credentials are stored in an encrypted vault.
        </Text>
      </View>
      <Scroll style={{ maxHeight: 420 }}>
        <View style={{ gap: 14 }}>
          <View class="flex-row gap-3">
            <View class="flex-1">
              <Field label="Name">
                <Input value={alias()} onChange={({ value }) => alias.set(value)} placeholder="nas" autoCorrect={false} autoCapitalize="none" style={inputStyle} />
              </Field>
            </View>
            <View class="flex-1">
              <Field label="Host">
                <Input value={host()} onChange={({ value }) => host.set(value)} placeholder="192.168.8.10" autoCorrect={false} autoCapitalize="none" class={mono} style={inputStyle} />
              </Field>
            </View>
          </View>
          <View class="flex-row gap-3">
            <View style={{ width: 100 }}>
              <Field label="Port">
                <Input value={port()} onChange={({ value }) => port.set(value)} keyboardType="number-pad" class={mono} style={inputStyle} />
              </Field>
            </View>
            <View class="flex-1">
              <Field label="User">
                <Input value={user()} onChange={({ value }) => user.set(value)} placeholder="leilei" autoCorrect={false} autoCapitalize="none" class={mono} style={inputStyle} />
              </Field>
            </View>
          </View>
          <Field label="Auth method">
            <View
              class="flex-row self-start rounded-xl p-1"
              style={{ backgroundColor: C.canvas, borderColor: C.border, borderWidth: 1, borderRadius: 12 }}
            >
              <Button
                class="rounded-lg px-4 py-1.5"
                style={auth() === "key" ? { backgroundColor: C.primary, borderRadius: 10 } : {}}
                accessibilityLabel="SSH key auth"
                onPress={() => auth.set("key")}
              >
                <Text style={{ fontSize: 12, fontWeight: 500, color: auth() === "key" ? C.white : C.muted }}>SSH key</Text>
              </Button>
              <Button
                class="rounded-lg px-4 py-1.5"
                style={auth() === "password" ? { backgroundColor: C.primary, borderRadius: 10 } : {}}
                accessibilityLabel="Password auth"
                onPress={() => auth.set("password")}
              >
                <Text style={{ fontSize: 12, fontWeight: 500, color: auth() === "password" ? C.white : C.muted }}>Password</Text>
              </Button>
            </View>
          </Field>
          <If when={auth() === "key"}>
            <Field label="SSH key path">
              <Input value={keyPath()} onChange={({ value }) => keyPath.set(value)} autoCorrect={false} autoCapitalize="none" class={mono} style={inputStyle} />
            </Field>
          </If>
          <Field label="Password (write-only)">
            <Input
              value={password()}
              onChange={({ value }) => password.set(value)}
              placeholder={initial?.passwordSet ? "Leave blank to keep the stored password" : "type to set"}
              masked={true}
              autoCorrect={false}
              autoCapitalize="none"
              style={inputStyle}
            />
            <Text style={{ fontSize: 12, color: C.muted }}>
              A new password overwrites the stored one. Values are never read back.
            </Text>
          </Field>
          <If when={!!probeId()}>
            <View
              class="flex-row flex-wrap items-center justify-between gap-3 rounded-xl"
              style={{ backgroundColor: C.canvas, borderColor: C.border, borderWidth: 1, borderRadius: 12, padding: 12 }}
            >
              <View class="flex-row flex-wrap items-center gap-2">
                <If when={!!lastChecks()[probeId()]}>
                  <CheckChips summary={lastChecks()[probeId()]} />
                </If>
                <If when={testingRemote() === probeId()}>
                  <View class="flex-row items-center gap-2">
                    <Spinner />
                    <Text class={mono} style={{ fontSize: 11, color: C.muted }}>testing…</Text>
                  </View>
                </If>
              </View>
              <ButtonOutline
                label="Test connection"
                disabled={testingRemote() === probeId()}
                onPress={() => testRemote(probeId())}
              />
            </View>
          </If>
          <If when={attempted() && invalid()}>
            <Text style={{ fontSize: 12, color: C.danger }}>Name and host are required.</Text>
          </If>
        </View>
      </Scroll>
      <View
        class="flex-row flex-wrap items-center justify-between gap-3"
        style={{ borderTopWidth: 1, borderTopColor: C.border, paddingTop: 12 }}
      >
        <Text style={{ fontSize: 12, color: C.muted }}>Stored in age-encrypted vault</Text>
        <View class="flex-row items-center gap-2">
          <ButtonOutline label="Cancel" onPress={close} />
          <ButtonPrimary label={saving() ? "Saving…" : "Save changes"} disabled={saving()} onPress={save} />
        </View>
      </View>
    </Dialog>
  );
}

function Remotes() {
  return (
    <Page
      title="Remotes"
      controls={<ButtonPrimary label="Add remote" onPress={() => addRemoteOpen.set(true)} />}
    >
      <If when={remotes().length === 0}>
        <Text style={{ paddingVertical: 24, textAlign: "center", fontSize: 13, color: C.muted }}>
          No remotes yet — add one to back up over SSH.
        </Text>
      </If>
      <Each of={remotes()} key={(r) => r.id}>
        {(r) => <RemoteCard remote={r} />}
      </Each>
      <If when={addRemoteOpen()}>
        <RemoteDialog />
      </If>
    </Page>
  );
}

// ---------------------------------------------------------------------------
// Screen 5 — History
// ---------------------------------------------------------------------------

function HistoryRow(props: { run: () => Run }) {
  const r = props.run;
  const deleted = jobDeleted(r().jobName);
  const shape = shapeOf(r().jobName);
  const dim = deleted ? C.eyebrow : C.muted;
  return (
    <View
      class="flex-row items-center"
      style={{ paddingHorizontal: 20, paddingVertical: 12, borderBottomWidth: 1, borderBottomColor: C.border }}
    >
      <View style={{ width: 110, paddingRight: 8 }}>
        <StatusPill status={r().status === "running" ? "running" : r().status === "failed" ? "failed" : "ok"} />
      </View>
      <View class="flex-row flex-wrap items-center gap-1.5" style={{ width: 170, minWidth: 0, paddingRight: 8 }}>
        <Text style={{ fontSize: 13, fontWeight: 600, color: deleted ? C.eyebrow : C.text, numberOfLines: 1 }}>
          {deleted ? "(job deleted)" : r().jobName}
        </Text>
        <If when={deleted}>
          <Chip text="job deleted" />
        </If>
      </View>
      <View style={{ width: 140, paddingRight: 8 }}>
        <Cell text={humanWhen(r().ts)} color={dim} />
      </View>
      <View style={{ flex: 1, minWidth: 0, paddingRight: 8 }}>
        <Cell text={shape || "—"} color={dim} />
      </View>
      <View style={{ width: 90, paddingRight: 8 }}>
        <Cell text={r().size} color={deleted ? C.eyebrow : C.text} align="right" />
      </View>
      <View style={{ width: 90, paddingRight: 8 }}>
        <Cell text={r().duration} color={dim} align="right" />
      </View>
      <View class="flex-row flex-wrap items-center gap-2" style={{ width: 150, minWidth: 0 }}>
        <Chip text={r().trigger === "schedule" ? "schedule" : "manual"} mono color={deleted ? C.eyebrow : C.text} />
        <If when={!!r().error}>
          <Text class={mono} style={{ fontSize: 11, color: C.danger, numberOfLines: 1 }}>{r().error}</Text>
        </If>
      </View>
    </View>
  );
}

function SummaryTile(props: { label: string; value: string; color?: string; glyph?: string }) {
  return (
    <View
      class="flex-1 flex-row items-center justify-between rounded-xl"
      style={{ ...cardStyle, paddingHorizontal: 20, paddingVertical: 12, minWidth: 170 }}
    >
      <View class="flex-row items-center gap-1.5">
        <If when={!!props.glyph}>
          <Text style={{ fontSize: 13, color: props.color ?? C.muted }}>{props.glyph}</Text>
        </If>
        <Text style={{ fontSize: 12, color: C.muted }}>{props.label}</Text>
      </View>
      <Text style={{ fontSize: 14, fontWeight: 600, color: props.color ?? C.text }}>{props.value}</Text>
    </View>
  );
}

function History() {
  return (
    <Page
      title="History"
      controls={
        <>
          <SearchBox value={historySearch()} onChange={historySearch.set} placeholder="Search runs, jobs, paths..." label="Search runs" />
          <Pick
            items={RUN_STATUS_ITEMS}
            value={historyStatus()}
            onChange={(v) => {
              historyStatus.set(v);
              historyPage.set(0);
            }}
            label={RUN_STATUS_ITEMS.find((i) => i.value === historyStatus())?.title ?? "All results"}
          />
          <Pick
            items={HISTORY_RANGES}
            value={historyRange()}
            onChange={(v) => {
              historyRange.set(v);
              historyPage.set(0);
            }}
            label={HISTORY_RANGES.find((i) => i.value === historyRange())?.title ?? "Last 7 days"}
          />
          <ButtonOutline label="Export JSON" onPress={exportHistory} />
        </>
      }
    >
      <View
        class="flex-row items-center gap-2 rounded-xl"
        style={{ ...cardStyle, paddingHorizontal: 12, paddingVertical: 8 }}
      >
        <Text style={{ fontSize: 12, color: C.eyebrow }}>ⓘ</Text>
        <Text style={{ fontSize: 12, color: C.muted }}>
          Runs are recorded by the daemon every 30s. Skipped schedules leave no history entry.
        </Text>
      </View>

      <View class="flex-row flex-wrap gap-4">
        <SummaryTile label="Total" value={`${runSummary().total} runs`} />
        <SummaryTile label="Healthy" value={`${runSummary().ok} ok`} color={C.healthy} glyph="✓" />
        <SummaryTile label="Errors" value={`${runSummary().failed} failed`} color={C.danger} glyph="✕" />
        <SummaryTile label="Volume" value={`${runSummary().volume} protected`} />
      </View>

      <SectionCard>
        <TableHeader
          cols={[
            { label: "Status", width: 110 },
            { label: "Job", width: 170 },
            { label: "When", width: 140 },
            { label: "Source → destination", flex: 1, minWidth: 0 },
            { label: "Size", width: 90, align: "right" },
            { label: "Duration", width: 90, align: "right" },
            { label: "Trigger", width: 150 },
          ]}
        />
        <If when={pagedRuns().length === 0}>
          <Text style={{ padding: 20, fontSize: 13, color: C.muted }}>No runs match these filters.</Text>
        </If>
        <Each of={pagedRuns()} key={(r) => r.id}>
          {(r) => <HistoryRow run={r} />}
        </Each>
        <View
          class="flex-row items-center justify-between"
          style={{ paddingHorizontal: 20, paddingVertical: 12, borderTopWidth: 1, borderTopColor: C.border }}
        >
          <Text style={{ fontSize: 12, color: C.muted }}>
            {`Showing ${filteredRuns().length === 0 ? 0 : histPageNow() * PAGE_SIZE + 1}–${Math.min((histPageNow() + 1) * PAGE_SIZE, filteredRuns().length)} of ${filteredRuns().length} runs`}
          </Text>
          <View class="flex-row items-center gap-2">
            <ButtonOutline
              label="Previous"
              disabled={histPageNow() === 0}
              onPress={() => historyPage.set(Math.max(0, histPageNow() - 1))}
            />
            <ButtonOutline
              label="Next"
              disabled={histPageNow() >= histPages() - 1}
              onPress={() => historyPage.set(Math.min(histPages() - 1, histPageNow() + 1))}
            />
          </View>
        </View>
      </SectionCard>
    </Page>
  );
}

// ---------------------------------------------------------------------------
// App shell
// ---------------------------------------------------------------------------

function App() {
  effect(() => {
    const id = setInterval(() => clock.set(Date.now()), 1000);
    return () => clearInterval(id);
  });
  effect(() => {
    void refreshAll();
  });
  return (
    <View class="flex-1 flex-row" style={{ backgroundColor: C.canvas }}>
      <Sidebar />
      <View class="flex-1" style={{ minWidth: 0 }}>
        <If when={!!loadError()}>
          <View
            style={{
              margin: 16,
              gap: 8,
              backgroundColor: "#b91c1c14",
              borderColor: "#b91c1c66",
              borderWidth: 1,
              borderRadius: 12,
              padding: 16,
            }}
          >
            <Text style={{ fontSize: 13, fontWeight: 500, color: C.danger }}>Failed to read from the haul CLI</Text>
            <Text class={mono} style={{ fontSize: 12, color: C.danger, numberOfLines: 4 }}>
              {loadError()}
            </Text>
            <Button
              onPress={() => {
                void refreshAll();
              }}
              class="self-start rounded-[10px]"
              style={{ borderColor: C.danger, borderWidth: 1, borderRadius: 10, paddingHorizontal: 12, paddingVertical: 8 }}
            >
              <Text style={{ fontSize: 13, fontWeight: 500, color: C.danger }}>Retry</Text>
            </Button>
          </View>
        </If>
        <If
          when={loaded()}
          else={
            <View class="flex-1 items-center justify-center">
              <Text style={{ fontSize: 13, color: C.muted }}>loading…</Text>
            </View>
          }
        >
          {activeTab() === "dashboard" ? (
            <Dashboard />
          ) : activeTab() === "jobs" ? (
            <Jobs />
          ) : activeTab() === "remotes" ? (
            <Remotes />
          ) : (
            <History />
          )}
        </If>
      </View>
      <Toaster />
    </View>
  );
}

mount(() => (
  <Window id="main" defaultSize={{ width: 1280, height: 800 }} defaultPosition="center">
    {() => <App />}
  </Window>
));