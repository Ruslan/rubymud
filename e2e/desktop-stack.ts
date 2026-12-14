// The desktop app's server for the live E2E: bin/e2e-desktop-host runs
// desktop.Start (loopback, desktop mode, first-run setup) on a fresh temporary
// data directory, without the native window. The desktop server picks its own
// free loopback port (bound, not guessed), and the optional five-room MUD
// listens on port 0, so parallel runs in other checkouts cannot collide.

import { spawn, execFileSync, type ChildProcess } from "node:child_process";
import { createWriteStream, cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, renameSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { basename, join } from "node:path";

import { readJSONLine, repoRoot, stopChild, waitForHTTP } from "./live-stack";

export type DesktopStackOptions = {
  // Start the loopback five-room MUD too (for a custom-server session).
  mud?: boolean;
  // Extra environment for the desktop host (e.g. LC_ALL for its system
  // language).
  env?: Record<string, string>;
};

export class DesktopStack {
  readonly runDir: string;
  readonly artifactsDir: string;
  readonly dataDir: string;
  readonly dbPath: string;
  readonly tracePath: string;
  readonly baseURL: string;
  readonly mudPort: number | null;

  private readonly host: ChildProcess;
  private readonly emulator: ChildProcess | null;

  private constructor(runDir: string, host: ChildProcess, emulator: ChildProcess | null, url: string, mudPort: number | null) {
    this.host = host;
    this.emulator = emulator;
    this.runDir = runDir;
    this.artifactsDir = join(runDir, "artifacts");
    this.dataDir = join(runDir, "data");
    this.dbPath = join(this.dataDir, "mudhost.db");
    this.tracePath = join(runDir, "mud-trace.jsonl");
    this.baseURL = url.replace(/\/$/, "");
    this.mudPort = mudPort;
  }

  static async start(options: DesktopStackOptions = {}): Promise<DesktopStack> {
    for (const bin of ["e2e-desktop-host", "e2e-five-room-mud"]) {
      if (!existsSync(join(repoRoot, "bin", bin))) throw new Error(`bin/${bin} is missing; run the E2E wrapper`);
    }
    const runDir = mkdtempSync(join(tmpdir(), "rubymud-desktop-e2e-"));
    const artifactsDir = join(runDir, "artifacts");
    const dataDir = join(runDir, "data");
    mkdirSync(artifactsDir, { recursive: true });
    mkdirSync(dataDir, { recursive: true });

    let emulator: ChildProcess | null = null;
    let mudPort: number | null = null;
    if (options.mud) {
      emulator = spawn(join(repoRoot, "bin", "e2e-five-room-mud"), [
        "--listen", "127.0.0.1:0", "--trace", join(runDir, "mud-trace.jsonl"),
      ], { cwd: repoRoot, stdio: ["ignore", "pipe", "pipe"] });
      emulator.stderr!.pipe(createWriteStream(join(artifactsDir, "emulator.log")));
      const ready = await readJSONLine(emulator, 10_000) as { ready: boolean; host: string; port: number };
      if (!ready.ready || ready.host !== "127.0.0.1" || !Number.isInteger(ready.port)) {
        await stopChild(emulator);
        throw new Error(`invalid emulator readiness: ${JSON.stringify(ready)}`);
      }
      mudPort = ready.port;
    }

    // A new database's language is "auto" (the system's): pin the locale so
    // the wizard starts in English whatever the machine runs (LC_ALL wins).
    const host = spawn(join(repoRoot, "bin", "e2e-desktop-host"), ["--data-dir", dataDir], {
      cwd: repoRoot, stdio: ["ignore", "pipe", "pipe"], env: { ...process.env, LC_ALL: "en_US.UTF-8", ...options.env },
    });
    host.stderr!.pipe(createWriteStream(join(artifactsDir, "desktop-host.log")));
    let url: string;
    try {
      const ready = await readJSONLine(host, 15_000, "desktop host") as { ready: boolean; url: string };
      if (!ready.ready || !/^http:\/\/127\.0\.0\.1:\d+\/$/.test(ready.url)) throw new Error(`invalid desktop host readiness: ${JSON.stringify(ready)}`);
      url = ready.url;
      await waitForHTTP(url, host, 15_000);
    } catch (error) {
      await stopChild(host);
      if (emulator) await stopChild(emulator);
      throw error;
    }
    return new DesktopStack(runDir, host, emulator, url, mudPort);
  }

  query<T = Record<string, unknown>>(sql: string): T[] {
    const output = execFileSync("sqlite3", ["-json", this.dbPath, sql], {
      cwd: repoRoot, encoding: "utf8", timeout: 10_000,
    }).trim();
    return output ? JSON.parse(output) as T[] : [];
  }

  traceCommands(): string[] {
    if (!existsSync(this.tracePath)) return [];
    return readFileSync(this.tracePath, "utf8").split("\n").filter(Boolean)
      .map((line) => (JSON.parse(line) as { command?: string }).command ?? "");
  }

  async cleanup(preserve: boolean): Promise<string | null> {
    await stopChild(this.host);
    if (this.emulator) await stopChild(this.emulator);
    if (!preserve) {
      rmSync(this.runDir, { recursive: true, force: true });
      return null;
    }
    // A fresh synthetic database: no credentials of a real player, only the
    // local API token of this throwaway run.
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
}
