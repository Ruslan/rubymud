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
const KNOWN_DEFECTS: Record<string, string> = {
  // With OBS on the mapper sends `scan` after a green room and captures every
  // following line until a blank, away from the room detector. The next follow
  // block arrives before the scan reply and is swallowed whole: the tracker
  // stays green on the room the player left (step 95: expected green at
  // -22,3,0, got green at -23,3,0, the room before). The replay MUD sends the
  // push when the scan arrives, so this is deterministic.
  // Repro: go/internal/session/map_scan_push_test.go.
  "follow-chain": "a room block pushed before the scan reply is swallowed by the scan capture",
};

for (const file of fixtures) {
  const path = `${FIXTURE_DIR}/${file}`;
  const walk = loadWalk(path);
  // RUN_KNOWN_DEFECTS=1 runs them anyway (to check a fix).
  const run = KNOWN_DEFECTS[walk.name] && process.env.RUN_KNOWN_DEFECTS !== "1" ? test.fixme : test;
  run(`${walk.name}: ${walk.title}`, async ({ page }) => {
    test.setTimeout(120_000);
    const knownDefect = Boolean(KNOWN_DEFECTS[walk.name]);
    const stack = await LiveStack.start({ walkFixture: path, pushOnScan: knownDefect });
    current = stack;
    await page.context().addInitScript(() => {
      localStorage.setItem("pane-layout", JSON.stringify({
        columns: [{ id: "col-e2e", panes: [{ id: "pane-main", buffer: "main" }, { id: "pane-map", buffer: "~map" }], rowSizes: [45, 55] }],
        colSizes: [100],
      }));
    });
    await page.goto(`${stack.baseURL}/?session_id=${stack.seed.session_id}`);
    // A known-defect walk lets a server push meet the mapper's scan the way it
    // did in the log (the replay MUD sends it when the scan arrives).
    const driver = new WalkDriver(page, stack, walk, knownDefect ? 400 : 150);
    await driver.connectAnchorAndArm();

    for (let index = 0; index < walk.steps.length; index += 1) await driver.play(index);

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
