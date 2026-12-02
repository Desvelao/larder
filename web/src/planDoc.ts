// Edits made by the visual step editor. The YAML text stays the only source of
// truth: each function takes it and returns it changed, keeping comments and
// any keys the editor does not know.
import { Document, isMap, isScalar, isSeq, parseDocument, YAMLSeq } from "yaml";
import type { CustomStepType, Step } from "./types";

export const stepTypes = [
  "copy", "postgres_dump", "mysql_dump", "sqlite_snapshot", "verify",
  "container_stop", "container_start", "maintenance_on", "maintenance_off",
] as const;
export type StepType = (typeof stepTypes)[number];

/** Starts the type of a step whose scripts are installed on the server. */
export const customPrefix = "custom:";
export const isCustom = (t: string) => t.startsWith(customPrefix);

export const maintenanceApps = ["nextcloud"];

export const isDump = (t: string) => t === "postgres_dump" || t === "mysql_dump" || t === "sqlite_snapshot";

/** The step type that undoes, or is undone by, a hook. */
const partners: Record<string, string> = {
  container_stop: "container_start", container_start: "container_stop",
  maintenance_on: "maintenance_off", maintenance_off: "maintenance_on",
};
const opens = (t: string) => t === "container_stop" || t === "maintenance_on";

export interface PlanView {
  name?: string;
  target: { trusted_drives: string[]; root?: string };
  checks: { min_free_after?: string; stop_on_error?: boolean };
  steps: Partial<Step>[];
  remind_after_days?: number;
  plug_and_go?: { drives: string[]; eject?: string };
}

export type Parsed = { view: PlanView; error?: undefined } | { view?: undefined; error: { line?: number; message: string } };

type Obj = Record<string, unknown>;
const object = (v: unknown): Obj => (v && typeof v === "object" && !Array.isArray(v) ? (v as Obj) : {});
const list = (v: unknown): unknown[] => (Array.isArray(v) ? v : []);

/** A single value as text; a list or mapping where one belongs is left out. */
const scalar = (v: unknown): string | undefined => (v === null || typeof v === "object" || v === undefined ? undefined : String(v));

/** A step as the form can show it: whatever the YAML holds, each key the form
 * reads has the kind it expects. The text itself is not changed. */
function stepView(raw: unknown): Partial<Step> {
  const step: Obj = { ...object(raw) };
  const keep = (key: string, value: unknown) => {
    if (value === undefined) delete step[key];
    else step[key] = value;
  };
  for (const key of ["name", "type", "source", "dest", "container", "server", "database", "app"]) keep(key, scalar(step[key]));
  for (const key of ["sample_files", "keep_last"]) keep(key, typeof step[key] === "number" ? step[key] : undefined);
  for (const key of ["params", "retention"]) {
    const values = Object.entries(object(step[key])).filter(([, v]) => ["string", "number", "boolean"].includes(typeof v));
    keep(key, step[key] === undefined ? undefined : Object.fromEntries(values));
  }
  keep("exclude", step.exclude === undefined ? undefined : list(step.exclude).flatMap((x) => scalar(x) ?? []));
  return step as Partial<Step>;
}

const names = (v: unknown) => list(v).flatMap((x) => scalar(x) ?? []);

function load(text: string): Document {
  return parseDocument(text);
}

export function readPlan(text: string): Parsed {
  const doc = load(text);
  const bad = doc.errors[0];
  if (bad) return { error: { line: bad.linePos?.[0].line, message: bad.message.split("\n")[0] } };
  if (doc.contents && !isMap(doc.contents)) return { error: { message: "The plan must be a mapping of keys to values." } };
  let raw: Obj;
  try {
    raw = object(doc.toJS());
  } catch (e) {
    return { error: { message: e instanceof Error ? e.message : String(e) } };
  }
  const target = object(raw.target);
  const auto = raw.plug_and_go === undefined ? undefined : object(raw.plug_and_go);
  return {
    view: {
      ...(raw as Partial<PlanView>),
      target: { ...(target as object), trusted_drives: names(target.trusted_drives) },
      checks: object(raw.checks),
      steps: list(raw.steps).map(stepView),
      plug_and_go: auto && { ...(auto as object), drives: names(auto.drives) },
    },
  };
}

const output = (doc: Document) => doc.toString({ lineWidth: 0, flowCollectionPadding: false });

export type Path = (string | number)[];
export type Value = string | number | boolean | string[] | Record<string, number> | undefined;

function put(doc: Document, path: Path, value: Value) {
  if (value === undefined) {
    if (!doc.hasIn(path)) return;
    doc.deleteIn(path);
    // A mapping left empty, such as retention: {}, would be rejected.
    if (path.length > 1) {
      const parent = path.slice(0, -1);
      const node = doc.getIn(parent, true);
      if (isMap(node) && node.items.length === 0 && typeof parent[parent.length - 1] === "string") put(doc, parent, undefined);
    }
    return;
  }
  // Missing or empty parents become block mappings.
  for (let i = 1; i < path.length; i++) {
    const node = doc.getIn(path.slice(0, i), true);
    if (!isMap(node) && !isSeq(node)) doc.setIn(path.slice(0, i), doc.createNode({}));
  }
  const old = doc.getIn(path, true);
  if (isScalar(old) && typeof value !== "object") {
    // Changing the node in place keeps its comment. The quotes of a new step's
    // empty value are dropped.
    if (old.value === "") old.type = undefined;
    old.value = value;
    return;
  }
  const node = doc.createNode(value);
  if (isSeq(old) && isSeq(node)) {
    node.flow = old.flow && old.items.length > 0;
    node.comment = old.comment;
    node.commentBefore = old.commentBefore;
  } else if (isSeq(node)) {
    node.flow = true;
  }
  doc.setIn(path, node);
}

