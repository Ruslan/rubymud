// "The map is written from scratch": an opt-in demo (make e2e-demo, not part of
// release-check). An EMPTY editable map set, the map pane open, the first room
// recorded with the pane's own Record room button, OBS on, and then a long
// anonymized walk (e2e/fixtures/demo) typed into the input box at a pace a
// person can follow while the mapper draws the map. Playwright records the
// page; scripts/e2e_demo turns the video into an MP4 under tmp/e2e-demo/.
//
// DEMO_WALK picks another fixture; DEMO_STEP_MS sets the pace (default 280 ms
// per step, about 3.5 moves a second).
import { copyFileSync, mkdirSync } from "node:fs";
import { join } from "node:path";
import { expect, test } from "@playwright/test";

import { LiveStack, repoRoot } from "./live-stack";
import { WalkDriver, loadWalk, type WalkFixture } from "./walk-replay";

const WALK = process.env.DEMO_WALK ?? "e2e/fixtures/demo/demo-route.json";
const STEP_MS = Number(process.env.DEMO_STEP_MS ?? "280");

test("the map is written from scratch", async ({ page }, testInfo) => {
  const walk = loadWalk(WALK);
  const stack = await LiveStack.start({ walkFixture: WALK, emptyMapSet: true, timedPushes: true });
  try {
    await page.context().addInitScript(() => {
      localStorage.setItem("pane-layout", JSON.stringify({
        columns: [
          { id: "col-main", panes: [{ id: "pane-main", buffer: "main" }], rowSizes: [100] },
          { id: "col-map", panes: [{ id: "pane-map", buffer: "~map" }], rowSizes: [100] },
        ],
        colSizes: [38, 62],
      }));
    });
    await page.goto(`${stack.baseURL}/?session_id=${stack.seed.session_id}`);
    await installCaption(page);
    await caption(page, "RubyMUD mapper: the map is written from scratch",
      `An empty map set, OBS autorecord on, a ${walk.steps.length}-step walk replayed from a real session (room text invented, geometry real)`);
    await page.waitForTimeout(2500);

    const driver = new WalkDriver(page, stack, walk);
    await driver.connect();
    const headers = driver.headers();
    expect(stack.query<{ n: number }>(`SELECT count(*) AS n FROM rooms WHERE map_set_id=${stack.seed.map_set_id}`)).toEqual([{ n: 0 }]);

    // "I'm here" on the empty set (yellow: the cell is not on the map), then
    // the pane's Record room button writes the first room, then OBS.
    await caption(page, "Step 1: say where you are and record the first room", "The map set is empty; the position is yellow until the room is recorded");
    // Look BEFORE anchoring. The pane can miss the start room's block that
    // arrives on connect ("no live room received yet"), and a look AFTER an
    // anchor on an unmapped cell loses the position (known defect, see
    // go/internal/mapper/tracker_anchor_unmapped_look_test.go).
    await driver.send("look");
    await page.waitForTimeout(600);
    const anchor = await page.request.post(`${stack.baseURL}/api/sessions/${stack.seed.session_id}/map-anchor`, { data: stack.seed.rooms["1"], headers });
    expect(anchor.ok()).toBeTruthy();
    expect((await anchor.json()).exact).toBe(false);
    await expect(page.locator(".map-pane")).toBeVisible();
    await page.waitForTimeout(1200);
    const record = page.locator(".map-pane__record");
    await expect(record).toBeEnabled({ timeout: 10_000 });
    await record.click();
    await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);
    await page.waitForTimeout(800);
    await caption(page, "Step 2: OBS on, and walk", "Each move records one room and its passage once the new cell turns green");
    await driver.arm();
    await page.waitForTimeout(800);

    let recorded = 1;
    for (let index = 0; index < walk.steps.length; index += 1) {
      const began = Date.now();
      // A timed server push may land while the previous step is still being
      // checked, so that step's state is not compared (the final map is).
      const pushNext = index + 1 < walk.steps.length && !walk.steps[index + 1].cmd;
      await driver.play(index, { releasePushes: false, checkState: !pushNext });
      if (walk.expect.steps[index].created) recorded += 1;
      const step = walk.steps[index];
      await caption(page, `${index + 1} / ${walk.steps.length}   ·   ${recorded} rooms on the map`,
        step.kind === "move" ? `move ${step.cmd}` : step.kind === "refused" ? `${step.cmd}: refused by the MUD` :
          step.kind === "relocate" ? `relocated (${step.say ?? "server"})` : `${step.cmd ?? ""}`);
      const left = STEP_MS - (Date.now() - began);
      if (left > 0) await page.waitForTimeout(left);
    }
    expect(stack.query<{ n: number }>(`SELECT count(*) AS n FROM rooms WHERE map_set_id=${stack.seed.map_set_id}`))
      .toEqual([{ n: walk.expect.rooms.length }]);

    // Step back to show the whole map.
    await caption(page, `Done: ${walk.expect.rooms.length} rooms recorded from an empty map`, "The whole map that was written");
    await showWholeMap(page, walk);
    await page.waitForTimeout(4000);
  } finally {
    await page.close();
    const video = page.video();
    if (video) {
      const out = join(repoRoot, "tmp", "e2e-demo");
      mkdirSync(out, { recursive: true });
      copyFileSync(await video.path(), join(out, "mapper-demo.webm"));
      testInfo.annotations.push({ type: "video", description: join(out, "mapper-demo.webm") });
    }
    await stack.cleanup(process.env.KEEP_E2E_ARTIFACTS === "1");
  }
});

