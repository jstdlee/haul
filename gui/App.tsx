// Haul — a restic + rsync backup schedule manager (NSH 0.7.2, single-file TSX app).
// Not React: component bodies run once; signals are read inside bindings.

import process from "process";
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
  Progress,
  Select,
  Switch,
  Tab,
  Tabs,
  Toast,
  ToastManager,
  ToastStack,
} from "nsh/base";
import type { JSX } from "nsh";
import type { ToastEntry } from "nsh/base";

// If and Each are globals; no import needed.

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
  when: string;
  status: "ok" | "failed" | "running";
  size: string;
  duration: string;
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
      when: hhmmOf(r.ts ?? ""),
      status: r.status === "failed" ? "failed" : r.status === "running" ? "running" : "ok",
      size: humanBytes(r.bytes),
      duration: fmtDur(r.duration_ms ?? 0),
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
const jobFilter = signal("all");
const historyJob = signal("all");
const historyStatus = signal("all");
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

const elapsedOf = (id: string): number => {
  const r = running().find((x) => x.id === id);
  return r ? Math.max(0, Math.floor((clock() - r.startedAt) / 1000)) : 0;
};

const fleetCounts = computed(() => {
  const c: Record<JobStatus, number> = { ok: 0, running: 0, paused: 0, failed: 0, unknown: 0 };
  for (const j of jobs()) c[statusOf(j)] += 1;
  const parts: string[] = [];
  if (c.ok) parts.push(`${c.ok} ok`);
  if (c.running) parts.push(`${c.running} running`);
  if (c.paused) parts.push(`${c.paused} paused`);
  if (c.failed) parts.push(`${c.failed} failed`);
  if (c.unknown) parts.push(`${c.unknown} pending`);
  return parts.join(" · ") || "no jobs";
});

const nextIn = computed(() => {
  const mins = jobs()
    .filter((j) => !j.paused && j.nextInMin != null)
    .map((j) => j.nextInMin as number);
  return mins.length ? Math.min(...mins) : null;
});

const upcoming = computed(() =>
  jobs()
    .filter((j) => !j.paused && j.nextInMin != null)
    .sort((a, b) => (a.nextInMin as number) - (b.nextInMin as number))
    .slice(0, 5),
);

const filteredJobs = computed(() => {
  const f = jobFilter();
  if (f === "all") return jobs();
  if (f === "problems") return jobs().filter((j) => statusOf(j) === "failed");
  return jobs().filter((j) => j.engine === f);
});

const historyItems = computed(() => [
  { value: "all", title: "All jobs" },
  ...jobs().map((j) => ({ value: j.id, title: j.name })),
]);

const filteredRuns = computed(() =>
  runs().filter(
    (r) =>
      (historyJob() === "all" || r.jobId === historyJob()) &&
      (historyStatus() === "all" || r.status === historyStatus()),
  ),
);

const failedRuns = computed(() => runs().filter((r) => r.status === "failed"));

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
  if (dest.type === "ssh") {
    const alias = rs.find((r) => r.id === dest.remote)?.alias ?? "?";
    return `${alias}:${dest.path}`;
  }
  return dest.path;
};

