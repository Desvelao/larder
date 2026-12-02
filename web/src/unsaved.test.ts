import { afterEach, describe, expect, it, vi } from "vitest";
import { confirmDiscard, holdUnsaved, leaves } from "./unsaved";

afterEach(() => vi.unstubAllGlobals());

describe("unsaved edits", () => {
  it("are asked about only while there are some", () => {
    const confirm = vi.fn(() => false);
    const events = { addEventListener: vi.fn(), removeEventListener: vi.fn() };
    vi.stubGlobal("window", { confirm, ...events });
    expect(confirmDiscard()).toBe(true);
    const release = holdUnsaved();
    expect(events.addEventListener).toHaveBeenCalledWith("beforeunload", expect.any(Function));
    expect(confirmDiscard()).toBe(false);
    confirm.mockReturnValue(true);
    expect(confirmDiscard()).toBe(true);
    release();
    expect(events.removeEventListener).toHaveBeenCalledWith("beforeunload", expect.any(Function));
    confirm.mockClear();
    expect(confirmDiscard()).toBe(true);
    expect(confirm).not.toHaveBeenCalled();
  });

  it("are lost by leaving the page or opening another item", () => {
    expect(leaves("#/plan/a", "#/history")).toBe(true);
    expect(leaves("#/plan/a", "#/plan/b")).toBe(true);
    expect(leaves("#/plan", "#/templates/+new")).toBe(true);
    expect(leaves("#/plan/a", "#/plan/a")).toBe(false);
    // The Plan link in the menu keeps the open plan.
    expect(leaves("#/plan/a", "#/plan")).toBe(false);
  });
});
