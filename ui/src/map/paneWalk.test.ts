import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const fetchMock = vi.fn();
vi.mock("../dom", () => ({
  fetchWithToken: (url: string, init?: RequestInit) => fetchMock(url, init),
}));

import { MapPaneController } from "./pane";
import { parseMapWalk } from "./wsWalk";
import type { SlimRoom } from "./types";

function jsonRes(body: unknown): Response {
  return {
    ok: true,
    json: async () => body,
    text: async () => JSON.stringify(body),
  } as unknown as Response;
}

function stubCanvas(): void {
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation(
    () =>
      new Proxy(
        { fillStyle: "", strokeStyle: "", lineWidth: 0, font: "", textAlign: "", textBaseline: "" },
        { get: (t, p) => (p in t ? (t as never)[p] : () => {}) },
      ) as unknown as CanvasRenderingContext2D,
  );
}

const room: SlimRoom = {
  z: "Z", t: 2, h: "Target", x: 2, y: 1, l: 0,
  e: [], d: [], ch: 0, se: [], p: false, i: null, s: false,
  dx: 0, dy: 0, dl: 0, img: 0, m: [], mb: [], g: [], gf: [],
};

interface PaneInternals {
  routeToCell: (
    cell: { z: string; x: number; y: number; l: number },
    room: SlimRoom,
    action: "insert" | "send",
  ) => Promise<void>;
}

