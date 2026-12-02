/** Shared set-up of the component tests, which run in jsdom. */
import { cleanup } from "@testing-library/react";
import { afterEach, vi } from "vitest";

afterEach(() => { cleanup(); vi.unstubAllGlobals(); vi.useRealTimers(); });

// jsdom has no modal dialogs.
HTMLDialogElement.prototype.showModal = function () { this.open = true; };

export interface Call { method: string; path: string; body?: Record<string, unknown>; headers: Record<string, string> }

/** Stands in for the server. A reply is [status, body]; "offline" fails the request. */
export function server(reply: (call: Call) => [number, unknown] | "offline") {
  const calls: Call[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    const call = {
      method: init.method!, path: url.replace(/^\/api/, ""), headers: init.headers as Record<string, string>,
      body: init.body ? JSON.parse(init.body as string) : undefined,
    };
    calls.push(call);
    const answer = reply(call);
    if (answer === "offline") throw new TypeError("network");
    return new Response(JSON.stringify(answer[1]), { status: answer[0] });
  });
  return calls;
}
