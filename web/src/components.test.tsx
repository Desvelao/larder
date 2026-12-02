// @vitest-environment jsdom
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { EncryptDrive } from "./encryption";
import { Account } from "./pages/Account";
import { Dashboard } from "./pages/Dashboard";
import { FileActions } from "./fileActions";
import { History } from "./pages/History";
import { server } from "./test/dom";
import type { Status } from "./types";
import { ConfirmPassword, isAtEnd, logPlaceholder, RunLog } from "./ui";
import { YamlEditor } from "./yamlEditor";

const type = (label: string | RegExp, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });
const button = (name: string | RegExp) => screen.getByRole("button", { name }) as HTMLButtonElement;

describe("ConfirmPassword", () => {
  it("stays open until the action succeeds", async () => {
    let accept = false;
    const confirm = vi.fn(async (_: string) => { if (!accept) throw new Error("wrong password"); });
    const close = vi.fn();
    render(<ConfirmPassword title="Sure?" description="" confirm="Do it" onConfirm={confirm} onClose={close} />);
    type("Your password", "secret");
    fireEvent.click(button("Do it"));
    await screen.findByText("wrong password");
    expect(close).not.toHaveBeenCalled();
    accept = true;
    fireEvent.click(button("Do it"));
    await waitFor(() => expect(close).toHaveBeenCalledOnce());
    expect(confirm).toHaveBeenLastCalledWith("secret");
  });
});

describe("RunLog", () => {
  it("shows the log of a finished run", async () => {
    server(({ path }) => [200, path.endsWith("offset=0") ? { text: "line one", offset: 8 } : { text: "", offset: 8 }]);
    render(<RunLog id="r" live={false} />);
    await screen.findByText("line one");
  });

  it("says that there is no log", async () => {
    server(() => [200, { text: "", offset: 0 }]);
    render(<RunLog id="r" live={false} />);
    await screen.findByText("No log.");
  });

  it("shows an error and tries again", async () => {
    let up = false;
    server(({ path }) => {
      if (!up) return [500, { error: "disk trouble" }];
      return [200, path.endsWith("offset=0") ? { text: "back", offset: 4 } : { text: "", offset: 4 }];
    });
    render(<RunLog id="r" live={false} />);
    await screen.findByText(/disk trouble/);
    up = true;
    fireEvent.click(button("Try again"));
    await screen.findByText("back");
    expect(screen.queryByText(/disk trouble/)).toBeNull();
  });

  it("follows only at the end", () => {
    expect(isAtEnd({ scrollHeight: 500, scrollTop: 400, clientHeight: 100 })).toBe(true);
    expect(isAtEnd({ scrollHeight: 500, scrollTop: 100, clientHeight: 100 })).toBe(false);
    expect(logPlaceholder(true, { loaded: true })).toBe("Waiting for the log…");
  });
});

const drive = {
  uuid: "u", label: "STICK", filesystem: "ext4", sizeBytes: 1000, totalBytes: 1000, freeBytes: 900,
  mountPoint: "/media/x", readOnly: false, trustedName: "usb",
};
const status = (change: object = {}, driveChange: object = {}) => ({
  drives: [{ ...drive, ...driveChange }], trusted: [], ejected: [], run: null, errors: [], lastSuccess: null,
  lastByDrive: {}, reminders: [], driveAges: {}, auto: [], job: null, restoreChecks: {}, dataDir: "/data", ...change,
}) as unknown as Status;
const plan = {
  id: "p", name: "Plan", validation: { valid: true, errors: [], warnings: [], plan: { target: { trusted_drives: ["usb"] }, checks: {}, steps: [] } },
};
const estimate = { validation: plan.validation, driveName: "usb", fits: true, neededBytes: 10, freeBytes: 900, minFreeAfter: 0, totalBytes: 1000, steps: [] };

describe("the Backup button", () => {
  const show = async (s: Status, dryRun: [number, unknown] = [200, estimate], plans: unknown[] = [plan]) => {
    server(({ path }) => (path.startsWith("/plans/") ? dryRun : path === "/plans" ? [200, plans] : [200, []]));
    render(<Dashboard status={s} reload={async () => {}} />);
    await screen.findByRole("option", { name: /Plan/ });
  };

  it("starts a backup to a ready drive", async () => {
    await show(status());
    await screen.findByText(/This backup needs about/);
    expect(button("Back up to USB").disabled).toBe(false);
  });

  for (const [why, s, dryRun] of [
    ["the drive is read-only", status({}, { readOnly: true }), undefined],
    ["the drive has an error", status({}, { error: "bad" }), undefined],
    ["a job is running", status({ job: { status: "running" } }), undefined],
    ["the backup does not fit", status(), [200, { ...estimate, fits: false }]],
  ] as [string, Status, [number, unknown]?][]) {
    it(`is off when ${why}`, async () => {
      await show(s, dryRun);
      await waitFor(() => expect(button("Back up to USB").disabled).toBe(true));
    });
  }

  it("is off for a plan that is not valid", async () => {
    await show(status(), undefined, [{ ...plan, validation: { ...plan.validation, valid: false, errors: [{ message: "no" }] } }]);
    expect(button("Back up to USB").disabled).toBe(true);
  });

  it("offers to estimate again after a failure", async () => {
    await show(status(), [500, { error: "no answer" }]);
    await screen.findByText(/could not be estimated: no answer/);
    expect(button("Check again").disabled).toBe(false);
    expect(screen.queryByText("Estimating this backup…")).toBeNull();
  });

  it("shows why the drive could not be checked, and no size", async () => {
    await show(status(), [200, { ...estimate, driveError: "not readable", neededBytes: 0 }]);
    await screen.findByText(/not readable/);
    expect(screen.queryByText(/needs about/)).toBeNull();
  });
});

