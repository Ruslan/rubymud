// RMUD's brief mode (краткий режим), live: a step prints the room's name and
// exits only, a look prints the full room, and every answer ends with a prompt.
// The fake MUD's gallery (go/internal/e2e/fiveroom/brief.go) has two rooms with
// the same name and exits that only their descriptions tell apart; the map is
// seeded with every room as a full-mode map holds it.
//
// The map must follow brief steps (the twins by the step taken), keep a look in
// brief mode green, never record from a brief block, refuse to guess after a
// recall into the twins until a look relocates it, and hold a recall into a
// room unique by name and exits at yellow until the look confirms it.
import { readFileSync } from "node:fs";

import { expect, test } from "@playwright/test";

import { LiveStack } from "./live-stack";

const ZONE = "Шуврикова галерея";
const GALLERY = "Жмыхорная галерея";
const GATE = "Сторожка шуврина";
const YARD = "Зябринный двор";
const TWIN_WEST_DESC = "Вдоль стены тянутся пустые рамы зябринного дерева, на полу лежит жмыхорная пыль.";
const TWIN_EAST_DESC = "Под ногами хрустят осколки шуврьего витража, сквозняк гонит их к востоку.";
const GATE_DESC = "Тесная сторожка пахнет жмыхорой и мокрой шерстью, у порога свалены обломки шуврьих копий.";

let stack: LiveStack | undefined;
test.afterEach(async ({}, testInfo) => {
  const current = stack;
  stack = undefined;
  if (!current) return;
  const preserve = testInfo.status !== testInfo.expectedStatus || process.env.KEEP_E2E_ARTIFACTS === "1";
  const target = await current.cleanup(preserve);
  if (target) console.log(`E2E artifacts: ${target}`);
});

type Where = { confidence: string; x: number; y: number; reason: string };

