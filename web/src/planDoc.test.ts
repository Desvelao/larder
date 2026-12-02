import { describe, expect, it } from "vitest";
import { parse } from "yaml";
import { addStep, moveStep, partnerOf, readPlan, removeStep, setStep, setValue, templateFromPlan, addCustomStep, setParam } from "./planDoc";
import type { CustomStepType } from "./types";

const plan = `# My plan
version: 1
name: Test # the name

target:
  # trusted ones
  trusted_drives: [larder]

steps:
  - name: Docs
    type: copy
    source: /srv/data/documents # live data
    dest: Documents/
    exclude: ["*.tmp"]
  # about the check
  - name: Verify
    type: verify
    sample_files: 5
`;

const steps = (text: string) => readPlan(text).view!.steps;

describe("planDoc", () => {
  it("changes one value and keeps comments and layout", () => {
    expect(setValue(plan, ["name"], "Renamed")).toBe(plan.replace("name: Test", "name: Renamed"));
    expect(setStep(plan, 0, "source", "/srv/data/other")).toBe(plan.replace("/srv/data/documents", "/srv/data/other"));
    expect(setValue(plan, ["target", "trusted_drives"], ["larder", "offsite"])).toBe(
      plan.replace("[larder]", "[larder, offsite]"));
  });

  it("keeps text as text", () => {
    for (const v of ["123", "true", "null", "a: b", "# x", "[1]", ""]) {
      expect(parse(setValue(plan, ["name"], v)).name).toBe(v);
    }
  });

  it("creates and removes nested keys", () => {
    const on = setValue(plan, ["checks", "min_free_after"], "5GB");
    expect(parse(on).checks).toEqual({ min_free_after: "5GB" });
    expect(parse(setValue(on, ["checks", "min_free_after"], undefined)).checks).toBeUndefined();
    const kept = setStep(plan, 0, "retention", { keep_last: 3 });
    expect(parse(kept).steps[0].retention).toEqual({ keep_last: 3 });
    expect(setStep(kept, 0, "retention", undefined)).toBe(plan);
  });

  it("moves steps with their comments", () => {
    const moved = moveStep(plan, 1, -1);
    expect(steps(moved).map((s) => s.name)).toEqual(["Verify", "Docs"]);
    expect(moved).toContain("# about the check");
    expect(moved).toContain("# live data");
    expect(moveStep(plan, 0, -1)).toBe(plan);
  });

  it("adds a hook with its partner and keeps them together", () => {
    let text = addStep(plan, "container_stop");
    expect(steps(text).map((s) => s.type)).toEqual(["copy", "verify", "container_stop", "container_start"]);
    text = setStep(text, 2, "container", "app");
    expect(steps(text)[3].container).toBe("app");
    expect(partnerOf(steps(text), 3)).toBe(2);
    text = moveStep(moveStep(text, 2, -1), 1, -1);
    text = setStep(text, 3, "container", "db");
    expect(steps(text).filter((s) => s.container === "db")).toHaveLength(2);
    expect(steps(removeStep(text, 0)).map((s) => s.type)).toEqual(["copy", "verify"]);
  });

  it("names new steps uniquely and fills an empty plan", () => {
    let text = addStep("version: 1\nname: x\nsteps: []\n", "copy");
    text = addStep(text, "copy");
    expect(steps(text).map((s) => s.name)).toEqual(["Copy folder", "Copy folder 2"]);
    expect(text).toContain("steps:\n  - name: Copy folder\n");
    expect(steps(addStep("name: x\n", "maintenance_on")).map((s) => s.app)).toEqual(["nextcloud", "nextcloud"]);
  });

  it("does not leave quotes around a value typed into a new step", () => {
    const text = setStep(addStep(plan, "container_stop"), 2, "container", "app");
    expect(text.match(/container: app\n/g)).toHaveLength(2);
  });

  it("keeps unknown keys", () => {
    expect(setValue(plan + "    surprise: 1\n", ["name"], "y")).toContain("surprise: 1");
  });

  it("reports syntax errors with the line", () => {
    expect(readPlan("a: 1\nb: [\n").error?.line).toBeGreaterThan(1);
    expect(readPlan("- a\n").error).toBeDefined();
    expect(readPlan("").view?.steps).toEqual([]);
  });

  it("wraps a plan as a template", () => {
    const t = parse(templateFromPlan(plan));
    expect(t.template).toBe(1);
    expect(t.name).toBe("Test");
    expect(t.plan).toEqual(parse(plan));
  });
});

describe("custom steps", () => {
  const type: CustomStepType = {
    id: "export", title: "Export", kind: "file", network: false, hasUndo: false,
    params: [{ id: "app", label: "App", type: "text", required: true }, { id: "level", label: "Level", type: "number" }],
  };

  it("adds a step with its required parameters", () => {
    const text = addCustomStep(addCustomStep("steps: []\n", type), type);
    const steps = readPlan(text).view!.steps;
    expect(steps[0]).toEqual({ name: "Export", type: "custom:export", dest: "", params: { app: "" } });
    expect(steps[1].name).toBe("Export 2");
    expect(addCustomStep("steps: []\n", { ...type, kind: "action", params: [] })).not.toMatch(/dest|params/);
  });

  it("sets and removes parameters", () => {
    let text = setParam("steps:\n  - {name: E, type: custom:export}\n", 0, "level", 3);
    expect(readPlan(text).view!.steps[0].params).toEqual({ level: 3 });
    text = setParam(text, 0, "level", undefined);
    expect(readPlan(text).view!.steps[0].params).toBeUndefined();
  });
});

describe("malformed steps", () => {
  it("are shown without the values of the wrong kind", () => {
    const text = [
      "target: {trusted_drives: [a, {toString: 1}]}",
      "steps:",
      "  - {name: {a: 1}, type: 5, source: [x], keep_last: {a: 1}, exclude: [1, {b: 2}], params: [1], retention: {keep_last: {c: 1}}}",
      "  - {type: {startsWith: x}, sample_files: many}",
      "  - just text",
    ].join("\n");
    const view = readPlan(text).view!;
    expect(view.target.trusted_drives).toEqual(["a"]);
    expect(view.steps).toEqual([
      { type: "5", exclude: ["1"], params: {}, retention: {} },
      {},
      {},
    ]);
    // The edits still work on such a text.
    expect(() => removeStep(text, 0)).not.toThrow();
    expect(() => addStep(text, "copy")).not.toThrow();
  });
});
