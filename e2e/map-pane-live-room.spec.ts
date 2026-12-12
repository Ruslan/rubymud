// The map pane must know the room the player is standing in even when that
// room's block reached mudhost before the browser attached to the session.
//
// The page's WebSocket opens before the player connects, attached to no
// session. The connect button POSTs /connect, which starts the session's read
// loop at once; only then does the page send `attach`. The MUD's first room
// block is usually parsed — and its `room` broadcast sent to zero clients —
// before that attach arrives, and the pane had fetched map-live-room before
// connect. Record room then stayed disabled ("no live room received yet") in
// two of three demo runs. Here the page's `attach` is held until mudhost has
// parsed the start room, so the order is the losing one every time.
import { expect, test } from "@playwright/test";

import { LiveStack } from "./live-stack";
import { loadWalk } from "./walk-replay";

const WALK = "e2e/fixtures/demo/demo-route.json";

let current: LiveStack | undefined;
test.afterEach(async ({}, testInfo) => {
  const stack = current;
  current = undefined;
  if (!stack) return;
  const preserve = testInfo.status !== testInfo.expectedStatus || process.env.KEEP_E2E_ARTIFACTS === "1";
  const target = await stack.cleanup(preserve);
  if (target) console.log(`E2E artifacts: ${target}`);
});

test("the map pane learns the start room that arrived before the page attached", async ({ page }) => {
  const walk = loadWalk(WALK);
  const start = walk.rooms.find((room) => room.id === walk.start)!;
  const stack = await LiveStack.start({ walkFixture: WALK, emptyMapSet: true });
  current = stack;
  const session = stack.seed.session_id;

  // Hold the page's `attach` until released; everything else passes through.
  let releaseAttach: () => void = () => {};
  const attachReleased = new Promise<void>((resolve) => { releaseAttach = resolve; });
  let attachHeld = false;
  await page.routeWebSocket(/\/ws(\?|$)/, (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((message) => {
      if (typeof message === "string" && message.includes('"method":"attach"')) {
        attachHeld = true;
        void attachReleased.then(() => server.send(message));
        return;
      }
      server.send(message);
    });
  });

  await page.context().addInitScript(() => {
    localStorage.setItem("pane-layout", JSON.stringify({
      columns: [{ id: "col-e2e", panes: [{ id: "pane-main", buffer: "main" }, { id: "pane-map", buffer: "~map" }], rowSizes: [45, 55] }],
      colSizes: [100],
    }));
  });
  await page.goto(`${stack.baseURL}/?session_id=${session}`);
  await expect(page.locator(".map-pane")).toBeVisible();
  const token = await page.evaluate(() => (window as Window & { API_TOKEN?: string }).API_TOKEN ?? "");
  const headers = { "X-Session-Token": token };

  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "disconnected");
  await page.locator("#connection-status").click();
  await expect.poll(() => attachHeld, { message: "the page never sent attach" }).toBe(true);
  // mudhost has parsed the start room (and broadcast it to nobody) while the
  // page is not attached yet.
  await expect.poll(async () => {
    const response = await page.request.get(`${stack.baseURL}/api/sessions/${session}/map-live-room`, { headers });
    return ((await response.json()) as { hint?: string }).hint ?? "";
  }, { intervals: [50, 100, 200] }).toBe(start.hint);
  releaseAttach();
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "connected");

  // "I'm here" on the empty map: with the live room known, Record room is offered.
  const anchor = await page.request.post(`${stack.baseURL}/api/sessions/${session}/map-anchor`, { data: stack.seed.rooms["1"], headers });
  expect(anchor.ok()).toBeTruthy();
  expect((await anchor.json()).exact).toBe(false);
  const record = page.locator(".map-pane__record");
  await expect(record).toBeEnabled();
  await record.click();
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);
  expect(stack.query<{ hint: string }>(`SELECT hint FROM rooms WHERE map_set_id=${stack.seed.map_set_id}`)).toEqual([{ hint: start.hint }]);
});
