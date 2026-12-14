import { spawn, execFileSync, type ChildProcess } from "node:child_process";
import { chmodSync, createWriteStream, cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { basename, dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
export const repoRoot = resolve(here, "..");

type SeedResult = {
  session_id: number;
  map_set_id: number;
  rooms: Record<string, { zone: string; x: number; y: number; l: number }>;
  import_archive?: string;
};

export type LiveStackOptions = {
  autorecord?: boolean;
  darkRoom?: number;
  roomBoundary?: boolean;
  oneWayRavine?: boolean;
  dynamicCrate?: boolean;
  hiddenHatch?: boolean;
  doorCorridor?: boolean;
  // A ledge whose north is a deadly room: the MUD kills the character there and
  // hangs up (fiveroom.WorldOptions.DeathTrap). Only the yard is seeded.
  deathTrap?: boolean;
  // Hold back each step's room block this long (ms), as a lagging MUD.
  moveReplyDelayMs?: number;
  // RMUD's brief mode: the fake MUD answers a step with the room's name and
  // exits only and a look with the full room (fiveroom brief.go); the whole
  // gallery is seeded with its descriptions.
  brief?: boolean;
  // With deathTrap: the ledge and the target beyond the deadly cell are on the
  // map too, and the deadly cell is marked; the detour is not.
  deathTrapTarget?: boolean;
  // With deathTrap: the yard opens west onto a chasm whose middle cell kills a
  // character who is not flying (взлететь / приземлиться / аффекты). The whole
  // chasm and the way round it are on the map; nothing is marked.
  noFly?: boolean;
  // Seed no map set at all; the seeder writes a synthetic import ZIP instead.
  noMapSet?: boolean;
  // Five-room loop plus a Room 1 corridor, a placed leaf annex and a legacy
  // screen overlap (see mapperfixture.Options.MapDebts).
  mapDebts?: boolean;
  // An anonymized walk (e2e/fixtures/walks/*.json, relative to the repo root):
  // the replay MUD serves it and only its start room is seeded.
  walkFixture?: string;
  // Let the replay MUD fire scripted server pushes on its own timer instead of
  // waiting for releasePush (the demo).
  timedPushes?: boolean;
  // With walkFixture: a due server push goes out as soon as mudhost sends
  // `scan`, before the scan reply (a room block arriving inside the scan reply
  // window, which the capture once swallowed).
  pushOnScan?: boolean;
  // With walkFixture: seed an empty editable map set (nothing recorded yet).
  emptyMapSet?: boolean;
  // Serve the scripting test MUD (bin/e2e-script-mud) instead of a mapper
  // world: no map set is seeded, and pushLines/receivedCommands drive it.
  scriptMud?: boolean;
  // Extra environment for the mudhost process (e.g. the test-only release
  // feed MUDHOST_TEST_UPDATE_CHECK_URL).
  mudhostEnv?: Record<string, string>;
  // Runs after the fixture is seeded and before mudhost first starts (e.g. to
  // insert old log lines with sqlite3).
  beforeMudhost?: (ctx: { dbPath: string; runDir: string; seed: SeedResult }) => void;
};

// One command line the scripting test MUD received, exactly as sent.
export type ReceivedCommand = { sequence: number; connection: number; line: string };

export class LiveStack {
  readonly runDir: string;
  readonly artifactsDir: string;
  readonly dbPath: string;
  readonly tracePath: string;
  readonly seed: SeedResult;

  private emulator: ChildProcess;
  // The fake MUD holds this port for the whole run, so no concurrent run can
  // have it: it is what tells our mudhost apart from another worktree's.
  private readonly mudPort: number;
  private mudhost: ChildProcess | null = null;
  private webPort = 0;
  private readonly mudhostEnv: Record<string, string>;
  // The scripting test MUD's loopback control port (scriptMud only).
  private readonly controlPort: number;

  private constructor(runDir: string, emulator: ChildProcess, seed: SeedResult, mudPort: number, mudhostEnv: Record<string, string>, controlPort: number) {
    this.runDir = runDir;
    this.artifactsDir = join(runDir, "artifacts");
    this.dbPath = join(runDir, "mudhost.db");
    this.tracePath = join(runDir, "mud-trace.jsonl");
    this.emulator = emulator;
    this.seed = seed;
    this.mudPort = mudPort;
    this.mudhostEnv = mudhostEnv;
    this.controlPort = controlPort;
  }

  get baseURL(): string {
    return `http://127.0.0.1:${this.webPort}`;
  }

  static async start(options: LiveStackOptions = {}): Promise<LiveStack> {
    const runDir = mkdtempSync(join(tmpdir(), "rubymud-mapper-e2e-"));
    const artifactsDir = join(runDir, "artifacts");
    mkdirSync(artifactsDir, { recursive: true });
    const tracePath = join(runDir, "mud-trace.jsonl");
    const emulator = options.scriptMud
      ? spawn(join(repoRoot, "bin", "e2e-script-mud"), ["--listen", "127.0.0.1:0", "--control", "127.0.0.1:0"], { cwd: repoRoot, stdio: ["ignore", "pipe", "pipe"] })
      : options.walkFixture
      ? spawn(join(repoRoot, "bin", "e2e-walk-mud"), [
        "--listen", "127.0.0.1:0", "--trace", tracePath, "--fixture", resolve(repoRoot, options.walkFixture),
        ...(options.timedPushes ? [] : ["--control", join(runDir, "control")]),
        ...(options.pushOnScan ? ["--push-on-scan"] : []),
      ], { cwd: repoRoot, stdio: ["ignore", "pipe", "pipe"] })
      : spawn(join(repoRoot, "bin", "e2e-five-room-mud"), [
        "--listen", "127.0.0.1:0", "--trace", tracePath,
        ...(options.darkRoom ? ["--dark-room", String(options.darkRoom)] : []),
        ...(options.roomBoundary ? ["--room-boundary"] : []),
        ...(options.oneWayRavine ? ["--one-way-ravine"] : []),
        ...(options.dynamicCrate ? ["--dynamic-crate"] : []),
        ...(options.hiddenHatch ? ["--hidden-hatch"] : []),
        ...(options.doorCorridor ? ["--door-corridor"] : []),
        ...(options.deathTrap ? ["--death-trap"] : []),
        ...(options.noFly ? ["--no-fly"] : []),
        ...(options.moveReplyDelayMs ? ["--move-reply-delay-ms", String(options.moveReplyDelayMs)] : []),
        ...(options.brief ? ["--brief"] : []),
      ], { cwd: repoRoot, stdio: ["ignore", "pipe", "pipe"] });
    emulator.stderr!.pipe(createWriteStream(join(artifactsDir, "emulator.log")));
    const ready = await readJSONLine(emulator, 10_000) as { ready: boolean; host: string; port: number; control_port?: number };
    if (!ready.ready || ready.host !== "127.0.0.1" || !Number.isInteger(ready.port) || (options.scriptMud && !Number.isInteger(ready.control_port))) {
      await stopChild(emulator);
      throw new Error(`invalid emulator readiness: ${JSON.stringify(ready)}`);
    }

    const dbPath = join(runDir, "mudhost.db");
    let seed: SeedResult;
    try {
      const seedArgs = [
        "--run-dir", runDir, "--db", dbPath,
        "--mud-host", ready.host, "--mud-port", String(ready.port),
      ];
      if (options.autorecord) seedArgs.push("--autorecord");
      if (options.oneWayRavine) seedArgs.push("--one-way-ravine");
      if (options.dynamicCrate) seedArgs.push("--dynamic-crate");
      if (options.hiddenHatch) seedArgs.push("--hidden-hatch");
      if (options.doorCorridor) seedArgs.push("--door-corridor");
      if (options.deathTrap) seedArgs.push("--death-trap");
      if (options.deathTrapTarget) seedArgs.push("--death-trap-target");
      if (options.noFly) seedArgs.push("--no-fly");
      if (options.noMapSet || options.scriptMud) seedArgs.push("--no-map-set");
      if (options.mapDebts) seedArgs.push("--map-debts");
      if (options.brief) seedArgs.push("--brief");
      if (options.walkFixture) seedArgs.push("--walk", resolve(repoRoot, options.walkFixture));
      if (options.walkFixture && options.emptyMapSet) seedArgs.push("--walk-empty");
      const output = execFileSync(join(repoRoot, "bin", "e2e-mapper-fixture"), seedArgs, { cwd: repoRoot, encoding: "utf8", timeout: 15_000 });
      seed = JSON.parse(output) as SeedResult;
      options.beforeMudhost?.({ dbPath, runDir, seed });
    } catch (error) {
      await stopChild(emulator);
      throw error;
    }

    const stack = new LiveStack(runDir, emulator, seed, ready.port, options.mudhostEnv ?? {}, ready.control_port ?? 0);
    try {
      await stack.startMudhost();
    } catch (error) {
      await stopChild(emulator);
      throw error;
    }
    return stack;
  }

  async restartMudhost(): Promise<void> {
    if (this.mudhost) {
      await stopChild(this.mudhost);
      this.mudhost = null;
    }
    await this.startMudhost();
  }

  // Lets the walk replay MUD send scripted server push `step` (walkFixture).
  releasePush(step: number): void {
    const dir = join(this.runDir, "control");
    mkdirSync(dir, { recursive: true });
    writeFileSync(join(dir, `release-${step}`), "");
  }

  // Sends lines (ANSI allowed) from the scripting test MUD to the connected
  // client, in one write.
  async pushLines(...lines: string[]): Promise<void> {
    const response = await fetch(`${this.controlURL()}/push`, {
      method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ lines }),
    });
    if (!response.ok) throw new Error(`push failed: ${response.status} ${await response.text()}`);
  }

  // Every command line the scripting test MUD received after sequence
  // `after`, exactly as the client sent it.
  async receivedCommands(after = 0): Promise<ReceivedCommand[]> {
    const response = await fetch(`${this.controlURL()}/received?after=${after}`);
    if (!response.ok) throw new Error(`received failed: ${response.status}`);
    return ((await response.json()) as { received: ReceivedCommand[] }).received;
  }

  private controlURL(): string {
    if (!this.controlPort) throw new Error("this stack does not run the scripting test MUD");
    return `http://127.0.0.1:${this.controlPort}`;
  }

  query<T = Record<string, unknown>>(sql: string): T[] {
    const output = execFileSync("sqlite3", ["-json", this.dbPath, sql], {
      cwd: repoRoot, encoding: "utf8", timeout: 10_000,
    }).trim();
    return output ? JSON.parse(output) as T[] : [];
  }

  async cleanup(preserve: boolean): Promise<string | null> {
    if (this.mudhost) await stopChild(this.mudhost);
    await stopChild(this.emulator);
    if (!preserve) {
      rmSync(this.runDir, { recursive: true, force: true });
      return null;
    }
	this.prepareShareableArtifacts();
    const targetRoot = join(repoRoot, "tmp", "e2e-artifacts");
    mkdirSync(targetRoot, { recursive: true });
    const target = join(targetRoot, basename(this.runDir));
    try {
      renameSync(this.runDir, target);
    } catch {
      cpSync(this.runDir, target, { recursive: true });
      rmSync(this.runDir, { recursive: true, force: true });
    }
    return target;
  }

	private prepareShareableArtifacts(): void {
		for (const name of ["browser.log", "mudhost.log", "emulator.log"]) {
			const path = join(this.artifactsDir, name);
			if (!existsSync(path)) continue;
			const sanitized = redactLog(readFileSync(path, "utf8"), String(this.seed.session_id));
			writeFileSync(path, sanitized);
			chmodSync(path, 0o600);
			if (sanitized.includes(`session_id=${this.seed.session_id}`)) throw new Error(`${name} still contains the session credential`);
		}
		chmodSync(this.dbPath, 0o600);
		for (const suffix of ["-shm", "-wal"]) {
			const sidecar = `${this.dbPath}${suffix}`;
			if (existsSync(sidecar)) chmodSync(sidecar, 0o600);
		}
		writeFileSync(join(this.artifactsDir, "SECURITY.md"), [
			"# Sensitive local diagnostics",
			"",
			"Text logs are sanitized before preservation. Playwright network tracing is disabled.",
			"The full `mudhost.db` is retained for local diagnosis and may contain API/session credentials.",
			"It is mode 0600 and must not be uploaded or shared; delete the artifact directory after use.",
			"",
		].join("\n"), { mode: 0o600 });
	}

  // The web port is reserved by binding :0 and releasing it, so another E2E run
  // (other worktrees run the suite concurrently) can take it before mudhost
  // binds. Readiness therefore means "this port serves OUR database", proven by
  // our session pointing at our fake MUD's port; on a lost race mudhost exits or
  // the check fails, and the start is retried on a fresh port.
  private async startMudhost(): Promise<void> {
    if (!existsSync(join(repoRoot, "bin", "mudhost"))) throw new Error("bin/mudhost is missing; run the E2E wrapper");
    let lastError: unknown = null;
    for (let attempt = 0; attempt < 5; attempt += 1) {
      // A restart keeps its origin (and the browser's per-origin storage) when
      // the old port is still free.
      if (attempt > 0 || this.webPort === 0) this.webPort = await reserveLoopbackPort();
      const out = createWriteStream(join(this.artifactsDir, "mudhost.log"), { flags: "a" });
      const child = spawn(join(repoRoot, "bin", "mudhost"), [
        "--db", this.dbPath,
        "--config-dir", join(this.runDir, "config"),
        "--listen", `127.0.0.1:${this.webPort}`,
        "--mcp",
      // A new database's language is "auto" (the system's): pin the locale so
      // the specs see English whatever the machine runs (LC_ALL wins).
      ], { cwd: repoRoot, stdio: ["ignore", "pipe", "pipe"], env: { ...process.env, LC_ALL: "en_US.UTF-8", ...this.mudhostEnv } });
      child.stdout!.pipe(out, { end: false });
      child.stderr!.pipe(out, { end: false });
      try {
        await waitForOwnServer(this.baseURL, this.mudPort, child, 15_000);
        this.mudhost = child;
        return;
      } catch (error) {
        lastError = error;
        await stopChild(child);
      }
    }
    throw lastError instanceof Error ? lastError : new Error(String(lastError));
  }
}

