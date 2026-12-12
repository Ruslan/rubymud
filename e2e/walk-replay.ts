// Drives an anonymized walk fixture (e2e/fixtures/walks) through the real
// browser input box against the replay MUD (bin/e2e-walk-mud), with OBS
// autorecord on, and reads back what the mapper recorded.
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { expect, type Page } from "@playwright/test";

import { LiveStack, repoRoot } from "./live-stack";

export type WalkCoord = { x: number; y: number; l: number };
export type WalkRoom = WalkCoord & { id: number; hint: string; desc: string[]; exits: string; frame?: number };
export type WalkStep = {
  kind: "move" | "refused" | "look" | "relocate" | "action";
  cmd?: string; dir?: string; to?: number; refuse?: string; exits?: string; dark?: boolean; say?: string;
};
export type ExpectStep = {
  mode: "recording" | "off" | "conflict"; reason?: string;
  confidence: "green" | "yellow" | "red"; position: WalkCoord; created?: number; rearm?: boolean;
};
export type WalkFixture = {
  name: string; title: string; about: string; zone: string; start: number;
  rooms: WalkRoom[]; steps: WalkStep[];
  expect: { rooms: Array<WalkCoord & { room: number }>; edges: Array<{ from: WalkCoord; dir: string; to: WalkCoord; door?: boolean }>; steps: ExpectStep[] };
};

export function loadWalk(path: string): WalkFixture {
  return JSON.parse(readFileSync(resolve(repoRoot, path), "utf8")) as WalkFixture;
}

type Trace = { sequence: number; step: number; command: string; prompt: string };

export class WalkDriver {
  private token = "";
  // Answers proven processed: trace sequence -> mudhost log id of their
  // prompt. An answer's prompt is looked for after the prompt of the latest
  // proven answer that the MUD wrote before it.
  private proven = new Map<number, number>([[0, 0]]);

  // pushQuietMs: how long to leave mudhost to send its own `scan` after the
  // previous answer before a server push is released (see play).
  constructor(readonly page: Page, readonly stack: LiveStack, readonly walk: WalkFixture, readonly pushQuietMs = 150) {}

  private get session(): number { return this.stack.seed.session_id; }

  obsButton() {
    return this.page.getByRole("button", { name: "OBS records one explored room at a time; wait for the new cell to turn green before moving again" });
  }

  // Connect, anchor on the seeded start room (green) and press OBS.
  async connectAnchorAndArm(): Promise<void> {
    const page = this.page;
    await this.connect();
    const anchor = await page.request.post(`${this.stack.baseURL}/api/sessions/${this.session}/map-anchor`, {
      data: this.stack.seed.rooms["1"], headers: this.headers(),
    });
    expect(anchor.ok()).toBeTruthy();
    expect((await anchor.json()).exact).toBe(true);
    await expect(page.locator(".map-pane")).toBeVisible();
    await expect(page.locator(".map-pane__confidence")).toHaveAttribute("title", /Confidence: green/);
    await this.arm();
  }

