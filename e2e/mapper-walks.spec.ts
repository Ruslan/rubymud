// Field walks: anonymized excerpts of a real RMUD session (invented room text
// on the real walk's geometry, see go/internal/e2e/walkfixture) replayed through
// the browser input box with OBS autorecord on. Each fixture carries the
// expected outcome computed by walkfixture.Expect, a small mirror of the
// tracker's reconcile order and the autorecord rules (not an independent
// specification); this spec checks the live mapper step by step against it.
import { readdirSync } from "node:fs";
import { join } from "node:path";
import { expect, test } from "@playwright/test";

import { LiveStack, repoRoot } from "./live-stack";
import { WalkDriver, coordKey, loadWalk, type WalkFixture } from "./walk-replay";

// WALK_FIXTURE_DIR (relative to the repo root) runs another set, e.g. while
// choosing new windows; the release suite uses the committed fixtures.
const FIXTURE_DIR = process.env.WALK_FIXTURE_DIR ?? "e2e/fixtures/walks";
const fixtures = readdirSync(join(repoRoot, FIXTURE_DIR)).filter((name) => name.endsWith(".json")).sort();

// Each walk's stack (mudhost + replay MUD) is stopped at the end of its own
// test; its run directory is kept (tmp/e2e-artifacts) only when that test
// failed or KEEP_E2E_ARTIFACTS=1.
let current: LiveStack | undefined;
test.afterEach(async ({}, testInfo) => {
  const stack = current;
  current = undefined;
  if (!stack) return;
  const preserve = testInfo.status !== testInfo.expectedStatus || process.env.KEEP_E2E_ARTIFACTS === "1";
  const target = await stack.cleanup(preserve);
  if (target) console.log(`E2E artifacts: ${target}`);
});

// Fixtures whose walk shows a mapper defect are listed here with the reason;
// their test is a fixme until the defect is fixed (do not bend the fixture).
const KNOWN_DEFECTS: Record<string, string> = {};

// Walks whose server pushes the replay MUD sends the moment the mapper's own
// `scan` arrives (--push-on-scan), the order in which a follow block met the
// scan in the log. It pins that a room block arriving inside the scan reply
// window reaches the tracker (the capture used to swallow it: follow-chain
// step 95 stayed green on the room the player had left). Unit contract:
// go/internal/session/map_scan_push_test.go.
const PUSH_ON_SCAN = new Set(["follow-chain"]);

// Steps whose own state cannot be read on such a walk: the room the step
// reaches sends its scan at once, the MUD answers it with the next push, and
// the driver checks that the state is that next step's (WalkDriver.play).
// Only these may be overtaken: whether one actually is depends on timing (a
// loaded machine reads the state before the push lands), so the walk may
// overtake fewer of them, never another step.
const OVERTAKEN: Record<string, number[]> = { "follow-chain": [128] };

for (const file of fixtures) {
  const path = `${FIXTURE_DIR}/${file}`;
  const walk = loadWalk(path);
  // RUN_KNOWN_DEFECTS=1 runs them anyway (to check a fix).
  const run = KNOWN_DEFECTS[walk.name] && process.env.RUN_KNOWN_DEFECTS !== "1" ? test.fixme : test;
  run(`${walk.name}: ${walk.title}`, async ({ page }) => {
    test.setTimeout(120_000);
    const stack = await LiveStack.start({ walkFixture: path, pushOnScan: PUSH_ON_SCAN.has(walk.name) });
    current = stack;
    await page.context().addInitScript(() => {
      localStorage.setItem("pane-layout", JSON.stringify({
        columns: [{ id: "col-e2e", panes: [{ id: "pane-main", buffer: "main" }, { id: "pane-map", buffer: "~map" }], rowSizes: [45, 55] }],
        colSizes: [100],
      }));
    });
    await page.goto(`${stack.baseURL}/?session_id=${stack.seed.session_id}`);
    const driver = new WalkDriver(page, stack, walk);
    await driver.connectAnchorAndArm();

    for (let index = 0; index < walk.steps.length; index += 1) await driver.play(index);
    const mayOvertake = OVERTAKEN[walk.name] ?? [];
    expect(
      driver.overtakenSteps.filter((step) => !mayOvertake.includes(step)),
      "steps whose state the next push overtook",
    ).toEqual([]);

    expectRecordedMap(driver, walk);
    const last = walk.expect.steps[walk.steps.length - 1];
    if (last.mode === "conflict") {
      await expect(page.getByRole("dialog", { name: "Resolve mapper conflict" })).toBeVisible();
    }
  });
}

function expectRecordedMap(driver: WalkDriver, walk: WalkFixture): void {
  // Every room the design records, at its coordinate, with its name; nothing else.
  const want = walk.expect.rooms.map((r) => ({ at: coordKey(r), hint: driver.room(r.room).hint })).sort(byAt);
  const got = driver.recordedRooms().map((r) => ({ at: coordKey(r), hint: r.hint })).sort(byAt);
  expect(got, "recorded rooms (coordinate and name)").toEqual(want);

  // The exact autorecord passages, both faces, doors kept.
  const edge = (e: { from: { x: number; y: number; l: number }; dir: string; to: { x: number; y: number; l: number }; door?: boolean }) =>
    `${coordKey(e.from)} ${e.dir} -> ${coordKey(e.to)}${e.door ? " door" : ""}`;
  expect(driver.recordedEdges().map(edge).sort(), "recorded autorecord passages").toEqual(walk.expect.edges.map(edge).sort());
  // That the expected coordinates are the walk's own geometry is a property
  // of the fixture, checked in Go (TestCommittedFixtureExpectationKeepsTheWalkGeometry).
}

function byAt(a: { at: string }, b: { at: string }): number {
  return a.at < b.at ? -1 : a.at > b.at ? 1 : 0;
}