describe("a new recovery key", () => {
  it("is kept while moving between pages, until the drive is trusted", async () => {
    server(({ path }) => {
      if (path === "/drives/candidates") return [200, [{ id: "c", model: "M", sizeBytes: 1, label: "L", filesystem: "", confirm: "1 B L" }]];
      if (path === "/drives/format") return [200, { uuid: "u", name: "safe", key: "AAAA-BBBB" }];
      return [200, {}];
    });
    const listening = vi.spyOn(window, "addEventListener");
    const removed = vi.spyOn(window, "removeEventListener");
    const first = render(<EncryptDrive onDone={async () => {}} />);
    fireEvent.click(button("Look for drives"));
    fireEvent.click(await screen.findByRole("button", { name: "Choose" }));
    type(/Name/, "safe");
    type(/To confirm/, "1 B L");
    fireEvent.click(button("Erase and encrypt…"));
    type("Your password", "secret");
    fireEvent.click(button("Erase and encrypt"));
    await screen.findByText("AAAA-BBBB");
    expect(listening).toHaveBeenCalledWith("beforeunload", expect.any(Function));

    // Leaving the page and coming back.
    first.unmount();
    render(<EncryptDrive onDone={async () => {}} />);
    screen.getByText("AAAA-BBBB");
    expect(button("Trust this drive").disabled).toBe(true);
    fireEvent.click(screen.getByLabelText(/I have printed or saved/));
    fireEvent.click(button("Trust this drive"));
    type("Your password", "secret");
    fireEvent.click(screen.getAllByRole("button", { name: "Trust this drive" })[1]);
    await waitFor(() => expect(screen.queryByText("AAAA-BBBB")).toBeNull());
    expect(removed).toHaveBeenCalledWith("beforeunload", expect.any(Function));
  });
});

describe("History", () => {
  const run = (n: number) => ({
    id: `2026${String(n).padStart(4, "0")}-000000-abcdef`, planName: `Plan ${n}`, driveName: "usb", status: "completed",
    startedAt: "2026-01-01T00:00:00Z", startedBy: "admin", filesAdded: 0, filesUpdated: 0, filesDeleted: 0, steps: [],
  });

  it("pages back past the newest 200 runs", async () => {
    const newest = Array.from({ length: 200 }, (_, i) => run(1000 - i));
    server(({ path }) => [200, path.startsWith("/runs?before=20260801-") ? [run(5)] : path === "/runs" ? newest : { text: "", offset: 0 }]);
    render(<History />);
    fireEvent.click(await screen.findByRole("button", { name: "Older runs" }));
    await screen.findByText(/Plan 5 ·/);
    await waitFor(() => expect(screen.queryByRole("button", { name: "Older runs" })).toBeNull());
  });

  it("says when a linked run does not exist", async () => {
    server(({ path }) => (path === "/runs" ? [200, [run(1)]] : [404, { code: "not_found", error: "no such run" }]));
    render(<History selected="20990101-000000-zzzzzz" />);
    await screen.findByText("Run not found");
  });
});

describe("YamlEditor", () => {
  it("tells keyboard users how to leave it", () => {
    render(<YamlEditor label="Plan" title="p.yaml" status="" badLines={new Set()} text="a: 1" onChange={() => {}} />);
    const hint = document.getElementById(screen.getByRole("textbox", { name: "Plan" }).getAttribute("aria-describedby")!);
    expect(hint?.textContent).toMatch(/Esc, then Tab/);
  });
});

describe("FileActions", () => {
  it("renames and deletes with the password", async () => {
    const calls = server(() => [200, {}]);
    const done = vi.fn();
    render(<FileActions route="plans" what="plan" id="old" hash="h1" onDone={done} />);
    fireEvent.click(button("Rename"));
    type("New file name", "fresh");
    type("Your password", "secret");
    fireEvent.click(button("Rename plan"));
    await waitFor(() => expect(done).toHaveBeenCalledWith("fresh"));
    expect(calls[0]).toMatchObject({ method: "POST", path: "/plans/old/rename", body: { to: "fresh", password: "secret" } });
    fireEvent.click(button("Delete"));
    type("Your password", "secret");
    fireEvent.click(button("Delete plan"));
    await waitFor(() => expect(done).toHaveBeenCalledWith(""));
    expect(calls[1]).toMatchObject({ path: "/plans/old/delete", body: { hash: "h1", password: "secret" } });
  });

  it("waits for unsaved changes to be saved", () => {
    render(<FileActions route="templates" what="template" id="t" disabled onDone={() => {}} />);
    expect(button("Rename").disabled && button("Delete").disabled).toBe(true);
  });
});

describe("Account", () => {
  it("changes your own password, confirmed with the current one", async () => {
    vi.stubGlobal("matchMedia", () => ({ matches: false }));
    const calls = server(() => [200, {}]);
    render(<Account info={{ setupRequired: false, user: { id: 1, username: "sam", role: "operator" }, subnets: null, tls: false }} />);
    type("New password (10+ characters)", "a-new-password");
    fireEvent.click(button("Change password"));
    type("Your password", "old-password");
    fireEvent.click(screen.getAllByRole("button", { name: "Change password" }).at(-1)!);
    await screen.findByText("Saved.");
    expect(calls).toMatchObject([{ method: "POST", path: "/password", body: { current: "old-password", new: "a-new-password" } }]);
  });
});
