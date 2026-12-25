// Helpers for narrated demo videos (scripts/e2e_lua_demo and private replays):
// local GigaEdge TTS, and overlays drawn into the page for the video — pink
// frames that follow their element, a terminal card, a code view and a code
// card. Overlays take no input (pointer-events: none) and move nothing.
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import type { Page } from "@playwright/test";

const TTS = process.env.DEMO_TTS_URL ?? "http://127.0.0.1:9110/v1/audio/speech";

export type Cue = { t: number; file: string; text: string };
export type Card = { kicker?: string; title: string; lines: string[]; voice: string };
export type Segment = Card & { label: string; start: number; end: number; cues: Cue[] };

function joinPath(a: string, b: string): string { return a.endsWith("/") ? a + b : `${a}/${b}`; }

export async function voice(text: string, dir: string): Promise<{ file: string; seconds: number }> {
  mkdirSync(dir, { recursive: true });
  const file = joinPath(dir, createHash("sha1").update(text).digest("hex").slice(0, 16) + ".wav");
  if (!existsSync(file)) {
    const response = await fetch(TTS, {
      method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ model: "tts", input: text, voice: "voice_1", response_format: "wav" }),
    });
    if (!response.ok) throw new Error(`TTS ${response.status}: ${await response.text()}`);
    writeFileSync(file, Buffer.from(await response.arrayBuffer()));
  }
  const seconds = Number(execFileSync("ffprobe", ["-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", file], { encoding: "utf8" }).trim());
  return { file, seconds };
}

// Line numbers of the block that starts at the first line containing `from`
// and ends at the first line after it that is exactly `end)` (or `to` lines).
export function block(file: string, from: string, to?: string): [number, number] {
  const lines = readFileSync(file, "utf8").split("\n");
  const a = lines.findIndex((l) => l.includes(from));
  if (a < 0) throw new Error(`no line with ${from}`);
  let b = a;
  if (to) b = lines.findIndex((l, i) => i >= a && l.includes(to));
  else while (b < lines.length && lines[b] !== "end)") b += 1;
  return [a + 1, b + 1];
}
export function snippet(file: string, [a, b]: [number, number]): string {
  return readFileSync(file, "utf8").split("\n").slice(a - 1, b).join("\n");
}

// Frames are re-queried every animation frame, so a re-rendered panel keeps its frame.
export async function installOverlays(page: Page): Promise<void> {
  await page.evaluate(() => {
    const w = window as unknown as Record<string, unknown>;
    const frames: Array<{ box: HTMLElement; alive: boolean }> = [];
    w.__frames = frames;
    w.__addFrame = (selector: string, text: string, caption: string, rect?: [number, number, number, number]) => {
      const box = document.createElement("div");
      box.style.cssText = "position:fixed;z-index:99997;pointer-events:none;border:3px solid #ec4899;border-radius:10px;" +
        "box-shadow:0 0 0 4px rgba(236,72,153,.22);transition:all .15s ease";
      const label = document.createElement("div");
      label.textContent = caption;
      label.style.cssText = "position:absolute;left:-3px;background:#ec4899;color:#fff;font:600 14px/20px 'DejaVu Sans',sans-serif;" +
        "padding:2px 9px;border-radius:6px;white-space:nowrap";
      box.appendChild(label);
      document.documentElement.appendChild(box);
      const entry = { box, alive: true };
      frames.push(entry);
      const place = (r: { left: number; top: number; width: number; height: number }) => {
        box.style.left = `${r.left - 5}px`; box.style.top = `${r.top - 4}px`;
        box.style.width = `${r.width + 10}px`; box.style.height = `${r.height + 8}px`;
        label.style.top = r.top < 34 ? `${r.height + 10}px` : "-28px";
      };
      const tick = () => {
        if (!entry.alive) return;
        if (rect) {
          place({ left: rect[0], top: rect[1], width: rect[2], height: rect[3] });
        } else {
          const all = Array.from(document.querySelectorAll<HTMLElement>(selector)).filter((el) => !text || (el.textContent ?? "").includes(text));
          const el = all[all.length - 1];
          box.style.borderStyle = el ? "solid" : "dashed";
          if (el) place(el.getBoundingClientRect());
        }
        requestAnimationFrame(tick);
      };
      tick();
    };
    w.__clearFrames = () => { for (const f of frames.splice(0)) { f.alive = false; f.box.remove(); } };
  });
}

export async function frame(page: Page, selector: string, text: string, caption: string): Promise<void> {
  await page.evaluate(([s, t, c]) => (window as unknown as { __addFrame: (s: string, t: string, c: string) => void }).__addFrame(s, t, c), [selector, text, caption]);
}

export async function frameLines(page: Page, [a, b]: [number, number], caption: string): Promise<void> {
  const rect = await page.evaluate(([x, y]) => {
    const first = document.getElementById(`L${x}`)!.getBoundingClientRect();
    let right = first.right, bottom = first.bottom;
    for (let i = x; i <= y; i += 1) {
      const r = document.getElementById(`L${i}`)!.getBoundingClientRect();
      right = Math.max(right, r.right); bottom = Math.max(bottom, r.bottom);
    }
    return [first.left, first.top, right - first.left, bottom - first.top] as [number, number, number, number];
  }, [a, b]);
  await page.evaluate(([r, c]) => (window as unknown as { __addFrame: (s: string, t: string, c: string, r: unknown) => void }).__addFrame("", "", c as string, r), [rect, caption] as const);
}