const sourceLabel = (j: Job, rs: Remote[]): string => {
  const src = j.source;
  if (src.type === "ssh") {
    const alias = rs.find((r) => r.id === src.remote)?.alias ?? "?";
    return `${alias}:${src.path}`;
  }
  return src.path;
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

const FILTERS = [
  { key: "all", label: "All", mono: false },
  { key: "restic", label: "restic", mono: true },
  { key: "rsync", label: "rsync", mono: true },
  { key: "problems", label: "Problems", mono: false },
];

const RUN_STATUSES = [
  { key: "all", label: "All", mono: false },
  { key: "ok", label: "ok", mono: true },
  { key: "failed", label: "failed", mono: true },
  { key: "running", label: "running", mono: true },
];

const DEST_TYPES = [
  { value: "local", title: "Local path" },
  { value: "ssh", title: "SSH remote" },
];

// Source types: ssh (pull) is selectable for engine = rsync or zip (zip packs on the remote, then uploads).
const SOURCE_TYPES = [
  { value: "local", title: "Local path" },
  { value: "ssh", title: "SSH remote (pull)" },
];

const INPUT = "rounded-lg border border-input bg-background px-3 py-2 text-sm text-foreground placeholder:text-muted-foreground";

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
    { id: runId, jobId, jobName: job.name, engine: job.engine, when: hhmm(startedAt), status: "running", size: "—", duration: "—" },
    ...rs,
  ]);
  const res = await haulRun(["run", job.name, "--json"], 600000);
  const dur = fmtDur(Date.now() - startedAt);
  running.set(running().filter((r) => r.id !== jobId));
  await refreshAll();
  if (res.code === 0) {
    toast(`${job.name} finished ok · ${dur}`);
  } else {
    const errLine =
      firstLine(res.stderr) || firstLine(res.stdout) || `exit ${res.code}`;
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
// Small shared components
// ---------------------------------------------------------------------------

const DOT: Record<JobStatus, string> = {
  ok: "bg-emerald-500 dark:bg-emerald-400",
  running: "bg-amber-500 dark:bg-amber-400",
  failed: "bg-red-500 dark:bg-red-400",
  paused: "bg-zinc-400 dark:bg-zinc-500",
  unknown: "bg-zinc-300 dark:bg-zinc-600",
};

function StatusDot(props: { status: JobStatus }) {
  return <View class={`size-2.5 shrink-0 rounded-full ${DOT[props.status]}`} />;
}

function EngineBadge(props: { engine: Engine }) {
  return (
    <View class="rounded-md border border-border px-1.5 py-0.5">
      <Text class="text-[10px] font-semibold uppercase tracking-wide text-muted-foreground font-mono">{props.engine}</Text>
    </View>
  );
}

function ScheduleChip(props: { chip: string }) {
  return (
    <View class="max-w-full rounded-md border border-border bg-muted/60 px-1.5 py-0.5">
      <Text class="text-[11px] text-muted-foreground font-mono" style={{ numberOfLines: 1 }}>
        {props.chip}
      </Text>
    </View>
  );
}

function FilterChip(props: { label: string; selected: boolean; mono?: boolean; onSelect: () => void }) {
  return (
    <Button
      selected={props.selected}
      onPress={props.onSelect}
      class="rounded-full border border-border px-3 py-1.5 selected:border-primary/60 selected:bg-primary/10"
    >
      <Text class={`text-xs ${props.mono ? "font-mono " : ""}${props.selected ? "text-primary" : "text-muted-foreground"}`}>
        {props.label}
      </Text>
    </Button>
  );
}

function StatCard(props: { label: string; children?: JSX.Element }) {
  return (
    <View class="min-w-[140px] flex-1 gap-0.5 rounded-lg border border-border bg-card px-3 py-2">
      <Text class="text-[11px] uppercase tracking-wide text-muted-foreground">{props.label}</Text>
      {props.children}
    </View>
  );
}

function Card(props: { title: string; children?: JSX.Element }) {
  return (
    <View class="gap-3 rounded-xl border border-border bg-card p-4">
      <Text class="text-xs font-semibold uppercase tracking-wide text-muted-foreground">{props.title}</Text>
      {props.children}
    </View>
  );
}

function Field(props: { label: string; children?: JSX.Element }) {
  return (
    <View class="gap-1.5">
      <Text class="text-xs font-medium text-muted-foreground">{props.label}</Text>
      {props.children}
    </View>
  );
}

function SelectTrigger(props: { label: string }) {
  return (
    <Button class="h-9 min-w-40 max-w-full flex-row items-center justify-between gap-2 rounded-lg border border-input bg-background px-3 hover:bg-accent active:bg-accent">
      <Text class="min-w-0 flex-1 text-left text-sm text-foreground" style={{ numberOfLines: 1 }}>
        {props.label}
      </Text>
      <Text class="shrink-0 text-xs text-muted-foreground">▾</Text>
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
      <Text class="text-sm text-foreground font-mono">{props.label}</Text>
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

// ---------------------------------------------------------------------------
// Dashboard
// ---------------------------------------------------------------------------

function Dashboard() {
  return (
    <Scroll class="flex-1">
      <View class="gap-4 p-4">
        <View class="flex-row flex-wrap items-center justify-end gap-3">
          <Button onPress={openNewJob} class="rounded-lg bg-primary px-4 py-2.5 active:bg-primary/90">
            <Text class="text-sm font-medium text-primary-foreground">New backup job</Text>
          </Button>
        </View>

        <View class="flex-row flex-wrap gap-2">
          <StatCard label="jobs">
            <Text class="text-lg text-foreground font-mono tabular-nums">{`${jobs().length} jobs`}</Text>
          </StatCard>
          <StatCard label="fleet">
            <Text class="text-sm text-foreground font-mono tabular-nums">{fleetCounts()}</Text>
          </StatCard>
          <StatCard label="next run">
            <Text class="text-lg text-foreground font-mono tabular-nums">
              {nextIn() === null ? "none scheduled" : `in ${rel(nextIn() as number)}`}
            </Text>
          </StatCard>
        </View>

        <If when={failedRuns().length > 0}>
          <Card title="Problems">
            <Each of={failedRuns().slice(0, 3)} key={(r) => r.id}>
              {(r) => (
                <View
                  onPress={() => {
                    historyJob.set(r().jobId);
                    historyStatus.set("failed");
                    activeTab.set("history");
                  }}
                  role="button"
                  class="rounded-lg active:bg-muted/40"
                >
                  <View class="flex-row flex-wrap items-center gap-2 py-1.5">
                    <StatusDot status="failed" />
                    <Text class="shrink-0 text-xs text-muted-foreground font-mono tabular-nums">{r().when}</Text>
                    <Text class="text-sm font-medium text-foreground">{r().jobName}</Text>
                    <Text class="text-xs text-muted-foreground font-mono" style={{ numberOfLines: 1 }}>
                      {shapeOf(r().jobName)}
                    </Text>
                  </View>
                  <If when={!!r().error}>
                    <Text class="text-xs text-destructive font-mono" style={{ numberOfLines: 1 }}>
                      {r().error}
                    </Text>
                  </If>
                </View>
              )}
            </Each>
          </Card>
        </If>

        <Card title="Next runs">
          <Each of={upcoming()} key={(j) => j.id}>
            {(j) => (
              <View class="flex-row flex-wrap items-center gap-2 border-b border-border py-2">
                <Text class="shrink-0 text-xs text-foreground font-mono tabular-nums">{wallClock(j().nextInMin ?? 0)}</Text>
                <Text class="shrink-0 text-[11px] text-muted-foreground font-mono tabular-nums">{`in ${rel(j().nextInMin ?? 0)}`}</Text>
                <Text class="text-sm font-medium text-foreground">{j().name}</Text>
                <EngineBadge engine={j().engine} />
                <If when={j().skipNext}>
                  <Text class="text-[10px] uppercase tracking-wide text-muted-foreground font-mono">skipping next</Text>
                </If>
                <Text class="min-w-0 flex-1 text-right text-xs text-muted-foreground font-mono" style={{ numberOfLines: 1 }}>
                  {destLabel(j(), remotes())}
                </Text>
                <View class="ml-auto flex-row shrink-0 items-center gap-1.5">
                  <Button
                    onPress={() => startRun(j().id)}
                    disabled={statusOf(j()) === "running"}
                    accessibilityLabel={`Run now ${j().name}`}
                    class="h-7 rounded-md border border-border px-2 active:bg-muted disabled:opacity-40"
                  >
                    <Text class="text-[11px] text-foreground">Run now</Text>
                  </Button>
                  <Button
                    onPress={() => toggleSkipNext(j().id)}
                    accessibilityLabel={j().skipNext ? `Cancel skip for ${j().name}` : `Skip next run of ${j().name}`}
                    class="h-7 rounded-md border border-border px-2 active:bg-muted"
                  >
                    <Text class={`text-[11px] ${j().skipNext ? "text-amber-600 dark:text-amber-400" : "text-muted-foreground"}`}>
                      {j().skipNext ? "Cancel skip" : "Skip next"}
                    </Text>
                  </Button>
                </View>
              </View>
            )}
          </Each>
          <If when={upcoming().length === 0}>
            <Text class="py-2 text-sm text-muted-foreground">Nothing scheduled — every job is paused.</Text>
          </If>
        </Card>

        <Card title="Recent activity">
          <Each of={runs().slice(0, 6)} key={(r) => r.id}>
            {(r) => (
              <View class="flex-row flex-wrap items-center gap-2 border-b border-border py-2">
                <StatusDot status={r().status === "running" ? "running" : r().status === "failed" ? "failed" : "ok"} />
                <Text class="shrink-0 text-xs text-muted-foreground font-mono tabular-nums">{r().when}</Text>
                <Text class="text-sm font-medium text-foreground">{r().jobName}</Text>
                <If when={jobDeleted(r().jobName)}>
                  <Text class="text-[11px] text-muted-foreground/60">(job deleted)</Text>
                </If>
                <Text class="text-xs text-muted-foreground font-mono tabular-nums">{`${r().size} · ${r().duration}`}</Text>
                <If when={!!r().snapshot}>
                  <Text class="text-[11px] text-muted-foreground font-mono">{`snap ${r().snapshot}`}</Text>
                </If>
              </View>
            )}
          </Each>
        </Card>
      </View>
    </Scroll>
  );
}

// ---------------------------------------------------------------------------
// Jobs
// ---------------------------------------------------------------------------

function JobMenu(props: { job: () => Job }) {
  return (
    <Menu
      offset={4}
      popupClass="min-w-44 rounded-lg border border-border bg-popover p-1 shadow-lg"
      trigger={
        <Button hitSlop={8} class="size-8 shrink-0 items-center justify-center rounded-lg hover:bg-muted active:bg-muted">
          <Text class="text-lg leading-none text-muted-foreground">⋯</Text>
        </Button>
      }
    >
      <MenuRow label="Run now" disabled={statusOf(props.job()) === "running"} onSelect={() => startRun(props.job().id)} />
      <MenuRow label={props.job().paused ? "Resume" : "Pause"} onSelect={() => togglePause(props.job().id)} />
      <MenuSeparator class="my-1 h-px bg-muted" />
      <MenuRow label="Edit" onSelect={() => editing.set(props.job().id)} />
      <MenuRow label="Clone" onSelect={() => cloneJob(props.job().id)} />
      <MenuRow label="Delete" danger onSelect={() => deleteJob(props.job().id)} />
    </Menu>
  );
}

function JobRow(props: { job: () => Job }) {
  return (
    <View
      onPress={() => editing.set(props.job().id)}
      role="button"
      class="rounded-xl border border-border bg-card px-4 py-3 active:bg-muted/40"
    >
      <View class="flex-row items-start gap-3">
        <View class="min-w-0 flex-1 gap-1.5">
          <View class="flex-row flex-wrap items-center gap-2">
            <StatusDot status={statusOf(props.job())} />
            <Text class="text-sm font-medium text-foreground">{props.job().name}</Text>
            <EngineBadge engine={props.job().engine} />
            <If when={props.job().paused}>
              <Text class="text-[11px] uppercase tracking-wide text-muted-foreground font-mono">paused</Text>
            </If>
          </View>
          <Text class="min-w-0 text-xs text-muted-foreground font-mono" style={{ numberOfLines: 1 }}>
            {`${sourceLabel(props.job(), remotes())} → ${destLabel(props.job(), remotes())}`}
          </Text>
          <View class="flex-row flex-wrap items-center gap-x-3 gap-y-1">
            <ScheduleChip chip={props.job().chip} />
            <Text class="text-[11px] text-muted-foreground font-mono tabular-nums">
              {`last ${relTime(props.job().lastTs)} · ${props.job().health === "failed" ? "failed" : props.job().health === "ok" ? "ok" : "never"}`}
            </Text>
            <If when={props.job().nextInMin != null && !props.job().paused}>
              <Text class="text-[11px] text-muted-foreground font-mono tabular-nums">{`next in ${rel(props.job().nextInMin ?? 0)}`}</Text>
            </If>
          </View>
          <If when={statusOf(props.job()) === "running"}>
            <View class="mt-1 gap-1">
              <Progress
                value={0}
                indeterminate
                accessibilityLabel={`${props.job().name} is running`}
                trackClass="h-1 overflow-hidden rounded-full bg-muted"
                indicatorClass="h-full w-1/3 rounded-full bg-primary animate-pulse motion-reduce:animate-none"
              />
              <Text class="text-[11px] text-amber-600 dark:text-amber-400 font-mono tabular-nums">{`running… ${elapsedOf(props.job().id)}s`}</Text>
            </View>
          </If>
        </View>
        <JobMenu job={props.job} />
      </View>
    </View>
  );
}

function JobsList() {
  return (
    <Scroll class="flex-1">
      <View class="gap-3 p-4">
        <View class="flex-row flex-wrap items-center justify-between gap-3">
          <Text class="text-base font-semibold text-foreground">Jobs</Text>
          <Button onPress={() => editing.set("new")} class="rounded-lg bg-primary px-3 py-2 active:bg-primary/90">
            <Text class="text-sm font-medium text-primary-foreground">New job</Text>
          </Button>
        </View>
        <View class="flex-row flex-wrap gap-2">
          <Each of={FILTERS} key={(f) => f.key}>
            {(f) => (
              <FilterChip
                label={f().label}
                mono={f().mono}
                selected={jobFilter() === f().key}
                onSelect={() => jobFilter.set(f().key)}
              />
            )}
          </Each>
        </View>
        <Each of={filteredJobs()} key={(j) => j.id}>
          {(j) => <JobRow job={j} />}
        </Each>
        <If when={filteredJobs().length === 0}>
          <Text class="py-6 text-center text-sm text-muted-foreground">No jobs match this filter.</Text>
        </If>
      </View>
    </Scroll>
  );
}

// ---------------------------------------------------------------------------
// Job editor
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
    <Scroll class="flex-1">
      <View class="gap-4 p-4">
        <View class="flex-row items-center gap-3">
          <Button onPress={() => editing.set(null)} class="rounded-lg border border-border px-3 py-2 active:bg-muted">
            <Text class="text-sm text-foreground">‹ Jobs</Text>
          </Button>
          <Text class="min-w-0 flex-1 text-base font-semibold text-foreground" style={{ numberOfLines: 1 }}>
            {id === "new" ? "New backup job" : `Edit ${initial?.name ?? ""}`}
          </Text>
        </View>

        <Card title="Job">
          <Field label="Name">
            <Input
              value={name()}
              onChange={({ value }) => name.set(value)}
              placeholder="photos-mirror"
              autoCorrect={false}
              autoCapitalize="none"
              class={INPUT}
            />
          </Field>
          <Field label="Engine">
            <View class="flex-row gap-2">
              <Button
                selected={engine() === "restic"}
                onPress={() => engine.set("restic")}
                class="flex-1 items-center rounded-lg border border-border px-3 py-2 selected:border-primary/60 selected:bg-primary/10"
              >
                <Text class={`text-sm font-medium font-mono ${engine() === "restic" ? "text-primary" : "text-muted-foreground"}`}>restic</Text>
              </Button>
              <Button
                selected={engine() === "rsync"}
                onPress={() => engine.set("rsync")}
                class="flex-1 items-center rounded-lg border border-border px-3 py-2 selected:border-primary/60 selected:bg-primary/10"
              >
                <Text class={`text-sm font-medium font-mono ${engine() === "rsync" ? "text-primary" : "text-muted-foreground"}`}>rsync</Text>
              </Button>
              <Button
                selected={engine() === "zip"}
                onPress={() => engine.set("zip")}
                class="flex-1 items-center rounded-lg border border-border px-3 py-2 selected:border-primary/60 selected:bg-primary/10"
              >
                <Text class={`text-sm font-medium font-mono ${engine() === "zip" ? "text-primary" : "text-muted-foreground"}`}>zip</Text>
              </Button>
            </View>
          </Field>
          <Field label={engine() === "rsync" || engine() === "zip" ? "Source type" : "Source type (restic only · locked to local)"}>
            <If
              when={engine() === "rsync" || engine() === "zip"}
              else={
                <View class="flex-row items-center rounded-lg border border-border bg-muted/40 px-3 py-2">
                  <Text class="text-sm text-muted-foreground">Local path · restic only</Text>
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
              class={`${INPUT} font-mono`}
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
              class={`${INPUT} font-mono`}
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
              class={`${INPUT} font-mono`}
            />
          </Field>
          <Field label="Excludes (comma-separated)">
            <Input
              value={excludes()}
              onChange={({ value }) => excludes.set(value)}
              placeholder="node_modules, .venv"
              autoCorrect={false}
              autoCapitalize="none"
              class={`${INPUT} font-mono`}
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
                  <Text class={`text-xs font-mono ${preset() === p().key ? "text-primary" : "text-muted-foreground"}`}>{p().label}</Text>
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
                class={`${INPUT} font-mono`}
              />
              <Text class={`text-[11px] font-mono ${cronOk() ? "text-muted-foreground" : "text-destructive"}`}>
                {cronOk() ? "cron ok" : "5 space-separated fields · e.g. 0 */6 * * *"}
              </Text>
            </Field>
          </If>
          <Text class="text-[11px] text-muted-foreground font-mono">{`chip: ${scheduleChip() || "—"}`}</Text>
        </Card>

        <If when={engine() === "restic"}>
          <Card title="Retention">
            <View class="flex-row gap-2">
              <View class="flex-1 gap-1">
                <Text class="text-[11px] text-muted-foreground font-mono">keep daily</Text>
                <Input
                  value={keepDaily()}
                  onChange={({ value }) => keepDaily.set(value)}
                  keyboardType="number-pad"
                  class={`${INPUT} font-mono`}
                />
              </View>
              <View class="flex-1 gap-1">
                <Text class="text-[11px] text-muted-foreground font-mono">keep weekly</Text>
                <Input
                  value={keepWeekly()}
                  onChange={({ value }) => keepWeekly.set(value)}
                  keyboardType="number-pad"
                  class={`${INPUT} font-mono`}
                />
              </View>
              <View class="flex-1 gap-1">
                <Text class="text-[11px] text-muted-foreground font-mono">keep monthly</Text>
                <Input
                  value={keepMonthly()}
                  onChange={({ value }) => keepMonthly.set(value)}
                  keyboardType="number-pad"
                  class={`${INPUT} font-mono`}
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
                class={`${INPUT} font-mono`}
              />
            </Field>
          </Card>
        </If>

        <If when={attempted() && invalid()}>
          <Text class="text-xs text-destructive">Name, source and destination are required.</Text>
        </If>

        <View class="flex-row justify-end gap-2">
          <Button onPress={() => editing.set(null)} class="rounded-lg border border-border px-4 py-2.5 active:bg-muted">
            <Text class="text-sm text-foreground">Cancel</Text>
          </Button>
          <Button onPress={save} class="rounded-lg bg-primary px-4 py-2.5 active:bg-primary/90">
            <Text class="text-sm font-medium text-primary-foreground">Save</Text>
          </Button>
        </View>
      </View>
    </Scroll>
  );
}

function Jobs() {
  return (
    <If when={editing() === null} else={<Editor />}>
      <JobsList />
    </If>
  );
}

// ---------------------------------------------------------------------------
// Remotes
// ---------------------------------------------------------------------------

function RemoteMenu(props: { remote: () => Remote }) {
  return (
    <Menu
      offset={4}
      popupClass="min-w-44 rounded-lg border border-border bg-popover p-1 shadow-lg"
      trigger={
        <Button hitSlop={8} class="size-8 shrink-0 items-center justify-center rounded-lg hover:bg-muted active:bg-muted">
          <Text class="text-lg leading-none text-muted-foreground">⋯</Text>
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

function RemoteRow(props: { remote: () => Remote }) {
  return (
    <View class="rounded-xl border border-border bg-card px-4 py-3">
      <View class="flex-row items-start gap-3">
        <View class="min-w-0 flex-1 gap-1">
          <View class="flex-row flex-wrap items-center gap-2">
            <Text class="text-sm font-medium text-foreground">{props.remote().alias}</Text>
            <View class="rounded-md border border-border px-1.5 py-0.5">
              <Text class="text-[10px] font-semibold uppercase tracking-wide text-muted-foreground font-mono">{props.remote().auth}</Text>
            </View>
            <If when={props.remote().passwordSet}>
              <Text class="text-[10px] text-muted-foreground font-mono">● password set</Text>
            </If>
          </View>
          <Text class="text-xs text-muted-foreground font-mono" style={{ numberOfLines: 1 }}>
            {`${props.remote().user}@${props.remote().host}:${props.remote().port}`}
          </Text>
          <If when={!!props.remote().keyPath}>
            <Text class="text-xs text-muted-foreground font-mono" style={{ numberOfLines: 1 }}>
              {`key · ${props.remote().keyPath}`}
            </Text>
          </If>
          <If when={!!lastChecks()[props.remote().id]}>
            <Text class="text-[11px] text-muted-foreground font-mono" style={{ numberOfLines: 1 }}>
              {`last check · ${lastChecks()[props.remote().id]}`}
            </Text>
          </If>
          <If when={testingRemote() === props.remote().id}>
            <View class="mt-0.5 flex-row items-center gap-2">
              <Spinner />
              <Text class="text-[11px] text-muted-foreground font-mono">testing connection…</Text>
            </View>
          </If>
        </View>
        <RemoteMenu remote={props.remote} />
      </View>
    </View>
  );
}

// Remote dialog — add and full edit. The password field is write-only:
// blank in edit mode = unchanged; typed = overwrite. It is sent to
// `remotes ... --password-stdin` via the child's stdin (never argv,
// never a log), and there is no read-back of any secret anywhere.
function RemoteDialog() {
  const editId = editRemoteId();
  const initial = editId ? (remotes().find((r) => r.id === editId) ?? null) : null;
  const alias = signal(initial?.id ?? "");
  const host = signal(initial?.host ?? "");
  const port = signal(initial ? String(initial.port) : "22");
  const user = signal(initial?.user ?? "");
  const keyPath = signal(initial?.keyPath ?? (initial ? "" : "~/.ssh/id_ed25519"));
  const auth = signal<"key" | "password">(initial?.auth ?? (initial ? "key" : "key"));
  const password = signal(""); // write-only: never prefilled, never shown back
  const attempted = signal(false);
  const saving = signal(false);

  const invalid = computed(() => !alias().trim() || !host().trim());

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
      class="m-auto w-[380px] max-w-[90%] gap-3 rounded-2xl border border-border bg-card p-5"
      accessibilityLabel={initial === null ? "Add remote" : "Edit remote"}
    >
      <Text class="text-base font-semibold text-foreground">{initial === null ? "Add remote" : `Edit ${initial.id}`}</Text>
      <Scroll class="max-h-[420px]">
        <View class="gap-3">
          <Field label="Name">
            <Input value={alias()} onChange={({ value }) => alias.set(value)} placeholder="nas" autoCorrect={false} autoCapitalize="none" class={INPUT} />
          </Field>
          <View class="flex-row gap-2">
            <View class="flex-[2] gap-1.5">
              <Field label="Host">
                <Input value={host()} onChange={({ value }) => host.set(value)} placeholder="192.168.8.10" autoCorrect={false} autoCapitalize="none" class={`${INPUT} font-mono`} />
              </Field>
            </View>
            <View class="flex-1 gap-1.5">
              <Field label="Port">
                <Input value={port()} onChange={({ value }) => port.set(value)} keyboardType="number-pad" class={`${INPUT} font-mono`} />
              </Field>
            </View>
          </View>
          <Field label="User">
            <Input value={user()} onChange={({ value }) => user.set(value)} placeholder="leilei" autoCorrect={false} autoCapitalize="none" class={`${INPUT} font-mono`} />
          </Field>
          <Field label="Auth">
            <Pick
              items={[{ value: "key", title: "Key" }, { value: "password", title: "Password" }]}
              value={auth()}
              onChange={(v) => auth.set(v === "password" ? "password" : "key")}
              label={auth() === "password" ? "Password" : "Key"}
            />
          </Field>
          <If when={auth() === "key"}>
            <Field label="Key path">
              <Input value={keyPath()} onChange={({ value }) => keyPath.set(value)} autoCorrect={false} autoCapitalize="none" class={`${INPUT} font-mono`} />
            </Field>
          </If>
          <If when={auth() === "password"}>
            <Field label={initial?.passwordSet ? "Password (•••••• set · blank = unchanged)" : "Password"}>
              <Input
                value={password()}
                onChange={({ value }) => password.set(value)}
                placeholder={initial?.passwordSet ? "•••••• (set)" : "type to set"}
                autoCorrect={false}
                autoCapitalize="none"
                class={`${INPUT} font-mono`}
              />
            </Field>
          </If>
          <If when={attempted() && invalid()}>
            <Text class="text-xs text-destructive">Name and host are required.</Text>
          </If>
        </View>
      </Scroll>
      <View class="flex-row justify-end gap-2">
        <Button onPress={close} class="rounded-lg border border-border px-4 py-2.5 active:bg-muted">
          <Text class="text-sm text-foreground">Cancel</Text>
        </Button>
        <Button onPress={save} disabled={saving()} class="rounded-lg bg-primary px-4 py-2.5 active:bg-primary/90">
          <Text class="text-sm font-medium text-primary-foreground">{saving() ? "Saving…" : "Save"}</Text>
        </Button>
      </View>
    </Dialog>
  );
}

function Remotes() {
  return (
    <View class="flex-1">
      <Scroll class="flex-1">
        <View class="gap-3 p-4">
          <View class="flex-row flex-wrap items-center justify-between gap-3">
            <Text class="text-base font-semibold text-foreground">Remotes</Text>
            <Button onPress={() => addRemoteOpen.set(true)} class="rounded-lg border border-border bg-card px-3 py-2 active:bg-muted">
              <Text class="text-sm text-foreground">Add remote</Text>
            </Button>
          </View>
          <Each of={remotes()} key={(r) => r.id}>
            {(r) => <RemoteRow remote={r} />}
          </Each>
          <If when={remotes().length === 0}>
            <Text class="py-6 text-center text-sm text-muted-foreground">No remotes yet — add one to back up over SSH.</Text>
          </If>
        </View>
      </Scroll>
      <If when={addRemoteOpen()}>
        <RemoteDialog />
      </If>
    </View>
  );
}

// ---------------------------------------------------------------------------
// History
// ---------------------------------------------------------------------------

// src → dst for a history row's job (joined against the jobs list).
// True when a history row's job no longer exists in the config.
const jobDeleted = (jobName: string): boolean => {
  if (!jobName) return false;
  return !jobs().some((x) => x.name === jobName);
};

const shapeOf = (jobName: string): string => {
  const j = jobs().find((x) => x.name === jobName);
  if (!j) return "";
  const dst = j.dest.type === "ssh" ? `${j.dest.remote}:${j.dest.path}` : j.dest.path;
  return `${sourceLabel(j, remotes())} → ${dst}`;
};

function HistoryRow(props: { run: () => Run }) {
  return (
    <View class="gap-1 border-b border-border py-2.5">
      <View class="flex-row flex-wrap items-center gap-2">
        <StatusDot status={props.run().status === "running" ? "running" : props.run().status === "failed" ? "failed" : "ok"} />
        <Text class="shrink-0 text-xs text-muted-foreground font-mono tabular-nums">{props.run().when}</Text>
        <Text class="text-sm font-medium text-foreground">{props.run().jobName}</Text>
        <If when={jobDeleted(props.run().jobName)}>
          <Text class="text-[11px] text-muted-foreground/60">(job deleted)</Text>
        </If>
        <EngineBadge engine={props.run().engine} />
        <If when={props.run().status === "running"}>
          <Text class="text-[11px] text-amber-600 dark:text-amber-400 font-mono">running…</Text>
        </If>
      </View>
      <View class="flex-row flex-wrap items-center gap-x-3 gap-y-1">
        <If when={!!shapeOf(props.run().jobName)}>
          <Text class="text-xs text-muted-foreground font-mono" style={{ numberOfLines: 1 }}>
            {shapeOf(props.run().jobName)}
          </Text>
        </If>
        <Text class="text-xs text-muted-foreground font-mono tabular-nums">{`${props.run().size} · ${props.run().duration}`}</Text>
        <If when={!!props.run().snapshot}>
          <Text class="text-[11px] text-muted-foreground font-mono">{`snap ${props.run().snapshot}`}</Text>
        </If>
      </View>
      <If when={!!props.run().error}>
        <Text class="text-xs text-destructive font-mono" style={{ numberOfLines: 1 }}>
          {props.run().error}
        </Text>
      </If>
    </View>
  );
}

function History() {
  return (
    <Scroll class="flex-1">
      <View class="gap-3 p-4">
        <Text class="text-base font-semibold text-foreground">History</Text>
        <View class="flex-row flex-wrap items-center gap-2">
          <Pick
            items={historyItems()}
            value={historyJob()}
            onChange={historyJob.set}
            label={historyJob() === "all" ? "All jobs" : (jobs().find((j) => j.id === historyJob())?.name ?? "All jobs")}
          />
          <Each of={RUN_STATUSES} key={(s) => s.key}>
            {(s) => (
              <FilterChip
                label={s().label}
                mono={s().mono}
                selected={historyStatus() === s().key}
                onSelect={() => historyStatus.set(s().key)}
              />
            )}
          </Each>
        </View>
        <Each of={filteredRuns()} key={(r) => r.id}>
          {(r) => <HistoryRow run={r} />}
        </Each>
        <If when={filteredRuns().length === 0}>
          <Text class="py-6 text-center text-sm text-muted-foreground">No runs match these filters.</Text>
        </If>
      </View>
    </Scroll>
  );
}

// ---------------------------------------------------------------------------
// App shell
// ---------------------------------------------------------------------------

const tabItem = (value: string, label: string) => (
  <Tab selected={activeTab() === value} onPress={() => activeTab.set(value)} class="group rounded-lg px-3 py-1.5">
    <Text class="text-sm text-muted-foreground group-selected:text-foreground">{label}</Text>
  </Tab>
);

function App() {
  effect(() => {
    const id = setInterval(() => clock.set(Date.now()), 1000);
    return () => clearInterval(id);
  });
  effect(() => {
    void refreshAll();
  });
  return (
    <View class="flex-1 bg-background">
      <View class="flex-row flex-wrap items-baseline gap-x-3 gap-y-1 border-b border-border px-4 pb-3 pt-4">
        <Text class="text-lg font-semibold text-foreground">Haul</Text>
        <Text class="text-xs text-muted-foreground">restic + rsync backup schedules · homelab</Text>
      </View>
      <View class="border-b border-border px-4 py-2">
        <Tabs
          class="flex-row self-start gap-1 rounded-xl bg-muted p-1"
          indicatorClass="inset-y-1 rounded-lg bg-background shadow-sm"
          accessibilityLabel="Sections"
        >
          {tabItem("dashboard", "Dashboard")}
          {tabItem("jobs", "Jobs")}
          {tabItem("remotes", "Remotes")}
          {tabItem("history", "History")}
        </Tabs>
      </View>
      <View class="flex-1">
        <If when={!!loadError()}>
          <View class="m-4 gap-2 rounded-xl border border-destructive/40 bg-destructive/10 p-4">
            <Text class="text-sm font-medium text-destructive">Failed to read from the haul CLI</Text>
            <Text class="text-xs text-destructive font-mono" style={{ numberOfLines: 4 }}>
              {loadError()}
            </Text>
            <Button
              onPress={() => {
                void refreshAll();
              }}
              class="self-start rounded-lg border border-destructive px-3 py-2 active:bg-destructive/10"
            >
              <Text class="text-sm font-medium text-destructive">Retry</Text>
            </Button>
          </View>
        </If>
        <If
          when={loaded()}
          else={
            <View class="flex-1 items-center justify-center">
              <Text class="text-sm text-muted-foreground">loading…</Text>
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

mount(App);