async function installCaption(page: import("@playwright/test").Page): Promise<void> {
  await page.evaluate(() => {
    const box = document.createElement("div");
    box.id = "e2e-demo-caption";
    box.style.cssText = "position:fixed;left:50%;bottom:18px;transform:translateX(-50%);z-index:99999;" +
      "background:rgba(12,16,24,.86);color:#f2f4f8;border-radius:10px;padding:10px 18px;max-width:80vw;" +
      "font:600 17px/1.35 system-ui,sans-serif;text-align:center;box-shadow:0 6px 24px rgba(0,0,0,.35);pointer-events:none";
    box.innerHTML = '<div data-title></div><div data-sub style="font-weight:400;font-size:14px;opacity:.85"></div>';
    document.body.appendChild(box);
  });
}

async function caption(page: import("@playwright/test").Page, title: string, sub: string): Promise<void> {
  await page.evaluate(([t, s]) => {
    const box = document.getElementById("e2e-demo-caption");
    if (!box) return;
    (box.querySelector("[data-title]") as HTMLElement).textContent = t;
    (box.querySelector("[data-sub]") as HTMLElement).textContent = s;
  }, [title, sub]);
}

// Frames every room the walk recorded on the player's floor. The pane has no
// fit-to-zone command, so this does what a person would: re-centre on the
// player (Follow off and on), zoom out to the renderer's minimum scale (a
// known cell pitch: CELL 30 px x 0.2), drag the middle of the recorded rooms
// to the middle of the canvas, and zoom back in around it until the rooms
// fill most of the pane.
async function showWholeMap(page: import("@playwright/test").Page, walk: WalkFixture): Promise<void> {
  const canvas = page.locator(".map-pane__canvas");
  const box = await canvas.boundingBox();
  if (!box) throw new Error("map canvas is not visible");
  const last = walk.expect.steps[walk.expect.steps.length - 1].position;
  const rooms = walk.expect.rooms.filter((r) => r.l === last.l);
  const minCol = Math.min(...rooms.map((r) => r.y)), maxCol = Math.max(...rooms.map((r) => r.y));
  const minRow = Math.min(...rooms.map((r) => r.x)), maxRow = Math.max(...rooms.map((r) => r.x));

  const follow = page.locator(".map-pane__follow input");
  await follow.uncheck();
  await follow.check();
  const cx = box.x + box.width / 2, cy = box.y + box.height / 2;
  await page.mouse.move(cx, cy);
  for (let i = 0; i < 40; i += 1) {
    await page.mouse.wheel(0, 240);
    await page.waitForTimeout(40);
  }
  const minScale = 0.2, cell = 30 * minScale;
  const dx = (last.y - (minCol + maxCol) / 2) * cell;
  const dy = (last.x - (minRow + maxRow) / 2) * cell;
  await page.mouse.down();
  await page.mouse.move(cx + dx, cy + dy, { steps: 30 });
  await page.mouse.up();
  await page.mouse.move(cx, cy);
  const fit = 0.85 * Math.min(box.width / ((maxCol - minCol + 2) * 30), box.height / ((maxRow - minRow + 2) * 30));
  const zoomIns = Math.max(0, Math.floor(Math.log(Math.min(6, fit) / minScale) / Math.log(1.12)));
  for (let i = 0; i < zoomIns; i += 1) {
    await page.mouse.wheel(0, -240);
    await page.waitForTimeout(120);
  }
  // Park the pointer outside the canvas so no room tooltip covers the map.
  await page.mouse.move(cx, box.y - 30);
}
