import { appendFileSync } from "node:fs";
import { join } from "node:path";
import { expect, test, type Page } from "@playwright/test";

import { DesktopStack, type DesktopStackOptions } from "./desktop-stack";

// The desktop app's first launch on a fresh database: the setup wizard, then
// the app in the chosen state. Each test gets its own desktop server and
// fresh data directory.

const stacks: DesktopStack[] = [];
let failed = false;

test.use({ locale: "en-US" });
test.afterEach(async ({}, testInfo) => { if (testInfo.status !== testInfo.expectedStatus) failed = true; });
test.afterAll(async () => {
  const preserve = failed || process.env.KEEP_E2E_ARTIFACTS === "1";
  for (const stack of stacks) {
    const target = await stack.cleanup(preserve);
    if (target) console.log(`E2E artifacts: ${target}`);
  }
});

async function startStack(page: Page, options: DesktopStackOptions = {}): Promise<DesktopStack> {
  const stack = await DesktopStack.start(options);
  stacks.push(stack);
  const consolePath = join(stack.artifactsDir, "browser.log");
  page.on("console", (message) => appendFileSync(consolePath, `[console:${message.type()}] ${message.text()}\n`));
  page.on("pageerror", (error) => appendFileSync(consolePath, `[pageerror] ${error.stack ?? error.message}\n`));
  return stack;
}

function wizard(page: Page, name = "Welcome to RubyMUD") {
  return page.getByRole("dialog", { name });
}

function marker(stack: DesktopStack): string {
  return stack.query<{ value: string }>("SELECT value FROM app_settings WHERE key = 'desktop.first_run_preset'")[0]?.value ?? "";
}

function language(stack: DesktopStack): string {
  return stack.query<{ value: string }>("SELECT value FROM app_settings WHERE key = 'language'")[0]?.value ?? "";
}

async function expectNoWizardAfterReload(page: Page): Promise<void> {
  await page.reload();
  await expect(page.locator("#connection-status")).toBeVisible();
  await expect(page.locator(".first-run-wizard")).toHaveCount(0);
}

test("custom server: wizard → session on the five-room MUD → connect via the pill", async ({ page }) => {
  const stack = await startStack(page, { mud: true });
  await page.goto(`${stack.baseURL}/`);
  const dialog = wizard(page);
  await expect(dialog).toBeVisible();
  expect(marker(stack)).toBe("");

  await dialog.getByRole("radio", { name: /Your own server/ }).check();
  await dialog.getByLabel("Name", { exact: true }).fill("Test Location");
  await dialog.getByLabel("Port", { exact: true }).fill(String(stack.mudPort));
  await dialog.getByLabel("Send after connecting", { exact: true }).fill("scan");
  // A missing address is refused before anything is written.
  await dialog.getByRole("button", { name: "Finish" }).click();
  await expect(dialog.getByRole("alert")).toHaveText("Enter the server address.");
  expect(stack.query("SELECT id FROM sessions")).toEqual([]);
  expect(marker(stack)).toBe("");

  // So is a port typed into the address: it has a field of its own.
  await dialog.getByLabel("Host", { exact: true }).fill("mud.example.org:4000");
  await dialog.getByRole("button", { name: "Finish" }).click();
  await expect(dialog.getByRole("alert")).toHaveText("Put the port in the Port field; enter only the host name here, such as mud.example.org.");
  await expect(dialog.getByLabel("Host", { exact: true })).toHaveAttribute("aria-invalid", "true");
  expect(stack.query("SELECT id FROM sessions")).toEqual([]);

  await dialog.getByLabel("Host", { exact: true }).fill("127.0.0.1");
  // Typing into the refused field clears its error at once.
  await expect(dialog.getByRole("alert")).toBeHidden();
  await expect(dialog.getByLabel("Host", { exact: true })).not.toHaveAttribute("aria-invalid", "true");
  await page.screenshot({ path: join(stack.artifactsDir, "wizard-custom.png") });
  await dialog.getByRole("button", { name: "Finish" }).click();

  await expect(page).toHaveURL(/[?&]session_id=\d+/);
  await expect(page.locator(".first-run-wizard")).toHaveCount(0);
  expect(stack.query("SELECT name, mud_host, mud_port, initial_commands, mccp_enabled, mapper_format FROM sessions")).toEqual([
    { name: "Test Location", mud_host: "127.0.0.1", mud_port: stack.mudPort, initial_commands: "scan", mccp_enabled: 1, mapper_format: "builtin:diku-en" },
  ]);
  expect(marker(stack)).toBe("custom");
  // The custom session gets the coach, not the RMUD key hint.
  await expect(page.locator(".first-connect-hint__text")).toHaveText("Click to connect to Test Location (127.0.0.1)");
  await expect(page.locator(".first-run-hint")).toHaveCount(0);

  await page.locator("#connection-status").click();
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "connected");
  await expect(page.locator(".pane-output").first()).toContainText("Loop Room 1");
  await expect.poll(() => stack.traceCommands()).toContain("scan");

  await expectNoWizardAfterReload(page);
});