test("follows the player through brief mode, relocating by a look after a recall", async ({ page }) => {
  const live = await LiveStack.start({ brief: true });
  stack = live;
  const session = live.seed.session_id;
  await page.context().addInitScript(() => {
    localStorage.setItem("pane-layout", JSON.stringify({
      columns: [{ id: "col-e2e", panes: [{ id: "pane-main", buffer: "main" }, { id: "pane-map", buffer: "~map" }], rowSizes: [45, 55] }],
      colSizes: [100],
    }));
  });
  await page.goto(`${live.baseURL}/?session_id=${session}`);
  await page.locator("#connection-status").click();
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "connected");
  const token = await page.evaluate(() => (window as Window & { API_TOKEN?: string }).API_TOKEN ?? "");
  const headers = { "X-Session-Token": token };

  const liveRoom = async () => {
    const response = await page.request.get(`${live.baseURL}/api/sessions/${session}/map-live-room`, { headers });
    return await response.json() as { seen: boolean; hint?: string; desc?: string; brief?: boolean };
  };
  const where = async (): Promise<Where> => {
    const response = await fetch(`${live.baseURL}/mcp`, {
      method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ jsonrpc: "2.0", method: "tools/call", id: 1, params: { name: "mud_where", arguments: { session_id: session } } }),
    });
    const text = ((await response.json()) as { result?: { content?: Array<{ text?: string }> } }).result?.content?.[0]?.text ?? "";
    const pos = /Position: zone="((?:[^"\\]|\\.)*)" x=(-?\d+) y=(-?\d+)/.exec(text);
    if (pos && JSON.parse(`"${pos[1]}"`) !== ZONE) throw new Error(`position outside the gallery: ${text}`);
    return {
      confidence: /Confidence: (\w+)/.exec(text)?.[1] ?? "",
      x: pos ? Number(pos[2]) : NaN, y: pos ? Number(pos[3]) : NaN,
      reason: /Reason: (.*)/.exec(text)?.[1] ?? "",
    };
  };
  const send = async (command: string) => {
    await page.locator("#input").fill(command);
    await page.locator("#input").press("Enter");
  };
  const expectAt = async (confidence: string, x: number, y: number) => {
    await expect.poll(async () => {
      const w = await where();
      return `${w.confidence} ${w.x},${w.y}`;
    }).toBe(`${confidence} ${x},${y}`);
  };
  // A brief step: the live room is the brief block, and the map follows it.
  const step = async (command: string, hint: string, x: number, y: number) => {
    const traced = traceCommands(live).length;
    await send(command);
    await expect.poll(() => traceCommands(live).slice(traced).includes(command)).toBe(true);
    await expect.poll(async () => {
      const room = await liveRoom();
      return `${room.hint}|${room.brief === true}`;
    }).toBe(`${hint}|true`);
    await expectAt("green", x, y);
  };
  const look = async (desc: string) => {
    await send("см");
    await expect.poll(async () => (await liveRoom()).desc).toBe(desc);
  };

  // The connect banner is the full start room; anchor there.
  await expect.poll(async () => (await liveRoom()).hint).toBe(GATE);
  const anchor = await page.request.post(`${live.baseURL}/api/sessions/${session}/map-anchor`, { data: live.seed.rooms["1"], headers });
  expect((await anchor.json()).exact).toBe(true);
  await expectAt("green", 0, 0);

  // Brief steps, through both twins (same name, same exits) and back.
  await step("E", GALLERY, 0, 1);
  await step("E", GALLERY, 0, 2);
  await step("E", GALLERY, 0, 3);
  await step("S", YARD, 1, 3);
  await step("N", GALLERY, 0, 3);
  await step("W", GALLERY, 0, 2);
  await step("W", GALLERY, 0, 1);
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);

  // A look prints the full room: still green, and brief steps after it are no mismatch.
  await look(TWIN_WEST_DESC);
  await expectAt("green", 0, 1);

  // OBS starts on the full room, then stops at the first brief step with a
  // reason that says why — no conflict dialog, no write — while the map follows.
  const roomsBefore = live.query<{ n: number }>(`SELECT count(*) AS n FROM rooms WHERE map_set_id=${live.seed.map_set_id}`);
  const revisionBefore = live.query<{ topology_revision: number }>(`SELECT topology_revision FROM map_sets WHERE id=${live.seed.map_set_id}`);
  const obs = page.getByRole("button", { name: "OBS records one explored room at a time; wait for the new cell to turn green before moving again" });
  await obs.click();
  await expect(obs).toHaveText("STOP OBS");
  await step("E", GALLERY, 0, 2);
  await expect.poll(async () => {
    const response = await page.request.get(`${live.baseURL}/api/sessions/${session}/map-recording-state`, { headers });
    const state = await response.json() as { mode: string; reason_code?: string };
    return `${state.mode}:${state.reason_code}`;
  }).toBe("off:mapper.recording.brief_room");
  await expect(page.getByRole("dialog", { name: "Resolve mapper conflict" })).toHaveCount(0);
  expect(live.query(`SELECT count(*) AS n FROM rooms WHERE map_set_id=${live.seed.map_set_id}`)).toEqual(roomsBefore);
  expect(live.query(`SELECT topology_revision FROM map_sets WHERE id=${live.seed.map_set_id}`)).toEqual(revisionBefore);
  expect(live.query<{ n: number }>(`SELECT count(*) AS n FROM rooms WHERE map_set_id=${live.seed.map_set_id} AND "desc"=''`)).toEqual([{ n: 0 }]);

  // «Записать комнату» refuses a brief room: the stored description stays.
  const record = await page.request.post(`${live.baseURL}/api/sessions/${session}/map-record-room`, { data: {}, headers });
  const recorded = await record.json() as { applied: boolean; reason_code?: string };
  expect(recorded.applied).toBe(false);
  expect(recorded.reason_code).toBe("mapper.record.brief_room");

  // Recall into the twins from the yard: name and exits fit two rooms, so the
  // map must not pick one; the look relocates by its description.
  await step("E", GALLERY, 0, 3);
  await step("S", YARD, 1, 3);
  await send("прочесть свиток");
  await expect.poll(async () => (await where()).confidence).toBe("red");
  const lost = await where();
  expect(`${lost.x},${lost.y}`).toBe("1,3");
  expect(lost.reason).toContain("look to relocate");
  await look(TWIN_EAST_DESC);
  await expectAt("green", 0, 2);
  await step("W", GALLERY, 0, 1);

  // Recall into a room unique by name and exits: yellow until the look confirms it.
  await step("E", GALLERY, 0, 2);
  await step("E", GALLERY, 0, 3);
  await send("потереть амулет");
  await expectAt("yellow", 0, 0);
  expect((await where()).reason).toContain("look to confirm");
  await look(GATE_DESC);
  await expectAt("green", 0, 0);
  await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);
  await page.locator(".map-pane").screenshot({ path: `${live.artifactsDir}/brief-mode-map.png` });
});

// The commands the fake MUD has answered, in order (its JSONL trace).
function traceCommands(live: LiveStack): string[] {
  const raw = readFileSync(live.tracePath, "utf8").trim();
  return raw ? raw.split("\n").map((line) => (JSON.parse(line) as { command: string }).command) : [];
}