/** Sets one value; undefined removes the key. */
export function setValue(text: string, path: Path, value: Value): string {
  const doc = load(text);
  put(doc, path, value);
  return output(doc);
}

function stepList(doc: Document): YAMLSeq {
  let seq = doc.getIn(["steps"], true);
  if (!isSeq(seq)) {
    doc.setIn(["steps"], doc.createNode([]));
    seq = doc.getIn(["steps"], true);
  }
  const steps = seq as YAMLSeq;
  steps.flow = false;
  return steps;
}

/** The index of the hook that pairs with step i, if there is one. */
export function partnerOf(steps: Partial<Step>[], i: number): number | undefined {
  const s = steps[i];
  const want = s?.type ? partners[s.type] : undefined;
  if (!want) return undefined;
  const step = opens(s.type!) ? 1 : -1;
  for (let j = i + step; j >= 0 && j < steps.length; j += step) {
    const o = steps[j];
    if (o.container !== s.container || o.app !== s.app) continue;
    if (o.type === s.type) return undefined;
    if (o.type === want) return j;
  }
  return undefined;
}

const titles: Record<StepType, string> = {
  copy: "Copy folder", postgres_dump: "PostgreSQL dump", mysql_dump: "MySQL dump", sqlite_snapshot: "SQLite snapshot",
  verify: "Verify copies", container_stop: "Stop container", container_start: "Start container",
  maintenance_on: "Maintenance mode on", maintenance_off: "Maintenance mode off",
};

function blank(type: StepType): Record<string, string | number> {
  switch (type) {
    case "copy": return { source: "", dest: "" };
    case "postgres_dump": case "mysql_dump": return { container: "", database: "", dest: "" };
    case "sqlite_snapshot": return { source: "", dest: "" };
    case "verify": return { sample_files: 100 };
    case "container_stop": case "container_start": return { container: "" };
    default: return { container: "", app: maintenanceApps[0] };
  }
}

/** Adds a step at the end. A hook comes with the step that undoes it. */
export function addStep(text: string, type: StepType): string {
  const doc = load(text);
  const seq = stepList(doc);
  const names = new Set((readPlan(text).view?.steps ?? []).map((s) => s.name));
  const add = (t: StepType) => {
    let name = titles[t];
    for (let n = 2; names.has(name); n++) name = `${titles[t]} ${n}`;
    names.add(name);
    seq.add(doc.createNode({ name, type: t, ...blank(t) }));
  };
  const pair = partners[type] as StepType | undefined;
  if (!pair) add(type);
  else (opens(type) ? [type, pair] : [pair, type]).forEach(add);
  return output(doc);
}

/** Adds a step of an installed custom type, with the parameters it requires. */
export function addCustomStep(text: string, type: CustomStepType): string {
  const doc = load(text);
  const seq = stepList(doc);
  const names = new Set((readPlan(text).view?.steps ?? []).map((s) => s.name));
  let name = type.title;
  for (let n = 2; names.has(name); n++) name = `${type.title} ${n}`;
  const params = Object.fromEntries((type.params ?? []).filter((p) => p.required).map((p) => [p.id, p.default ?? ""]));
  seq.add(doc.createNode({
    name, type: customPrefix + type.id,
    ...(type.kind === "action" ? {} : { dest: "" }),
    ...(Object.keys(params).length ? { params } : {}),
  }));
  return output(doc);
}

/** Changes one parameter of a custom step; undefined removes it. */
export function setParam(text: string, i: number, name: string, value: Value): string {
  return setValue(text, ["steps", i, "params", name], value);
}

/** Removes a step, and with a hook its partner. */
export function removeStep(text: string, i: number): string {
  const steps = readPlan(text).view?.steps ?? [];
  const j = partnerOf(steps, i);
  const doc = load(text);
  const seq = stepList(doc);
  for (const k of (j === undefined ? [i] : [i, j]).sort((a, b) => b - a)) seq.items.splice(k, 1);
  return output(doc);
}

/** Moves a step one place up (-1) or down (1). */
export function moveStep(text: string, i: number, by: -1 | 1): string {
  const doc = load(text);
  const seq = stepList(doc);
  const j = i + by;
  if (i < 0 || j < 0 || i >= seq.items.length || j >= seq.items.length) return text;
  [seq.items[i], seq.items[j]] = [seq.items[j], seq.items[i]];
  return output(doc);
}

/** Changes a key of a step. Both halves of a hook keep naming the same thing. */
export function setStep(text: string, i: number, key: keyof Step | "retention", value: Value): string {
  const steps = readPlan(text).view?.steps ?? [];
  const j = key === "container" || key === "app" ? partnerOf(steps, i) : undefined;
  const doc = load(text);
  put(doc, ["steps", i, key], value);
  if (j !== undefined) put(doc, ["steps", j, key], value);
  return output(doc);
}

/** Wraps a plan as the start of a new template. */
export function templateFromPlan(plan: string): string {
  const name = readPlan(plan).view?.name;
  const body = plan.replace(/^---[ \t]*\n/, "").replace(/\s+$/, "").split("\n").map((l) => (l ? "  " + l : l)).join("\n");
  return `# Replace values that differ between installations with \${field_id}
# and describe each field under "fields".
template: 1
name: ${new Document(String(name ?? "New template")).toString({ lineWidth: 0 }).trim()}
fields: []
plan:
${body}
`;
}