  // Connect through the status button and wait for the start room's block.
  async connect(): Promise<void> {
    const page = this.page;
    await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "disconnected");
    await page.locator("#connection-status").click();
    await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "connected");
    this.token = await page.evaluate(() => (window as Window & { API_TOKEN?: string }).API_TOKEN ?? "");
    const start = this.room(this.walk.start);
    await expect.poll(async () => (await this.liveRoom()).hint ?? "", { intervals: [50, 100, 200] }).toBe(start.hint);
  }

  async arm(): Promise<void> {
    await this.obsButton().click();
    await expect(this.obsButton()).toHaveText("STOP OBS");
  }

  room(id: number): WalkRoom {
    const room = this.walk.rooms.find((r) => r.id === id);
    if (!room) throw new Error(`fixture ${this.walk.name} has no room ${id}`);
    return room;
  }

  headers(): Record<string, string> { return { "X-Session-Token": this.token }; }

  async liveRoom(): Promise<{ seen: boolean; hint?: string; exits?: string }> {
    const response = await this.page.request.get(`${this.stack.baseURL}/api/sessions/${this.session}/map-live-room`, { headers: this.headers() });
    return await response.json();
  }

  async recordingState(): Promise<{ mode: string; pending: number; reason_code?: string; conflict?: unknown }> {
    const response = await this.page.request.get(`${this.stack.baseURL}/api/sessions/${this.session}/map-recording-state`, { headers: this.headers() });
    return await response.json();
  }

  async where(): Promise<{ confidence: string; pending: number; position: WalkCoord | null; zone: string }> {
    const response = await fetch(`${this.stack.baseURL}/mcp`, {
      method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ jsonrpc: "2.0", method: "tools/call", id: 1, params: { name: "mud_where", arguments: {} } }),
    });
    const body = await response.json() as { result?: { content?: Array<{ text?: string }> } };
    const text = body.result?.content?.[0]?.text ?? "";
    const confidence = /Confidence: (\w+)/.exec(text)?.[1] ?? "";
    const pending = Number(/pending_moves: (\d+)/.exec(text)?.[1] ?? "-1");
    const pos = /Position: zone="((?:[^"\\]|\\.)*)" x=(-?\d+) y=(-?\d+) l=(-?\d+)/.exec(text);
    return {
      confidence, pending, zone: pos ? JSON.parse(`"${pos[1]}"`) as string : "",
      position: pos ? { x: Number(pos[2]), y: Number(pos[3]), l: Number(pos[4]) } : null,
    };
  }

  private traceEntries(): Trace[] {
    const raw = readFileSync(this.stack.tracePath, "utf8").trim();
    return raw ? raw.split("\n").map((line) => JSON.parse(line) as Trace) : [];
  }

  // Waits until the replay MUD has played fixture step `index`.
  async waitForStep(index: number): Promise<Trace> {
    let played: Trace | undefined;
    await expect.poll(() => (played = this.traceEntries().find((entry) => entry.step === index)) !== undefined, {
      message: `${this.walk.name}: the replay MUD never played step ${index}`, intervals: [20, 40, 80], timeout: 10_000,
    }).toBe(true);
    return played!;
  }

  // Waits until mudhost has logged the prompt that ends `answer`. mudhost
  // runs the room detector and the tracker on every line before it logs that
  // line, so the logged prompt proves the whole answer (room block, refusal,
  // message) was processed, not merely written by the MUD. Prompts repeat only
  // every 60 answers, and are looked for after the previous proven answer.
  async waitProcessed(answer: Trace): Promise<void> {
    if (this.proven.has(answer.sequence)) return;
    let start = 0;
    for (const [sequence, logId] of this.proven) {
      if (sequence < answer.sequence) start = Math.max(start, logId);
    }
    let found = 0;
    await expect.poll(async () => {
      let after = start;
      for (;;) {
        const response = await this.page.request.get(
          `${this.stack.baseURL}/api/sessions/${this.session}/logs/live?after_id=${after}&limit=1000`, { headers: this.headers() });
        const body = await response.json() as { entries: Array<{ id: number; text: string }>; has_more: boolean; latest_id: number };
        const hit = body.entries.find((entry) => entry.text.trimEnd() === answer.prompt);
        if (hit) { found = hit.id; return true; }
        if (!body.has_more) return false;
        after = body.latest_id;
      }
    }, {
      message: `${this.walk.name}: mudhost never logged the prompt ending answer #${answer.sequence} (${answer.command || "push"})`,
      intervals: [10, 20, 40, 80], timeout: 10_000,
    }).toBe(true);
    this.proven.set(answer.sequence, found);
  }

  // Waits until every `scan` the MUD has answered was processed too: mudhost's
  // scan capture is closed once its answer's blank line went through, so a push
  // released after this cannot fall into it.
  private async waitScansProcessed(): Promise<void> {
    for (const entry of this.traceEntries()) {
      if (entry.step === -1 && entry.command === "scan") await this.waitProcessed(entry);
    }
  }

  async send(command: string): Promise<void> {
    await this.page.locator("#input").fill(command);
    await this.page.locator("#input").press("Enter");
  }

  // The settled state after a step, in the vocabulary of ExpectStep.
  async state(): Promise<string> {
    const [recording, where] = await Promise.all([this.recordingState(), this.where()]);
    const mode = recording.mode === "armed" ? "recording" : recording.mode;
    const reason = mode === "recording" ? "" : ` reason=${(recording.reason_code ?? "").replace(/^mapper\.recording\./, "")}`;
    const p = where.position;
    return `mode=${mode}${reason} pending=${recording.pending + where.pending} confidence=${where.confidence} at=${p ? `${p.x},${p.y},${p.l}` : "?"}`;
  }

  static describe(expected: ExpectStep): string {
    const p = expected.position;
    const reason = expected.mode === "recording" ? "" : ` reason=${expected.reason ?? ""}`;
    return `mode=${expected.mode}${reason} pending=0 confidence=${expected.confidence} at=${p.x},${p.y},${p.l}`;
  }

  // Plays fixture step `index` through the input box (or waits for a server
  // push), waits until mudhost processed the answer and then until the mapper
  // settles in the expected state (also when that state equals the previous
  // one, as after a look: the processed answer is what makes that meaningful).
  async play(index: number, options: { checkState?: boolean; releasePushes?: boolean } = {}): Promise<void> {
    const step = this.walk.steps[index];
    if (step.cmd) await this.send(step.cmd);
    else if (options.releasePushes !== false) {
      // A room block pushed while mudhost's own `scan` capture is open is
      // swallowed (a known defect, see KNOWN_DEFECTS in mapper-walks.spec.ts).
      // mudhost exposes no "scan pending" state and when it scans follows its
      // own rules, so leave it pushQuietMs to send one (0 reproduces the
      // defect), then wait deterministically until every scan the MUD received
      // was processed, which closes the capture.
      if (this.pushQuietMs > 0) {
        await this.page.waitForTimeout(this.pushQuietMs);
        await this.waitScansProcessed();
      }
      this.stack.releasePush(index);
    }
    await this.waitProcessed(await this.waitForStep(index));
    const expected = this.walk.expect.steps[index];
    if (options.checkState !== false) {
      await expect.poll(() => this.state(), {
        message: `${this.walk.name}: state after step ${index} (${step.kind} ${step.cmd ?? "push"})`,
        intervals: [20, 40, 80, 160], timeout: 10_000,
      }).toBe(WalkDriver.describe(expected));
    }
    if (expected.rearm) await this.arm();
  }

  // Recorded rooms of the fixture's zone, as {x,y,l,hint}.
  recordedRooms(): Array<WalkCoord & { hint: string }> {
    return this.stack.query<WalkCoord & { hint: string }>(
      `SELECT x,y,l,hint FROM rooms WHERE map_set_id=${this.stack.seed.map_set_id} ORDER BY x,y,l`,
    );
  }

  recordedEdges(): Array<{ from: WalkCoord; dir: string; to: WalkCoord; door: boolean }> {
    return this.stack.query<{ fx: number; fy: number; fl: number; dir: string; tx: number; ty: number; tl: number; door: number }>(
      `SELECT from_x fx,from_y fy,from_l fl,dir,to_x tx,to_y ty,to_l tl,door FROM map_edges
       WHERE map_set_id=${this.stack.seed.map_set_id} AND kind='corridor' AND source='autorecord'`,
    ).map((e) => ({ from: { x: e.fx, y: e.fy, l: e.fl }, dir: e.dir, to: { x: e.tx, y: e.ty, l: e.tl }, door: e.door === 1 }));
  }
}

export function coordKey(c: WalkCoord): string { return `${c.x},${c.y},${c.l}`; }