export async function clearFrames(page: Page): Promise<void> {
  await page.evaluate(() => (window as unknown as { __clearFrames: () => void }).__clearFrames());
}

export async function terminal(page: Page, lines: string[] | null): Promise<void> {
  await page.evaluate((ls) => {
    document.getElementById("demo-terminal")?.remove();
    if (!ls) return;
    const box = document.createElement("pre");
    box.id = "demo-terminal";
    box.style.cssText = "position:fixed;left:40px;right:40px;top:90px;z-index:99996;margin:0;padding:18px 22px;background:#0b0e12;" +
      "color:#c9d4df;border:1px solid #2f3a44;border-radius:10px;font:15px/1.6 'DejaVu Sans Mono',monospace;white-space:pre-wrap;" +
      "box-shadow:0 12px 40px rgba(0,0,0,.5)";
    const head = document.createElement("div");
    head.textContent = "терминал стенда";
    head.style.cssText = "color:#7d8b99;margin-bottom:8px;font-size:13px";
    box.appendChild(head);
    for (const l of ls) {
      const line = document.createElement("div");
      line.textContent = l || " ";
      if (l.startsWith("$")) line.style.color = "#fde68a";
      box.appendChild(line);
    }
    document.body.appendChild(box);
  }, lines);
}

// columns 1 makes a scrollable single column (see scrollCode); 2 fits a short file on one screen.
export async function codeView(page: Page, source: string | null, path: string, columns = 2): Promise<void> {
  await page.evaluate(([src, p, cols]) => {
    document.getElementById("demo-code")?.remove();
    if (src === null) return;
    const box = document.createElement("div");
    box.id = "demo-code";
    box.style.cssText = "position:fixed;inset:0;z-index:99990;background:#0f1318;color:#d7e0ea;overflow:hidden";
    const head = document.createElement("div");
    head.textContent = `папка скриптов → ${p}`;
    head.style.cssText = "padding:10px 18px;background:#18202a;border-bottom:1px solid #2c3845;font:600 15px/22px 'DejaVu Sans',sans-serif;color:#93c5fd";
    const main = document.createElement("div");
    main.id = "demo-code-main";
    main.style.cssText = cols === 1
      ? "position:relative;padding:10px 18px 40vh;font:15px/20px 'DejaVu Sans Mono',monospace;height:calc(100vh - 43px);overflow-y:auto;box-sizing:border-box"
      : "column-count:2;column-gap:30px;padding:10px 18px;font:13.5px/17.5px 'DejaVu Sans Mono',monospace";
    src.replace(/\n$/, "").split("\n").forEach((l, i) => {
      const line = document.createElement("div");
      line.id = `L${i + 1}`;
      line.style.cssText = "white-space:pre;break-inside:avoid" + (l.trim().startsWith("--") ? ";color:#7d8b99" : "");
      const n = document.createElement("span");
      n.textContent = String(i + 1).padStart(3, " ") + "  ";
      n.style.color = "#4b5663";
      line.append(n, document.createTextNode(l || " "));
      main.appendChild(line);
    });
    box.append(head, main);
    document.body.appendChild(box);
  }, [source, path, columns] as const);
}

// Scrolls a single-column code view so `line` sits a third from the top.
export async function scrollCode(page: Page, line: number): Promise<void> {
  await page.evaluate((n) => {
    const main = document.getElementById("demo-code-main");
    const el = document.getElementById(`L${n}`);
    if (main && el) main.scrollTo({ top: el.offsetTop - main.clientHeight / 3, behavior: "smooth" });
  }, line);
  await page.waitForTimeout(700);
}

export async function codeCard(page: Page, title: string | null, code: string, file = ""): Promise<void> {
  await page.evaluate(([t, c, f]) => {
    document.getElementById("demo-code-card")?.remove();
    if (t === null) return;
    const box = document.createElement("div");
    box.id = "demo-code-card";
    box.style.cssText = "position:fixed;left:16px;top:44px;width:min(720px,52vw);z-index:99995;background:rgba(11,14,18,.97);" +
      "border:2px solid #3b82f6;border-radius:10px;padding:10px 14px;box-shadow:0 12px 40px rgba(0,0,0,.55);pointer-events:none;overflow:hidden";
    const head = document.createElement("div");
    head.textContent = f ? `${t} · ${f}` : t;
    head.style.cssText = "font:600 13px/18px 'DejaVu Sans',sans-serif;color:#93c5fd;margin-bottom:6px";
    const pre = document.createElement("pre");
    pre.textContent = c;
    pre.style.cssText = "margin:0;font:13px/17px 'DejaVu Sans Mono',monospace;color:#e5e7eb;white-space:pre;overflow:hidden;text-overflow:ellipsis";
    box.append(head, pre);
    document.body.appendChild(box);
  }, [title, code, file] as const);
}
