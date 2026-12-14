// Hotkeys imported from a JMC/Tortilla config keep JMC key names (NUM8, ADD,
// MIN) in the database. They must fire on the numpad as they are, without a
// re-import, and a fired key must never type its digit into the input line.
// The Settings shortcut field records keys that cannot be typed as a name.
import { execFileSync } from "node:child_process";
import { appendFileSync, existsSync } from "node:fs";
import { join } from "node:path";
import { expect, test, type Locator, type Page } from "@playwright/test";

import { LiveStack } from "./live-stack";

const GREETING = "Welcome to the scripting test hall.";

let stack: LiveStack | undefined;
let cursor = 0;

test.afterEach(async ({}, testInfo) => {
  const current = stack;
  stack = undefined;
  cursor = 0;
  if (!current) return;
  const preserve = testInfo.status !== testInfo.expectedStatus || process.env.KEEP_E2E_ARTIFACTS === "1";
  const target = await current.cleanup(preserve);
  if (target) console.log(`E2E artifacts: ${target}`);
});

test("JMC key names fire on the numpad and Settings records numpad keys", async ({ page }) => {
  test.setTimeout(120_000);
  stack = await LiveStack.start({
    scriptMud: true,
    // Rows as an older import stored them, never rewritten.
    beforeMudhost: ({ dbPath, seed }) => {
      const rows = [["NUM8", "north"], ["ADD", "take all"], ["MIN", "drop all"], ["shift+ctrl+F2", "score"], ["home", "west"]];
      const sql = rows.map(([shortcut, command], i) =>
        `INSERT INTO hotkey_rules (profile_id, position, shortcut, command, mobile_row, mobile_order) ` +
        `SELECT profile_id, ${i + 1}, '${shortcut}', '${command}', 0, 0 FROM session_profiles ` +
        `WHERE session_id = ${seed.session_id} ORDER BY order_index DESC LIMIT 1;`).join("\n");
      execFileSync("sqlite3", [dbPath, sql], { encoding: "utf8", timeout: 10_000 });
    },
  });
  const consolePath = join(stack.artifactsDir, "browser.log");
  const log = (text: string) => { if (stack && existsSync(stack.artifactsDir)) appendFileSync(consolePath, text); };
  page.on("console", (message) => log(`[console:${message.type()}] ${message.text()}\n`));
  page.on("pageerror", (error) => log(`[pageerror] ${error.stack ?? error.message}\n`));
  expect(stack.query<{ shortcut: string }>("SELECT shortcut FROM hotkey_rules ORDER BY position").map((r) => r.shortcut))
    .toEqual(["NUM8", "ADD", "MIN", "shift+ctrl+F2", "home"]);

  await page.goto(`${stack.baseURL}/?session_id=${stack.seed.session_id}`);
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "disconnected");
  await page.locator("#connection-status").click();
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "connected");
  await expect(page.locator(".pane-output .output-line .output-text").filter({ hasText: GREETING }).first()).toBeVisible();

  // NumLock on: the numpad types digits and operators, the stored JMC names
  // fire and nothing lands in the input line.
  const input = page.locator("#input");
  await input.click();
  await input.press("Numpad8");
  await expectSent("north");
  await input.press("NumpadAdd");
  await input.press("NumpadSubtract");
  await expectSent("take all", "drop all");
  await input.press("Control+Shift+F2");
  await expectSent("score");
  await expect(input).toHaveValue("");

  // NumLock off: Numpad8 arrives as ArrowUp. It fires NUM8 and does not also
  // walk the command history into the input line.
  await typeLine(page, "look");
  await expectSent("look");
  const prevented = await input.evaluate((el) => {
    const event = new KeyboardEvent("keydown", { key: "ArrowUp", code: "Numpad8", bubbles: true, cancelable: true });
    el.dispatchEvent(event);
    return event.defaultPrevented;
  });
  expect(prevented).toBe(true);
  await expectSent("north");
  await expect(input).toHaveValue("");
  // The real arrow key still walks the history.
  await input.press("ArrowUp");
  await expect(input).toHaveValue("look");
  await input.fill("");
  // NumLock off: Numpad7 arrives as Home. No NUM7 is bound, so the older
  // `home` binding fires from it, as it always did.
  await input.evaluate((el) => {
    el.dispatchEvent(new KeyboardEvent("keydown", { key: "Home", code: "Numpad7", bubbles: true, cancelable: true }));
  });
  await expectSent("west");

  // Settings: the imported rows are listed as stored, and the shortcut field
  // records a numpad key instead of typing its digit.
  const [settings] = await Promise.all([page.context().waitForEvent("page"), page.locator("#btn-open-settings").click()]);
  await settings.waitForLoadState();
  await settings.locator("nav.sidebar").getByRole("button", { name: "Hotkeys", exact: true }).click();
  await expect(settings.locator(".content-header h2")).toHaveText("Hotkeys");
  await expect(settingsRow(settings, "NUM8")).toHaveCount(1);

  const field = settings.locator(".shortcut-add-field input[type=text]");
  await field.click();
  await field.pressSequentially("abc");
  await expect(field).toHaveValue("abc");
  // With a caret in typed text, combinations edit it: Ctrl+Q is not recorded,
  // Ctrl+A selects all. Over the whole text selected, Ctrl+Q is recorded.
  await field.press("Control+KeyQ");
  await expect(field).toHaveValue("abc");
  await field.press("Control+KeyA");
  await expect(field).toHaveValue("abc");
  await field.press("Control+KeyQ");
  await expect(field).toHaveValue("ctrl+q");
  // A numpad key is recorded whatever the field holds.
  await field.press("ArrowRight");
  await field.press("Numpad8");
  await expect(field).toHaveValue("num_8");

  // num_8 is the imported NUM8: a duplicate.
  await settings.getByPlaceholder("Command", { exact: true }).fill("north again");
  await settings.getByRole("button", { name: "Add", exact: true }).click();
  await expect(settings.locator(".form-error")).toHaveText("Shortcut is already bound in this profile.");

  // A new numpad key bound from the field fires in the game.
  await field.fill("");
  await field.press("Numpad5");
  await expect(field).toHaveValue("num_5");
  await settings.getByPlaceholder("Command", { exact: true }).fill("rest");
  const reloaded = page.waitForResponse((r) => r.url().includes(`/api/sessions/${stack!.seed.session_id}/hotkeys`) && r.ok());
  await settings.getByRole("button", { name: "Add", exact: true }).click();
  await expect(settingsRow(settings, "num_5")).toHaveCount(1);
  await reloaded;
  expect(stack.query<{ shortcut: string }>("SELECT shortcut FROM hotkey_rules WHERE command = 'rest'")).toEqual([{ shortcut: "num_5" }]);

  await page.bringToFront();
  await input.click();
  await input.press("Numpad5");
  await expectSent("rest");
  await expect(input).toHaveValue("");
});

async function typeLine(page: Page, line: string): Promise<void> {
  const input = page.locator("#input");
  await input.click();
  await input.fill(line);
  await input.press("Enter");
  await expect(input).toHaveValue("");
}

async function expectSent(...lines: string[]): Promise<void> {
  await expect.poll(async () => (await stack!.receivedCommands(cursor)).map((row) => row.line), {
    message: `MUD should receive ${JSON.stringify(lines)}`,
  }).toEqual(lines);
  cursor += lines.length;
}

function settingsRow(settings: Page, key: string): Locator {
  return settings.locator("table.data-table tbody tr").filter({ has: settings.locator(".key-cell", { hasText: new RegExp(`^${key.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}$`) }) });
}
