export interface Issue { line?: number; message: string }
export interface Step {
  name: string; type: string; source?: string; dest?: string; container?: string; server?: string; database?: string; sample_files?: number;
  exclude?: string[]; keep_last?: number; app?: string; snapshot?: boolean;
  retention?: { keep_last?: number; keep_monthly?: number; keep_yearly?: number };
  /** Custom steps only. The runner adds kind to a validated plan. */
  params?: Record<string, string | number>; kind?: StepKind;
}
export type StepKind = "file" | "folder" | "action";
export interface CustomStepType {
  id: string; title: string; description?: string; kind: StepKind; network: boolean; hasUndo: boolean;
  params: (Omit<Field, "type"> & { type: Exclude<Field["type"], "drive"> | "file"; required?: boolean })[];
}
export interface StepTypes { types: CustomStepType[]; errors: { id: string; message: string }[]; network: boolean; dir: string }
export interface Plan {
  name: string;
  target: { trusted_drives: string[] | null; root: string };
  remind_after_days?: number;
  plug_and_go?: { drives: string[] | null; eject: "on_success" | "always" | "never" };
  steps: Step[];
}
export interface Validation { valid: boolean; errors: Issue[]; warnings: Issue[]; plan?: Plan }
export interface PlanSummary { id: string; name: string; validation: Validation }
export interface PlanDocument {
  id: string; path: string; yaml: string; hash: string; validation: Validation;
  saved: { user: string; at: string } | null;
}
export interface Drive {
  uuid: string; label: string; filesystem: string; sizeBytes: number; mountPoint?: string; readOnly: boolean;
  trustedName?: string; freeBytes?: number; totalBytes?: number; error?: string;
  encrypted?: boolean; locked?: boolean;
  /** Absent while the first reading is under way. */
  health?: Health;
}
export interface Health {
  status: "ok" | "warning" | "failing" | "unknown"; temperatureC?: number; reallocatedSectors?: number;
  pendingSectors?: number; uncorrectableSectors?: number; reasons: string[];
}
export interface JobItem { name: string; kind: "files" | "database" | "file"; passed: boolean; skipped?: boolean; detail: string }
export interface Job {
  id: string; kind: "restore" | "restore_test"; status: RunStatus; result?: "passed" | "failed";
  driveName: string; driveUuid: string; planId?: string; startedBy: string; startedAt: string; finishedAt?: string;
  error?: string; target?: string; requested?: string[]; percent: number; currentFile?: string;
  files: number; bytes: number; items: JobItem[];
}
export interface Entry { name: string; kind: "folder" | "file" | "other"; size: number; modified: string }
export interface Listing { path: string; entries: Entry[]; truncated?: boolean }
export interface Change { path: string; action: "add" | "update"; bytes: number }
export interface StepEstimate {
  name: string; type: string; files: number; bytes: number; note?: string;
  added: number; updated: number; changes: Change[]; truncated?: boolean;
  /** Old dumps the step's retention rule would delete. */
  removals?: string[];
}
export interface Field {
  id: string; label: string; type: "text" | "number" | "drive" | "container" | "database" | "folder" | "file";
  default?: string; options?: string[]; pattern?: string; message?: string;
  min?: number; max?: number; min_length?: number; max_length?: number;
}
export interface TemplateCheck {
  valid: boolean; errors: Issue[]; warnings: Issue[];
  template?: { name: string; description?: string; fields: Field[] };
}
export interface TemplateList { folder: string; templates: { id: string; check: TemplateCheck }[] }
export interface TemplateDocument {
  id: string; path: string; yaml: string; hash: string; check: TemplateCheck;
  saved: { user: string; at: string } | null;
}
export interface Rendered { errors: { field: string; message: string }[]; yaml?: string; validation?: Validation }
export interface TrustedDrive {
  name: string; uuid: string; label: string; sizeBytes: number; filesystem: string; added: string; connected: boolean;
  location?: "local" | "offsite"; locationSince?: string; remindAfterDays?: number;
  encryption?: "stored" | "typed";
}
export interface Ejected { uuid: string; label: string; name?: string; at: string }
export type RunStatus = "running" | "completed" | "failed" | "stopped" | "interrupted";
export interface RunStep {
  name: string; type: string; state: "pending" | "running" | "done" | "failed" | "skipped";
  detail: string; filesAdded: number; filesUpdated: number; bytes: number; error?: string;
}
export interface Run {
  id: string; planId: string; planName: string; driveName: string; driveUuid: string; driveLabel: string;
  startedBy: string; trigger?: "plug_and_go"; ejected?: boolean; status: RunStatus; reason?: string; error?: string; startedAt: string; finishedAt?: string;
  steps: RunStep[]; currentStep: number; currentFile?: string; preChecks: string; percent: number;
  bytesDone: number; bytesTotal: number; speedBps: number; etaSeconds: number;
  filesAdded: number; filesUpdated: number; bytesCopied: number; filesDeleted: number;
  freeAfter: number; driveTotal: number; warnings: string[];
}
export interface Status {
  drives: Drive[]; trusted: TrustedDrive[]; ejected: Ejected[]; run: Run | null; errors: string[];
  lastSuccess: Run | null; lastByDrive: Record<string, Run>;
  reminders: Reminder[]; driveAges: Record<string, DriveAge>; auto: AutoState[];
  job: Job | null; restoreChecks: Record<string, { last: Job | null; due: boolean }>;
  dataDir: string;
  /** Other folders plan sources may come from (SOURCE_DIRS on the server). */
  sourceDirs?: string[];
}
export interface Estimate {
  validation: Validation; driveName?: string; driveError?: string; freeBytes: number; totalBytes: number;
  neededBytes: number; minFreeAfter: number; fits: boolean;
  steps: StepEstimate[];
}
export interface Device {
  id: number; username: string; kind: "browser"; name: string; ip: string;
  created: string; lastSeen: string; current: boolean;
}
export interface SessionInfo {
  setupRequired: boolean; user: { id: number; username: string; role: Role } | null; subnets: string[] | null; tls: boolean;
}
export interface Reminder {
  kind: "drive" | "plan" | "swap" | "all_local" | "returned" | "dump"; message: string; drive?: string; plan?: string;
}
export interface DriveAge { limitDays: number; lastBackup: string | null; days: number; due: boolean }
export interface AutoState {
  uuid: string; driveName: string; planId?: string; planName?: string; runId?: string; message: string; at: string;
  state: "waiting" | "running" | "ejected" | "finished" | "failed" | "skipped";
}
export type Role = "admin" | "operator";
export interface Candidate { id: string; model: string; sizeBytes: number; label: string; filesystem: string; refused?: string; confirm: string }
export interface Formatted { uuid: string; name: string; key: string }
export interface DumpState {
  name: string; type: string; container?: string; server?: string; database?: string; source?: string; every: string; at: string;
  status: "" | "running" | "completed" | "failed"; lastRun?: string; lastSuccess?: string; nextRun: string;
  error?: string; file?: string; size?: number; log?: string[];
}
export interface DumpsCheck { valid: boolean; errors: Issue[]; warnings: Issue[] }
export interface DumpsDocument { path: string; yaml: string; hash: string; check: DumpsCheck; saved: { user: string; at: string } | null }
export interface HealthReport {
  disks: { name: string; path: string; totalBytes: number; freeBytes: number; error?: string }[];
  dumpDir: string;
  containers: { name: string; image: string; state: string; status: string }[];
  containersError?: string; dumps: DumpState[]; dumpsError?: string;
  /** Database servers on the host, from the runner's databases file. error: its socket cannot be found. */
  databaseServers: { name: string; type: string; error?: string }[];
  databaseServersError?: string;
}
export interface AuditEntry { id: number; at: string; user: string; device: string; ip: string; action: string; target: string; detail: string; outcome: string }
export interface ImportReport { created: string; items: { kind: string; name: string; action: "add" | "replace" | "same" | "skip"; note?: string }[] }
