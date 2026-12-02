import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { checkLater } from "./validation";

beforeEach(() => { vi.useFakeTimers(); });
afterEach(() => { vi.useRealTimers(); });

describe("checkLater", () => {
  it("drops a late reply about older text", async () => {
    const done = vi.fn();
    const failed = vi.fn();
    let answer = (_: string) => {};
    const cancel = checkLater(() => new Promise<string>((resolve) => { answer = resolve; }), done, failed);
    await vi.advanceTimersByTimeAsync(500);
    cancel(); // the text changed while the request was out
    answer("old");
    await vi.advanceTimersByTimeAsync(0);
    expect(done).not.toHaveBeenCalled();
    expect(failed).not.toHaveBeenCalled();
  });

  it("clears an earlier error on success", async () => {
    let error = "";
    const set = (e: string) => { error = e; };
    checkLater(() => Promise.reject(new Error("offline")), () => {}, set);
    await vi.advanceTimersByTimeAsync(500);
    expect(error).toBe("offline");
    checkLater(() => Promise.resolve(1), () => {}, set);
    await vi.advanceTimersByTimeAsync(500);
    expect(error).toBe("");
  });

  it("waits for typing to pause", async () => {
    const check = vi.fn(() => Promise.resolve(1));
    checkLater(check, () => {}, () => {})();
    await vi.advanceTimersByTimeAsync(1000);
    expect(check).not.toHaveBeenCalled();
  });
});