async function waitForOwnServer(baseURL: string, mudPort: number, child: ChildProcess, timeoutMS: number): Promise<void> {
  await waitForHTTP(`${baseURL}/`, child, timeoutMS);
  const boot = await (await fetch(`${baseURL}/`)).text();
  const token = /window\.API_TOKEN=("(?:[^"\\]|\\.)*")/.exec(boot)?.[1];
  if (!token) throw new Error(`no API token on ${baseURL}`);
  const response = await fetch(`${baseURL}/api/sessions`, { headers: { "X-Session-Token": JSON.parse(token) as string } });
  const sessions = response.ok ? await response.json() as Array<{ mud_port?: number }> : [];
  if (child.exitCode !== null || child.signalCode !== null) throw new Error("mudhost exited after readiness");
  if (!sessions.some((session) => session.mud_port === mudPort)) {
    throw new Error(`${baseURL} is not this run's mudhost (no session for MUD port ${mudPort})`);
  }
}

function redactLog(text: string, sessionID: string): string {
	return text
		.replace(new RegExp(`([?&]session_id=)${sessionID}(?=(&|\\s|$))`, "g"), "$1[REDACTED]")
		.replace(/([?&](?:token|api_token|preview_token)=)[^&\s]+/gi, "$1[REDACTED]")
		.replace(/(authorization:\s*bearer\s+)[^\s]+/gi, "$1[REDACTED]")
		.replace(/(x-session-token["':=\s]+)[^\s,"'}]+/gi, "$1[REDACTED]");
}

async function reserveLoopbackPort(): Promise<number> {
  return await new Promise((resolvePort, reject) => {
    const server = createServer();
    server.once("error", reject);
    server.listen(0, "127.0.0.1", () => {
      const address = server.address();
      if (!address || typeof address === "string") return reject(new Error("failed to reserve port"));
      server.close((error) => error ? reject(error) : resolvePort(address.port));
    });
  });
}

export async function readJSONLine(child: ChildProcess, timeoutMS: number, label = "emulator"): Promise<unknown> {
  return await new Promise((resolveLine, reject) => {
    let buffer = "";
    const timer = setTimeout(() => reject(new Error(`${label} readiness timed out`)), timeoutMS);
    child.once("exit", (code) => reject(new Error(`${label} exited before readiness (${code})`)));
    child.stdout!.on("data", (chunk: Buffer) => {
      buffer += chunk.toString("utf8");
      const newline = buffer.indexOf("\n");
      if (newline < 0) return;
      clearTimeout(timer);
      try { resolveLine(JSON.parse(buffer.slice(0, newline))); }
      catch (error) { reject(error); }
    });
  });
}

export async function waitForHTTP(url: string, child: ChildProcess, timeoutMS: number): Promise<void> {
  const deadline = Date.now() + timeoutMS;
  while (Date.now() < deadline) {
    if (child.exitCode !== null) throw new Error(`mudhost exited before readiness (${child.exitCode})`);
    try {
      const response = await fetch(url);
      if (response.ok) return;
    } catch { /* readiness poll */ }
    await new Promise((resolveWait) => setTimeout(resolveWait, 50));
  }
  throw new Error(`mudhost readiness timed out: ${url}`);
}

export async function stopChild(child: ChildProcess): Promise<void> {
  if (child.exitCode !== null || child.signalCode !== null) return;
  child.kill("SIGTERM");
  const exited = new Promise<void>((resolveExit) => child.once("exit", () => resolveExit()));
  const graceful = await Promise.race([
    exited.then(() => true),
    new Promise<boolean>((resolveWait) => setTimeout(() => resolveWait(false), 3_000)),
  ]);
  if (!graceful && child.exitCode === null) {
    child.kill("SIGKILL");
    await exited;
  }
}