test("RMUD: wizard in Russian → RMUD session and key hint, never connected", async ({ page }) => {
  const stack = await startStack(page);
  await page.goto(`${stack.baseURL}/`);
  await expect(wizard(page)).toBeVisible();
  // The language switch relabels the wizard in place.
  await wizard(page).getByRole("button", { name: "Русский" }).click();
  const dialog = wizard(page, "Добро пожаловать в RubyMUD");
  await expect(dialog).toBeVisible();
  await expect(dialog.getByRole("radio", { name: /Свой сервер/ })).toBeVisible();

  await dialog.getByRole("radio", { name: /RMUD/ }).check();
  await dialog.getByRole("button", { name: "Готово" }).click();

  await expect(page).toHaveURL(/[?&]session_id=\d+/);
  await expect(page.locator(".first-run-hint")).toBeVisible();
  await expect(page.locator("html")).toHaveAttribute("lang", "ru");
  await expect(page.locator(".first-connect-hint__text")).toHaveText("Нажмите, чтобы подключиться к RMUD (rmud.org)");
  expect(stack.query("SELECT name, mud_host, mud_port, last_connected_at FROM sessions")).toEqual([
    { name: "RMUD", mud_host: "rmud.org", mud_port: 4000, last_connected_at: null },
  ]);
  expect(marker(stack)).toBe("rmud");
  // Russian on an English system is the player's own pick: kept as ru.
  expect(language(stack)).toBe("ru");

  await expectNoWizardAfterReload(page);
  await expect(page.locator(".first-run-hint")).toBeVisible();
});

test("system language: the wizard starts in it and finishing keeps auto", async ({ page }) => {
  const stack = await startStack(page, { env: { LC_ALL: "ru_RU.UTF-8" } });
  await page.goto(`${stack.baseURL}/`);
  // The browser says en-US; the machine RubyMUD runs on says Russian.
  const dialog = wizard(page, "Добро пожаловать в RubyMUD");
  await expect(dialog).toBeVisible();
  await expect(dialog.getByRole("button", { name: "Русский" })).toHaveAttribute("aria-pressed", "true");
  await dialog.getByRole("radio", { name: /Пустой профиль/ }).check();
  await dialog.getByRole("button", { name: "Готово" }).click();

  await expect(page.locator(".first-run-wizard")).toHaveCount(0);
  await expect(page.locator("html")).toHaveAttribute("lang", "ru");
  expect(language(stack)).toBe("auto");

  // Settings → App shows System, resolved to Russian, as the choice.
  await page.goto(`${stack.baseURL}/settings#app`);
  const select = page.locator('select:has(option[value="auto"])');
  await expect(select).toHaveValue("auto");
  await expect(select.locator("option")).toHaveText(["Как в системе (Русский)", "English", "Русский"]);
});

test("empty profile: no session, map empty state, Settings reachable", async ({ page }) => {
  const stack = await startStack(page);
  await page.goto(`${stack.baseURL}/`);
  const dialog = wizard(page);
  await expect(dialog).toBeVisible();
  await dialog.getByRole("radio", { name: /Empty profile/ }).check();
  await dialog.getByRole("button", { name: "Finish" }).click();

  await expect(page.locator(".first-run-wizard")).toHaveCount(0);
  await expect(page.locator("#connection-status")).toBeVisible();
  await expect(page.locator(".map-pane__empty")).toBeVisible();
  await expect(page.locator("#btn-open-settings")).toBeVisible();
  await expect(page.locator(".first-connect-hint")).toHaveCount(0);
  await expect(page.locator(".first-run-hint")).toHaveCount(0);
  expect(stack.query("SELECT id FROM sessions")).toEqual([]);
  expect(marker(stack)).toBe("empty");
  // Finished in the system language (English here): it follows the system.
  expect(language(stack)).toBe("auto");

  await expectNoWizardAfterReload(page);
});
