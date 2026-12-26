// Alter Aeon's kxwt protocol, end to end: the scripting test MUD
// (bin/e2e-script-mud) plays the server's side with invented rooms in the
// real shape (frame lines before the room text, prompt values after the
// exits), the player types in the browser and OBS records on an empty map
// set. The database and MCP are used to assert and, before connecting, to
// pick the room format and create the empty map set.
import { appendFileSync, existsSync } from "node:fs";
import { join } from "node:path";
import { expect, test, type Page } from "@playwright/test";

import { LiveStack } from "./live-stack";

const GREETING = "Welcome to the scripting test hall.";
const LANDING = "You are near the ferry landing.";
const ZONE = "You are near the ferry landing";
const OAK_ZONE = "The Hollow Oak";

let stack: LiveStack | undefined;
let probeReplies: ReturnType<typeof setInterval> | undefined;

test.afterEach(async ({}, testInfo) => {
  clearInterval(probeReplies);
  probeReplies = undefined;
  const current = stack;
  stack = undefined;
  if (!current) return;
  const preserve = testInfo.status !== testInfo.expectedStatus || process.env.KEEP_E2E_ARTIFACTS === "1";
  const target = await current.cleanup(preserve);
  if (target) console.log(`E2E artifacts: ${target}`);
});

// One room as the server sends it with kxwt on, in answer to a command: the
// frame, the room, the prompt values, the prompt that ends the answer.
function room(frame: string[], name: string, desc: string, exits: string): string[] {
  return [
    "",
    "kxwt_audio move/step",
    "kxwt_time 600 morning 10:00 am",
    ...frame,
    `\x1b[1m${name}\x1b[0m`,
    `\x1b[37m\x1b[0m${desc}`,
    `\x1b[37m\x1b[0m[Exits: ${exits} ]`,
    "kxwt_prompt 70 70 60 60 150 150",
    "",
    "\x1b[1m<70hp 60m 150mv>\x1b[0m",
  ];
}

const jetty = ["kxwt_rvnum 71002 1 1 -3100 41 0 0", "kxwt_terrain 2", "kxwt_rshort A tarred jetty", "kxwt_area 7100 " + LANDING];
const ropeWalk = ["kxwt_rvnum 71001 1 1 -3100 42 0 0", "kxwt_rshort A rope walk", "kxwt_area 7100 " + LANDING, "kxwt_walkdir 0"];
const netLoft = ["kxwt_rvnum 71003 1 1 -3099 42 0 0", "kxwt_rshort A net loft", "kxwt_area 7100 " + LANDING, "kxwt_walkdir 1"];
const oak = ["kxwt_rvnum 72010 1 1 900 -40 0 0", "kxwt_rshort Inside a hollow oak", "kxwt_area 7200 " + OAK_ZONE];
// East of the net loft by the game's coordinates, reached by a typed command
// (no walkdir): a portal into the grid cell next door. Its "west" exit makes
// the map derive a plain grid edge east from the loft as well.
const rack = ["kxwt_rvnum 71004 1 1 -3098 42 0 0", "kxwt_rshort A drying rack", "kxwt_area 7100 " + LANDING];
const loftBack = [...netLoft.slice(0, 3), "kxwt_walkdir 3"];
const RACK = room(rack, "A drying rack", "Salted fish hang in rows.", "west");

