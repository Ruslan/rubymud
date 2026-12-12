import { execFileSync } from "node:child_process";
import { existsSync, readdirSync, rmSync } from "node:fs";
import { join } from "node:path";
import { expect, test, type Page } from "@playwright/test";

import { LiveStack } from "./live-stack";

// Log archiving end to end: lines older than seven days move into a compressed
// archive in <data dir>/logs, Settings → Logs search still finds them, and
// deleting the archive file just makes that period disappear. mudhost takes
// the size threshold from the loopback-only test hook
// MUDHOST_TEST_LOG_ARCHIVE_MIN_BYTES and then checks every second.
// All log text is invented.

const OLD_WORD = "zephyrquill";
const RECENT_WORD = "glimmerfen";

let stack: LiveStack;
let failed = false;

function sqlTime(daysAgo: number, minute: number): string {
  return new Date(Date.now() - daysAgo * 86_400_000 + minute * 60_000).toISOString();
}

test.beforeAll(async () => {
  stack = await LiveStack.start({
    mudhostEnv: { MUDHOST_TEST_LOG_ARCHIVE_MIN_BYTES: "1" },
    beforeMudhost: ({ dbPath, seed }) => {
      const rows: string[] = [];
      const line = (text: string, at: string) =>
        rows.push(`(${seed.session_id}, 'mud', 'main', '${text}', '${text}', 'mud', '${at}', '${at}')`);
      line(`the ${OLD_WORD} lantern glows over the harbor`, sqlTime(40, 0));
      line("a quiet gull circles the pier", sqlTime(40, 1));
      line(`another ${OLD_WORD} drifts past the copper gate`, sqlTime(39, 0));
      line(`the last ${OLD_WORD} settles on the ridge`, sqlTime(38, 0));
      line(`a ${RECENT_WORD} hums in the meadow`, sqlTime(0, -60));
      execFileSync("sqlite3", [dbPath,
        "INSERT INTO log_entries (session_id, stream, window_name, raw_text, plain_text, source_type, received_at, created_at) VALUES " + rows.join(", ") + ";",
      ], { encoding: "utf8", timeout: 10_000 });
    },
  });
});
test.afterEach(async ({}, testInfo) => { if (testInfo.status !== testInfo.expectedStatus) failed = true; });
test.afterAll(async () => {
  const target = await stack?.cleanup(failed || process.env.KEEP_E2E_ARTIFACTS === "1");
  if (target) console.log(`E2E artifacts: ${target}`);
});

function archives(): string[] {
  const dir = join(stack.runDir, "logs");
  return existsSync(dir) ? readdirSync(dir).filter((name) => name.endsWith(".sqlite.zst")) : [];
}

async function search(page: Page, word: string): Promise<void> {
  const box = page.getByPlaceholder(/Search logs|Поиск по логам/);
  await box.fill(word);
  await box.press("Enter");
}

test("archived lines stay searchable and a deleted archive just disappears", async ({ page }) => {
  const problems: string[] = [];
  page.on("pageerror", (error) => problems.push(error.message));
  page.on("console", (message) => { if (message.type() === "error") problems.push(message.text()); });
  page.on("response", (response) => { if (response.url().includes("/logs") && response.status() >= 400) problems.push(`${response.status()} ${response.url()}`); });

  // The archiver runs at start: the three old days go into one archive.
  await expect.poll(() => archives(), { timeout: 30_000 }).toHaveLength(1);
  await expect.poll(() => stack.query<{ value: string }>("SELECT value FROM app_settings WHERE key = 'logs.archive.boundary_id'")[0]?.value ?? "", { timeout: 30_000 }).not.toBe("");
  await expect.poll(() => stack.query<{ n: number }>(`SELECT count(*) AS n FROM log_entries WHERE plain_text LIKE '%${OLD_WORD}%'`)[0]?.n, { timeout: 30_000 }).toBe(0);
  const [name] = archives();
  expect(name).toMatch(/^logs-\d{4}-\d{2}-\d{2}_\d{4}-\d{2}-\d{2}\.sqlite\.zst$/);

  await page.goto(`${stack.baseURL}/settings?session_id=${stack.seed.session_id}#logs`);
  await search(page, OLD_WORD);
  const matches = page.locator(".search-match-line");
  await expect(matches).toHaveCount(3);
  await expect(matches.first()).toContainText(OLD_WORD);

  // Context of an archived hit comes from the archive.
  await page.getByRole("button", { name: /View Context|Контекст/ }).first().click();
  await expect(page.locator(".log-line", { hasText: "a quiet gull circles the pier" })).toBeVisible();

  // Recent lines live in the main database.
  await page.getByRole("button", { name: /Back to Browsing|Назад к просмотру/ }).click().catch(() => {});
  await search(page, RECENT_WORD);
  await expect(page.locator(".search-match-line")).toHaveCount(1);

  // Deleting the archive file removes that period, nothing else.
  rmSync(join(stack.runDir, "logs", name), { force: true });
  await search(page, OLD_WORD);
  await expect(page.getByText(new RegExp(`No matches found for "${OLD_WORD}"|ничего не найдено`))).toBeVisible();
  await search(page, RECENT_WORD);
  await expect(page.locator(".search-match-line")).toHaveCount(1);

  const download = await page.evaluate(async (sessionID) => {
    const response = await fetch(`/api/sessions/${sessionID}/logs/download`, { headers: { "X-Session-Token": (window as unknown as { API_TOKEN: string }).API_TOKEN } });
    return { status: response.status, text: await response.text() };
  }, stack.seed.session_id);
  expect(download.status).toBe(200);
  expect(download.text).toContain(RECENT_WORD);
  expect(download.text).not.toContain(OLD_WORD);

  expect(problems).toEqual([]);
});