describe("map pane server walk", () => {
  let pane: MapPaneController;
  let internals: PaneInternals;

  beforeEach(() => {
    stubCanvas();
    fetchMock.mockReset();
    pane = new MapPaneController({
      sessionID: 7,
      getActiveMapSetID: () => null,
    });
    document.body.appendChild(pane.root);
    internals = pane as unknown as PaneInternals;
  });

  afterEach(() => {
    pane.dispose();
    pane.root.remove();
    vi.restoreAllMocks();
  });

  // The "Route to …" line goes once the walk has arrived or stopped; the
  // toolbar progress is what shows a running walk.
  // The status line follows the walk the pane started, from its map_walk
  // messages: the hop in flight, a pause before a hazard with the step that
  // would enter it, and the arrival.
  it("follows its walk's progress in the status line until it arrives", async () => {
    fetchMock.mockImplementation((url: string) => {
      if (url === "/api/sessions/7/map-walk") {
        return Promise.resolve(jsonRes({ active: true, epoch: 1, job_id: 9, current: 0, total: 3, state: "running" }));
      }
      return Promise.resolve(jsonRes({ seen: false }));
    });
    await internals.routeToCell(room, room, "send");
    const status = () => pane.root.querySelector(".map-pane__status-text")?.textContent ?? "";
    expect(status()).toBe('Route to "Target": 1/3');
    pane.onMapWalk({ active: true, epoch: 1, job_id: 9, current: 1, total: 3, state: "running", revision: 2 });
    expect(status()).toBe('Route to "Target": 2/3');
    pane.onMapWalk({
      active: true, epoch: 1, job_id: 9, current: 1, total: 3, state: "paused", can_resume: true, revision: 3, stop_before_hazard: true,
      ahead: { zone: "Z", x: 0, y: 2, l: 0, hazard: "тест-слизни", step: 2 },
    });
    expect(status()).toBe('Route to "Target": 1/3, paused before a hazard (step 2)');
    pane.onMapWalk({ active: true, epoch: 1, job_id: 9, current: 2, total: 3, state: "running", revision: 4 });
    expect(status()).toBe('Route to "Target": 3/3');
    pane.onMapWalk({ active: false, epoch: 1, job_id: 9, current: 3, total: 3, state: "stopped", reason: "completed", reason_code: "mapper.walk.completed" });
    expect(status()).toBe('Arrived at "Target"');
  });

  // A placeholder has no name yet: the route to it is a route to "cell", as
  // its menu says («Go here: cell»), never to "".
  it("names an unnamed target 'cell' in the progress and arrival lines", async () => {
    fetchMock.mockImplementation((url: string) => {
      if (url === "/api/sessions/7/map-walk") {
        return Promise.resolve(jsonRes({ active: true, epoch: 1, job_id: 9, current: 0, total: 2, state: "running" }));
      }
      return Promise.resolve(jsonRes({ seen: false }));
    });
    const placeholder = { ...room, h: "", t: null, ph: true };
    await internals.routeToCell(placeholder, placeholder, "send");
    const status = () => pane.root.querySelector(".map-pane__status-text")?.textContent ?? "";
    expect(status()).toBe('Route to "cell": 1/2');
    pane.onMapWalk({ active: false, epoch: 1, job_id: 9, current: 2, total: 2, state: "stopped", reason: "completed", reason_code: "mapper.walk.completed" });
    expect(status()).toBe('Arrived at "cell"');
  });

  it("names its walk's stop in the status line, and leaves another walk's progress alone", async () => {
    fetchMock.mockImplementation((url: string) => {
      if (url === "/api/sessions/7/map-walk") {
        return Promise.resolve(jsonRes({ active: true, epoch: 1, job_id: 9, current: 0, total: 3, state: "running" }));
      }
      return Promise.resolve(jsonRes({ seen: false }));
    });
    await internals.routeToCell(room, room, "send");
    const status = () => pane.root.querySelector(".map-pane__status-text")?.textContent ?? "";
    pane.onMapWalk({ active: true, epoch: 1, job_id: 9, current: 1, total: 3, state: "stopping", revision: 2 });
    expect(status()).toBe('Route to "Target": stopping at 1/3');
    pane.onMapWalk({ active: false, epoch: 1, job_id: 9, current: 1, total: 3, state: "stopped", reason: "stopped" });
    expect(status()).toBe('Route to "Target" ended: stopped');
    // A walk this pane did not start (the agent's) moves only the counter.
    pane.onMapWalk({ active: true, epoch: 1, job_id: 10, current: 0, total: 4, state: "running" });
    expect(status()).toBe('Route to "Target" ended: stopped');
    const progress = pane.root.querySelector<HTMLElement>(".map-pane__walk-progress")!;
    expect(progress.textContent).toBe("Walk 1/4");
    expect(progress.querySelector(".map-pane__walk-progress-count")?.textContent).toBe("1/4");
    expect(progress.querySelector(".map-pane__walk-progress-word")?.textContent).toBe("Walk ");
  });

  // A walk that failed before its start reply keeps its reason; the
  // conditional-trap note joins it.
  it("keeps a failed walk's reason when the start reply comes later", async () => {
    let reply!: (r: Response) => void;
    fetchMock.mockImplementation((url: string) => {
      if (url === "/api/sessions/7/map-walk") return new Promise<Response>((resolve) => { reply = resolve; });
      return Promise.resolve(jsonRes({ seen: false }));
    });
    const started = internals.routeToCell(room, room, "send");
    await new Promise((resolve) => setTimeout(resolve, 0));
    pane.onMapWalk({ active: false, epoch: 1, job_id: 9, current: 0, total: 3, state: "stopped", reason: "Blocked by a gate" });
    reply(jsonRes({ active: true, epoch: 1, job_id: 9, current: 0, total: 3, state: "running", conditions: ["fly = 1"] }));
    await started;
    const status = pane.root.querySelector(".map-pane__status-text")?.textContent ?? "";
    expect(status).toContain("Blocked by a gate");
    expect(status).toContain("fly = 1");
    expect(status).not.toContain("Route to");
  });

  // A conditional death trap the walk went through stays named after it ends.
  it("keeps the conditional-trap note when the walk ends", async () => {
    fetchMock.mockImplementation((url: string) => {
      if (url === "/api/sessions/7/map-walk") {
        return Promise.resolve(jsonRes({ active: true, epoch: 1, job_id: 9, current: 0, total: 3, state: "running", conditions: ["fly = 1"] }));
      }
      return Promise.resolve(jsonRes({ seen: false }));
    });
    await internals.routeToCell(room, room, "send");
    const status = () => pane.root.querySelector(".map-pane__status-text")?.textContent ?? "";
    expect(status()).toContain('Route to "Target": 1/3');
    pane.onMapWalk({ active: false, epoch: 1, job_id: 9, current: 3, total: 3, state: "stopped", reason: "completed", reason_code: "mapper.walk.completed" });
    expect(status()).not.toContain("Route to");
    expect(status()).toContain("fly = 1");
  });

  it("starts the paced server walk and renders its progress", async () => {
    fetchMock.mockImplementation((url: string) => {
      if (url === "/api/sessions/7/map-walk") {
        return Promise.resolve(jsonRes({ active: true, job_id: 9, current: 0, total: 3, state: "running" }));
      }
      return Promise.resolve(jsonRes({ seen: false }));
    });

    await internals.routeToCell(room, room, "send");

    expect(fetchMock).toHaveBeenCalledWith(
      "/api/sessions/7/map-walk",
      expect.objectContaining({ method: "POST" }),
    );
    const call = fetchMock.mock.calls.find(([url]) => url === "/api/sessions/7/map-walk");
    const init = call?.[1] as RequestInit;
    expect(JSON.parse(init.body as string)).toEqual({
      to: { zone: "Z", x: 2, y: 1, l: 0 },
    });
    const progress = pane.root.querySelector<HTMLElement>(".map-pane__walk-progress");
    expect(progress?.textContent).toBe("Walk 1/3");
    expect(progress?.title).toBe("Walk 1/3");
    const stop = pane.root.querySelector<HTMLButtonElement>(".map-pane__walk-stop");
    expect(stop?.hidden).toBe(false);
    expect(stop?.disabled).toBe(false);
  });

  it("keeps Stop available from websocket progress and posts a dedicated cancel", async () => {
    pane.onMapWalk({ active: true, job_id: 4, current: 1, total: 3, state: "running" });
    fetchMock.mockImplementation((url: string) => {
      if (url === "/api/sessions/7/map-walk/cancel") {
        return Promise.resolve(jsonRes({ active: false, job_id: 4, current: 1, total: 3, state: "stopped", reason: "cancelled by user" }));
      }
      return Promise.resolve(jsonRes({ seen: false }));
    });

    pane.root.querySelector<HTMLButtonElement>(".map-pane__walk-stop")?.click();
    await vi.waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/sessions/7/map-walk/cancel",
        { method: "POST" },
      );
    });

    await vi.waitFor(() => {
      expect(pane.root.querySelector<HTMLButtonElement>(".map-pane__walk-stop")?.hidden).toBe(true);
    });
  });

  it("distinguishes a delayed opener from ordinary movement progress", () => {
    pane.onMapWalk({ active: true, job_id: 4, current: 1, total: 3, state: "waiting_open" });
    expect(pane.root.querySelector(".map-pane__walk-progress")?.textContent)
      .toBe("Opening passage before step 2/3…");
    expect(pane.root.querySelector<HTMLButtonElement>(".map-pane__walk-stop")?.disabled).toBe(false);
  });

  it("renders a paused walk and resumes only when the server permits it", async () => {
    pane.onMapWalk({ active: true, job_id: 4, current: 1, total: 3, state: "paused", reason: "movement refused", can_resume: false });
    const resume = pane.root.querySelector<HTMLButtonElement>(".map-pane__walk-resume");
    expect(pane.root.querySelector(".map-pane__walk-progress")?.textContent).toBe("Walk 1/3: movement refused");
    expect(pane.root.querySelector<HTMLElement>(".map-pane__walk-progress")?.title).toBe("Walk 1/3: movement refused");
    expect(resume?.hidden).toBe(false);
    expect(resume?.disabled).toBe(true);
		expect(pane.root.querySelector<HTMLButtonElement>(".map-pane__walk-stop")?.hidden).toBe(false);

    pane.onMapWalk({ active: true, job_id: 4, current: 1, total: 3, state: "paused", reason: "movement refused", can_resume: true });
    fetchMock.mockResolvedValue(jsonRes({ active: true, job_id: 5, current: 0, total: 2, state: "running" }));
    resume?.click();
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledWith(
      "/api/sessions/7/map-walk/resume", { method: "POST" },
    ));
  });

  it("rejects a stale paused eligibility snapshot by revision", () => {
    pane.onMapWalk({ active: true, job_id: 4, current: 1, total: 3, state: "paused", can_resume: false, revision: 10 });
    pane.onMapWalk({ active: true, job_id: 4, current: 1, total: 3, state: "paused", can_resume: true, revision: 11 });
    pane.onMapWalk({ active: true, job_id: 4, current: 1, total: 3, state: "paused", can_resume: false, revision: 10 });

    expect(pane.root.querySelector<HTMLButtonElement>(".map-pane__walk-resume")?.disabled).toBe(false);
  });

  it("does not resurrect a completed walk from a delayed REST response", () => {
    pane.onMapWalk({ active: true, job_id: 12, current: 0, total: 1, state: "running" });
    pane.onMapWalk({ active: false, job_id: 12, current: 1, total: 1, state: "stopped", reason: "completed" });
    pane.onMapWalk({ active: true, job_id: 12, current: 0, total: 1, state: "running" });

    expect(pane.root.querySelector<HTMLButtonElement>(".map-pane__walk-stop")?.hidden).toBe(true);
  });

  it("does not leave a localized completed reason in the status line (Russian)", () => {
    pane.dispose(); pane.root.remove();
    pane = new MapPaneController({ sessionID: 7, getActiveMapSetID: () => null, locale: "ru" });
    document.body.appendChild(pane.root);
    pane.onMapWalk({ active: true, job_id: 3, current: 0, total: 1, state: "running" });
    pane.onMapWalk(parseMapWalk({
      walk_active: false, walk_job_id: 3, walk_current: 1, walk_total: 1, walk_state: "stopped",
      walk_reason: "завершено", walk_reason_code: "mapper.walk.completed",
    }));
    expect(pane.root.querySelector(".map-pane__status-text")?.textContent ?? "").not.toContain("завершено");
  });

  it("accepts a reused job id from a newer MUD session epoch", () => {
    pane.onMapWalk({ active: true, epoch: 41, job_id: 1, current: 0, total: 1, state: "running" });
    pane.onMapWalk({ active: false, epoch: 41, job_id: 1, current: 1, total: 1, state: "stopped" });
    pane.onMapWalk({ active: true, epoch: 42, job_id: 1, current: 0, total: 1, state: "running" });

    expect(pane.root.querySelector<HTMLButtonElement>(".map-pane__walk-stop")?.hidden).toBe(false);
  });

  it("does not roll active progress backward from a delayed REST or restore snapshot", () => {
    pane.onMapWalk({ active: true, epoch: 41, job_id: 8, current: 1, total: 3, state: "running" });
    pane.onMapWalk({ active: true, epoch: 41, job_id: 8, current: 0, total: 3, state: "running" });

    expect(pane.root.querySelector(".map-pane__walk-progress")?.textContent).toBe("Walk 2/3");
  });

  it("does not replace stopping state with an older running snapshot", () => {
    pane.onMapWalk({ active: true, epoch: 41, job_id: 8, current: 1, total: 3, state: "stopping" });
    pane.onMapWalk({ active: true, epoch: 41, job_id: 8, current: 1, total: 3, state: "running" });

    expect(pane.root.querySelector(".map-pane__walk-progress")?.textContent).toBe("Stopping 1/3");
  });

  it("clears a cached active walk from an explicit no-active reconnect snapshot", () => {
    pane.onMapWalk({ active: true, epoch: 41, job_id: 8, current: 0, total: 3, state: "running" });
    pane.onMapWalk({ active: false, epoch: 41, job_id: 8, current: 0, total: 0, state: "stopped" });

    expect(pane.root.querySelector<HTMLButtonElement>(".map-pane__walk-stop")?.hidden).toBe(true);
    expect(pane.root.querySelector<HTMLElement>(".map-pane__walk-progress")?.title).toBe("");
  });

  it("ignores a delayed id-zero inactive response after a live job starts", () => {
    pane.onMapWalk({ active: true, epoch: 41, job_id: 9, current: 0, total: 2, state: "running", revision: 1 });
    pane.onMapWalk({ active: false, epoch: 41, job_id: 0, current: 0, total: 0, state: "stopped", reason: "no paused route" });
    expect(pane.root.querySelector<HTMLButtonElement>(".map-pane__walk-stop")?.hidden).toBe(false);
  });

  it("accepts an id-zero inactive state for a pristine session", () => {
    pane.onMapWalk({ active: false, epoch: 41, job_id: 0, current: 0, total: 0, state: "stopped" });
    expect(pane.root.querySelector<HTMLButtonElement>(".map-pane__walk-stop")?.hidden).toBe(true);
  });

  it("ignores an older active job after a newer active job", () => {
    pane.onMapWalk({ active: true, epoch: 41, job_id: 9, current: 0, total: 2, state: "running" });
    pane.onMapWalk({ active: true, epoch: 41, job_id: 8, current: 0, total: 3, state: "running" });
    expect(pane.root.querySelector(".map-pane__walk-progress")?.textContent).toBe("Walk 1/2");
  });

  it("ignores an older cancel response while a newer job is active", () => {
    pane.onMapWalk({ active: true, epoch: 41, job_id: 9, current: 0, total: 2, state: "running" });
    pane.onMapWalk({ active: false, epoch: 41, job_id: 8, current: 0, total: 2, state: "stopped", reason: "cancelled" });
    expect(pane.root.querySelector<HTMLButtonElement>(".map-pane__walk-stop")?.hidden).toBe(false);
  });

  it("uses an inactive restore high-water to reject a delayed same-job start", () => {
    pane.onMapWalk({ active: false, epoch: 41, job_id: 8, current: 0, total: 0, state: "stopped" });
    pane.onMapWalk({ active: true, epoch: 41, job_id: 8, current: 0, total: 2, state: "running" });
    expect(pane.root.querySelector<HTMLButtonElement>(".map-pane__walk-stop")?.hidden).toBe(true);
  });
});