test("kxwt: hidden protocol lines, OBS by vnum, area zones, coordinates, portals routed, edited and deleted, a clean revisit", async ({ page }) => {
  test.setTimeout(120_000);
  const live = await LiveStack.start({ scriptMud: true });
  stack = live;
  const consolePath = join(live.artifactsDir, "browser.log");
  page.on("console", (message) => { if (existsSync(live.artifactsDir)) appendFileSync(consolePath, `[console:${message.type()}] ${message.text()}\n`); });
  const session = live.seed.session_id;
  await page.context().addInitScript(() => {
    (window as Window & { __rubymudMapProbe?: object }).__rubymudMapProbe = {};
    localStorage.setItem("pane-layout", JSON.stringify({
      columns: [{ id: "col-e2e", panes: [{ id: "pane-main", buffer: "main" }, { id: "pane-map", buffer: "~map" }], rowSizes: [45, 55] }],
      colSizes: [100],
    }));
  });
  await page.goto(`${live.baseURL}/?session_id=${session}`);
  const token = await page.evaluate(() => (window as Window & { API_TOKEN?: string }).API_TOKEN ?? "");
  const headers = { "X-Session-Token": token };
  const created = await page.request.post(`${live.baseURL}/api/map-sets`, { data: { name: "Alter Aeon", session_id: session }, headers });
  expect(created.ok()).toBe(true);
  const setID = (await created.json() as { id: number }).id;
  const format = await page.request.post(`${live.baseURL}/api/sessions/${session}/mapper-profile`, { data: { format: "builtin:alter-aeon" }, headers });
  expect(format.ok()).toBe(true);

  await page.locator("#connection-status").click();
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "connected");
  await expect(lineWithText(page, GREETING)).toHaveCount(1);
  // The server's side answers every command in the order received, each
  // answer ending with a prompt, as the real server does: OBS's `exits` probe
  // (its reply carries no kxwt lines) by itself, every other command with
  // the answer the test queued for it. The probes are left out of the
  // commands the player is expected to have sent.
  const PROMPT = "\x1b[1m<70hp 60m 150mv>\x1b[0m";
  const answers: string[][] = [];
  let answered = 0;
  let probes = 0;
  let busy = false;
  probeReplies = setInterval(() => {
    if (busy) return;
    busy = true;
    void live.receivedCommands(answered).then(async (rows) => {
      for (const row of rows) {
        if (row.line === "exits") {
          probes += 1;
          await live.pushLines("You can go the following directions:", PROMPT);
        } else {
          const answer = answers.shift();
          if (!answer) return; // the test has not queued it yet
          await live.pushLines(...answer);
        }
        answered = row.sequence;
      }
    }).catch(() => {}).finally(() => { busy = false; });
  }, 50);
  let cursor = 0;
  const expectSent = async (...lines: string[]) => {
    let last = cursor;
    await expect.poll(async () => {
      const rows = await live.receivedCommands(cursor);
      const sent = rows.filter((row) => row.line !== "exits");
      last = sent.length === lines.length && sent.length > 0 ? sent[sent.length - 1].sequence : cursor;
      return sent.map((row) => row.line);
    }).toEqual(lines);
    cursor = last;
  };

  // The server announces kxwt; the format turns it on once.
  answers.push(["kxwt_myname Tester", "kxwt_gold 0", "kxwt_position standing", "Client trigger mode enabled.", PROMPT]);
  await live.pushLines("kxwt_supported");
  await expectSent("set kxwt on");
  await expect(lineWithText(page, "Client trigger mode enabled.")).toHaveCount(1);

  const where = async () => {
    const response = await fetch(`${live.baseURL}/mcp`, {
      method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ jsonrpc: "2.0", method: "tools/call", id: 1, params: { name: "mud_where", arguments: { session_id: session } } }),
    });
    const text = ((await response.json()) as { result?: { content?: Array<{ text?: string }> } }).result?.content?.[0]?.text ?? "";
    const pos = /Position: zone="((?:[^"\\]|\\.)*)" x=(-?\d+) y=(-?\d+)/.exec(text);
    const confidence = /Confidence: (\w+)/.exec(text)?.[1] ?? "";
    return pos ? `${confidence} ${JSON.parse(`"${pos[1]}"`)} ${pos[2]},${pos[3]}` : confidence;
  };
  // The player types a command; the server answers it with `answer`.
  const send = async (command: string, answer: string[]) => {
    answers.push(answer);
    await page.locator("#input").fill(command);
    await page.locator("#input").press("Enter");
    await expectSent(command);
  };
  const roomByVnum = (vnum: number) => live.query<{ zone: string; x: number; y: number }>(
    `SELECT zone, x, y FROM rooms WHERE map_set_id=${activeSet()} AND vnum=${vnum}`)[0];
  const activeSet = () => live.query<{ id: number }>(`SELECT active_map_set_id AS id FROM sessions WHERE id=${session}`)[0]?.id ?? setID;
  const expectRoom = async (vnum: number, zone: string, x: number, y: number) => {
    await expect.poll(() => { const r = roomByVnum(vnum); return r ? `${r.zone} ${r.x},${r.y}` : "absent"; }).toBe(`${zone} ${x},${y}`);
    await expect.poll(where).toBe(`green ${zone} ${x},${y}`);
  };

  // A look shows the room; the kxwt lines never reach the game window.
  await send("look", room(jetty, "A tarred jetty", "Planks creak over grey water.", "north east"));
  await expect(lineWithText(page, "Planks creak over grey water.")).toHaveCount(1);
  await expect(lineWithText(page, "kxwt_")).toHaveCount(0);

  // OBS on an empty map set: the live room opens a zone named after its area.
  const obs = page.locator(".map-pane__recording-toggle");
  await obs.click();
  await expect(obs).toHaveText("STOP OBS");
  await expectRoom(71002, ZONE, 0, 0);

  // Steps are placed by the game's coordinates: north (y+1) is up on the map.
  await send("north", room(ropeWalk, "A rope walk", "Coils of rope lie in the sun.", "east south"));
  await expectRoom(71001, ZONE, -1, 0);
  await send("east", room(netLoft, "A net loft", "Nets hang drying from the rafters.", "west"));
  await expectRoom(71003, ZONE, -1, 1);

  // A portal into the next cell of the same area, and the step back.
  await send("climb rack", RACK);
  await expectRoom(71004, ZONE, -1, 2);
  await expect.poll(() => live.query(`SELECT command FROM map_edges WHERE map_set_id=${activeSet()} AND kind='seam' AND target_zone='${ZONE}'`)).toEqual([{ command: "climb rack" }]);
  await send("west", room(loftBack, "A net loft", "Nets hang drying from the rafters.", "west"));
  await expectRoom(71003, ZONE, -1, 1);

  // A portal into a new area: a zone of its own and a portal with the command.
  await send("enter oak", room(oak, "Inside a hollow oak", "Light filters through knotholes.", "down"));
  await expectRoom(72010, OAK_ZONE, 0, 0);
  await expect.poll(() => live.query(`SELECT command FROM map_edges WHERE map_set_id=${activeSet()} AND kind='seam' AND target_zone='${OAK_ZONE}'`)).toEqual([{ command: "enter oak" }]);
  // The map follows the player into the zone the area just opened.
  await expect.poll(async () => (await mapProbe(page)).zone).toBe(OAK_ZONE);

  // A recall: back to the jetty, no passage.
  await send("recall", room([...jetty, "kxwt_audio move/recall"], "A tarred jetty", "Planks creak over grey water.", "north east"));
  await expect.poll(where).toBe(`green ${ZONE} 0,0`);

  // Revisit with a changed line of description: green by vnum, no conflict.
  await send("north", room(ropeWalk, "A rope walk", "Coils of rope lie in the rain.", "east south"));
  await expect.poll(where).toBe(`green ${ZONE} -1,0`);
  await expect(page.getByRole("dialog", { name: "Resolve mapper conflict" })).toHaveCount(0);
  await expect(obs).toHaveText("STOP OBS");

  expect(live.query<{ n: number }>(`SELECT count(*) AS n FROM rooms WHERE map_set_id=${activeSet()}`)[0].n).toBe(5);
  expect(live.query<{ n: number }>(`SELECT count(*) AS n FROM map_edges WHERE map_set_id=${activeSet()} AND kind='corridor'`)[0].n).toBe(4);
  expect(live.query<{ n: number }>(`SELECT count(*) AS n FROM map_edges WHERE map_set_id=${activeSet()} AND kind='seam'`)[0].n).toBe(2);
  // The protocol lines are in the log, hidden.
  expect(live.query<{ n: number }>(`SELECT count(*) AS n FROM log_entries WHERE session_id=${session} AND plain_text LIKE 'kxwt_rvnum%'`)[0].n).toBeGreaterThan(0);
  await page.locator(".map-pane").screenshot({ path: join(live.artifactsDir, "kxwt-map.png") });
  // The probe is not answered by a frame, so it moved nothing.
  expect(probes).toBeGreaterThan(0);

  // Routes into the rack take the recorded portal by its command, not the
  // derived grid edge east beside it.
  const canvas = page.locator(".map-pane__canvas");
  const menu = page.locator(".map-cell-menu");
  const openCell = async (cell: { x: number; y: number }) => {
    await expect.poll(async () => (await mapProbe(page)).zone).toBe(ZONE);
    await canvas.click({ position: await cellPoint(page, cell) });
    await expect(menu).toBeVisible();
  };
  await openCell({ x: -1, y: 2 });
  await menu.getByRole("button", { name: "Insert route into chat" }).click();
  await expect(page.locator("#input")).toHaveValue(/^(e|east);climb rack$/);
  await page.locator("#input").fill("");
  answers.push(room([...netLoft.slice(0, 3), "kxwt_walkdir 1"], "A net loft", "Nets hang drying from the rafters.", "west"), RACK);
  await openCell({ x: -1, y: 2 });
  await menu.getByRole("button", { name: "Start route" }).click();
  await expect.poll(async () => (await live.receivedCommands(cursor)).filter((row) => row.line !== "exits").map((row) => row.line))
    .toEqual([expect.stringMatching(/^(e|east)$/), "climb rack"]);
  cursor = (await live.receivedCommands(cursor)).at(-1)!.sequence;
  await expect.poll(where).toBe(`green ${ZONE} -1,2`);

  // The recorded portal is edited in its editor and deleted from its row in
  // the loft's cell menu, with undo; each change shows without a reload, and
  // after one.
  const portalRows = () => live.query<{ command: string; to_y: number }>(
    `SELECT command, to_y FROM map_edges WHERE map_set_id=${activeSet()} AND kind='seam' AND from_x=-1 AND from_y=1 ORDER BY seam_order`);
  const expectRows = async (...labels: string[]) => {
    await expect(async () => {
      await openCell({ x: -1, y: 1 });
      await expect(menu.locator(".map-cell-menu__seam-item")).toHaveText(labels, { timeout: 500 });
    }).toPass();
    await page.keyboard.press("Escape");
    await expect(menu).toBeHidden();
  };
  await openCell({ x: -1, y: 1 });
  await menu.getByRole("button", { name: `Transition properties for climb rack to ${ZONE}` }).click();
  const details = menu.locator(".map-edge-menu__portal-details");
  await expect(details.getByLabel("Transition command", { exact: true })).toHaveValue("climb rack");
  await expect(details.getByLabel("Target zone", { exact: true })).toHaveValue(ZONE);
  await expect(details.getByLabel("Target room", { exact: true })).toHaveValue("-1,2,0");
  await expect(details.getByLabel("level", { exact: true })).toHaveValue("0");
  await page.locator(".map-pane").screenshot({ path: join(live.artifactsDir, "kxwt-portal-editor.png") });
  await details.getByLabel("Transition command", { exact: true }).fill("climb the rack");
  await details.getByRole("button", { name: "Save portal" }).click();
  await expect.poll(portalRows).toEqual([{ command: "climb the rack", to_y: 2 }, { command: "enter oak", to_y: 0 }]);
  await expectRows(`climb the rack → ${ZONE}`, `enter oak → ${OAK_ZONE}`);

  await openCell({ x: -1, y: 1 });
  let asked = "";
  page.once("dialog", (dialog) => { asked = dialog.message(); void dialog.accept(); });
  await menu.getByRole("button", { name: `Delete transition climb the rack to ${ZONE}` }).click();
  await expect.poll(() => asked).toBe(`Delete transition “climb the rack” → ${ZONE}?`);
  await expect.poll(portalRows).toEqual([{ command: "enter oak", to_y: 0 }]);
  await expect(page.locator(".map-pane__status-text")).toContainText("Portal deleted");
  await expectRows(`enter oak → ${OAK_ZONE}`);

  await openCell({ x: -1, y: 1 });
  await menu.getByRole("button", { name: "Undo last map change" }).click();
  await expect.poll(portalRows).toEqual([{ command: "climb the rack", to_y: 2 }, { command: "enter oak", to_y: 0 }]);
  await expectRows(`climb the rack → ${ZONE}`, `enter oak → ${OAK_ZONE}`);
  await page.reload();
  await expectRows(`climb the rack → ${ZONE}`, `enter oak → ${OAK_ZONE}`);

  // Text mode (the protocol turned off): a portal into an unmapped room loses
  // the position, and the banner offers a new zone or any empty cell.
  await send("set kxwt off", ["Client trigger mode disabled.", PROMPT]);
  await send("enter stump", textRoom("Inside a hollow stump", "Dry leaves crackle underfoot.", "up"));
  const banner = page.locator(".map-pane__lost");
  await expect(banner).toBeVisible();
  const zoneField = banner.getByRole("textbox", { name: "Name of the new zone" });
  const newZone = banner.getByRole("button", { name: "New zone here" });
  // A status line (here: the zone already exists) leaves both clickable.
  await zoneField.click();
  await zoneField.fill(ZONE);
  await newZone.click();
  await expect(page.locator(".map-pane__status-text")).toContainText("already exists");
  await zoneField.click({ timeout: 2_000 });
  await expect(newZone).toBeEnabled();
  await newZone.click({ trial: true, timeout: 2_000 });
  // A far empty cell of the shown zone offers to record the live room there.
  await expect.poll(async () => (await mapProbe(page)).zone).toBe(ZONE);
  await canvas.click({ position: await cellPoint(page, { x: -3, y: 0 }) });
  await expect(menu.getByRole("button", { name: "Record the live room here" })).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(menu).toBeHidden();
  // A new zone: the room is its first, and the map follows the player there,
  // also after a reload.
  await zoneField.fill("Stump Hollow");
  await newZone.click();
  await expect.poll(() => live.query<{ hint: string }>(`SELECT hint FROM rooms WHERE map_set_id=${activeSet()} AND zone='Stump Hollow'`)).toEqual([{ hint: "Inside a hollow stump" }]);
  await expect.poll(async () => (await mapProbe(page)).zone).toBe("Stump Hollow");
  await expect(banner).toBeHidden();
  await page.reload();
  await expect.poll(async () => (await mapProbe(page)).zone).toBe("Stump Hollow");
});

// A room as the server sends it with kxwt off: no frame, no prompt values.
function textRoom(name: string, desc: string, exits: string): string[] {
  return ["", `\x1b[1m${name}\x1b[0m`, `\x1b[37m\x1b[0m${desc}`, `\x1b[37m\x1b[0m[Exits: ${exits} ]`, "", "\x1b[1m<70hp 60m 150mv>\x1b[0m"];
}

async function mapProbe(page: Page): Promise<{ zone?: string; view?: { s: number; ox: number; oy: number }; cell?: number }> {
  return await page.evaluate(() => JSON.parse(JSON.stringify((window as Window & { __rubymudMapProbe?: object }).__rubymudMapProbe ?? {})));
}

// Canvas-relative position of a display cell (see the renderer's probe).
async function cellPoint(page: Page, display: { x: number; y: number }): Promise<{ x: number; y: number }> {
  const probe = await mapProbe(page);
  if (!probe.view || !probe.cell) throw new Error("map probe has no view yet");
  const step = probe.cell * probe.view.s;
  return { x: probe.view.ox + display.y * step, y: probe.view.oy + display.x * step };
}

function lineWithText(page: Page, text: string) {
  return page.locator(".pane-output .output-line .output-text").filter({ hasText: text });
}
