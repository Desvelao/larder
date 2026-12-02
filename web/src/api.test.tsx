// @vitest-environment jsdom
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { api, ApiError, handleSignOut, OFFLINE, retryFirst, useAction, useLoad } from "./api";
import { server } from "./test/dom";

describe("api", () => {
  it("sends the CSRF header, and JSON only with changes", async () => {
    const calls = server(() => [200, {}]);
    await api("GET", "/status");
    await api("POST", "/runs", { plan: "a" });
    expect(calls[0].headers).toEqual({ "X-Backup-Panel": "1" });
    expect(calls[0].body).toBeUndefined();
    expect(calls[1].headers).toEqual({ "X-Backup-Panel": "1", "Content-Type": "application/json" });
    expect(calls[1].body).toEqual({ plan: "a" });
  });

  it("says when the server is out of reach", async () => {
    server(() => "offline");
    await expect(api("GET", "/status")).rejects.toMatchObject({ status: 0, code: "offline", message: OFFLINE });
  });

  it("signs out only when the session is gone", async () => {
    const signedOut = vi.fn();
    handleSignOut(signedOut);
    let code = "wrong_credentials";
    server(() => [401, { code, error: "no" }]);
    await expect(api("POST", "/login")).rejects.toBeInstanceOf(ApiError);
    expect(signedOut).not.toHaveBeenCalled();
    code = "unauthorized";
    await expect(api("GET", "/status")).rejects.toThrow("no");
    expect(signedOut).toHaveBeenCalledOnce();
    handleSignOut(() => {});
  });
});

describe("useLoad", () => {
  it("never shows the reply for an earlier path", async () => {
    const waiting: Record<string, (value: Response) => void> = {};
    vi.stubGlobal("fetch", (url: string) => new Promise<Response>((resolve) => { waiting[url] = resolve; }));
    const hook = renderHook(({ path }) => useLoad<string>(path), { initialProps: { path: "/a" } });
    hook.rerender({ path: "/b" });
    await act(async () => waiting["/api/b"](new Response('"B"')));
    await waitFor(() => expect(hook.result.current.data).toBe("B"));
    await act(async () => waiting["/api/a"](new Response('"A"')));
    expect(hook.result.current.data).toBe("B");
  });

  it("keeps the last data when a reload fails", async () => {
    let up = true;
    server(() => (up ? [200, "data"] : "offline"));
    const hook = renderHook(() => useLoad<string>("/x"));
    await waitFor(() => expect(hook.result.current.data).toBe("data"));
    up = false;
    await act(() => hook.result.current.reload());
    expect(hook.result.current).toMatchObject({ data: "data", error: OFFLINE });
  });
});

describe("useLoad retries", () => {
  it("tries a failed one-off load again, waiting longer each time", async () => {
    vi.useFakeTimers();
    try {
      const replies = ["offline", "offline", "ok"];
      const calls = server(() => (replies.shift() === "ok" ? [200, "data"] : "offline"));
      const hook = renderHook(() => useLoad<string>("/x"));
      await act(async () => { await vi.advanceTimersByTimeAsync(0); });
      expect(hook.result.current.error).toBe(OFFLINE);
      await act(async () => { await vi.advanceTimersByTimeAsync(retryFirst); });
      expect(calls.length).toBe(2);
      await act(async () => { await vi.advanceTimersByTimeAsync(retryFirst); });
      expect(calls.length).toBe(2); // the second wait is twice as long
      await act(async () => { await vi.advanceTimersByTimeAsync(retryFirst); });
      expect(hook.result.current.data).toBe("data");
      await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
      expect(calls.length).toBe(3);
    } finally {
      vi.useRealTimers();
    }
  });

  it("does not repeat a request the server refused", async () => {
    vi.useFakeTimers();
    try {
      const calls = server(() => [404, { code: "not_found", error: "no such plan" }]);
      const hook = renderHook(() => useLoad<string>("/x"));
      await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
      expect([calls.length, hook.result.current.error]).toEqual([1, "no such plan"]);
    } finally {
      vi.useRealTimers();
    }
  });
});

describe("useAction", () => {
  it("reports failure and clears it on the next try", async () => {
    const hook = renderHook(() => useAction());
    let ok: boolean | undefined;
    await act(async () => { ok = await hook.result.current.run(async () => { throw new Error("broke"); }); });
    expect([ok, hook.result.current.error, hook.result.current.busy]).toEqual([false, "broke", false]);
    await act(async () => { ok = await hook.result.current.run(async () => {}); });
    expect([ok, hook.result.current.error]).toEqual([true, ""]);
  });
});
