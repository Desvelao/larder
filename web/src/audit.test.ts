import { describe, expect, it } from "vitest";
import { addPage } from "./pages/Audit";
import type { AuditEntry } from "./types";

const entries = (...ids: number[]) => ids.map((id) => ({ id }) as AuditEntry);

describe("the audit list", () => {
  it("only adds older entries that follow what is shown", () => {
    const first = addPage(undefined, "a", 0, entries(9, 8));
    expect(addPage(first, "a", 8, entries(7))?.entries).toEqual(entries(9, 8, 7));
    // Another filter's page, and the same page twice, are dropped.
    expect(addPage(first, "b", 8, entries(7))).toBe(first);
    const longer = addPage(first, "a", 8, entries(7));
    expect(addPage(longer, "a", 8, entries(7))).toBe(longer);
    expect(addPage(longer, "b", 0, entries(3))).toEqual({ q: "b", entries: entries(3), more: false });
  });
});
