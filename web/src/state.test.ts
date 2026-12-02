import { describe, expect, it } from "vitest";
import { ago, bytes, duration } from "./format";
import { runToShow, situation } from "./state";
import type { PlanSummary, Status } from "./types";

const base: Status = { drives: [], trusted: [], ejected: [], run: null, errors: [], lastSuccess: null, lastByDrive: {},
  job: null, restoreChecks: {}, dataDir: "/srv/data", reminders: [], driveAges: {}, auto: [] };
const drive = (uuid: string, trustedName?: string) =>
  ({ uuid, label: uuid, filesystem: "ext4", sizeBytes: 1, readOnly: false, trustedName });
const plan: PlanSummary = {
  id: "p", name: "P",
  validation: { valid: true, errors: [], warnings: [], plan: { name: "P", target: { trusted_drives: ["local"], root: "" }, steps: [] } },
};

describe("situation", () => {
  it("prefers the plan's drive over any other", () => {
    const s = { ...base, drives: [drive("x"), drive("h", "local")] };
    expect(situation(s, plan).kind).toBe("ready");
  });
  it("blocks unknown drives and drives outside the plan", () => {
    expect(situation({ ...base, drives: [drive("x")] }, plan).kind).toBe("unknown");
    expect(situation({ ...base, drives: [drive("o", "offsite")] }, plan).kind).toBe("not-in-plan");
  });
  it("reports ejected and missing drives", () => {
    expect(situation({ ...base, ejected: [{ uuid: "h", label: "H", at: "" }] }, plan).kind).toBe("ejected");
    expect(situation(base, plan).kind).toBe("none");
  });
});

describe("runToShow", () => {
  const run = (status: string) => ({ ...base, run: { id: "1", status } }) as unknown as Status;
  it("always shows a running backup and hides a dismissed result", () => {
    expect(runToShow(run("running"), "1")).not.toBeNull();
    expect(runToShow(run("completed"), "1")).toBeNull();
    expect(runToShow(run("completed"), "")).not.toBeNull();
  });
});

describe("format", () => {
  it("formats sizes and times", () => {
    expect(bytes(512)).toBe("512 B");
    expect(bytes(40_600_000_000)).toBe("40.6 GB");
    expect(bytes(1_380_000_000_000)).toBe("1.38 TB");
    expect(duration(2340)).toBe("39 min");
    expect(ago(new Date(0).toISOString(), 3 * 86400_000)).toBe("3 days ago");
  });
});
