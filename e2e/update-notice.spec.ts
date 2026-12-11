import { mkdirSync } from "node:fs";
import { createServer, type IncomingHttpHeaders, type Server } from "node:http";
import { join } from "node:path";
import { expect, test, type BrowserContext, type Page } from "@playwright/test";

import { LiveStack } from "./live-stack";

// "A new version is out" against a loopback fake of the GitHub releases API.
// mudhost reads the feed address from the test-only MUDHOST_TEST_UPDATE_CHECK_URL
// (loopback only); the release page link is answered by a Playwright route, so
// nothing here ever reaches github.com or api.github.com.

type FeedRequest = { method: string; url: string; headers: IncomingHttpHeaders };

class FakeReleaseFeed {
  readonly requests: FeedRequest[] = [];
  latest = "v98.0.0";
  private constructor(private readonly server: Server, readonly url: string) {}

  static async start(): Promise<FakeReleaseFeed> {
    let feed: FakeReleaseFeed | null = null;
    const server = createServer((req, res) => {
      feed!.requests.push({ method: req.method ?? "", url: req.url ?? "", headers: req.headers });
      if (req.method !== "GET" || req.url !== "/repos/Ruslan/rubymud/releases/latest") {
        res.writeHead(404).end();
        return;
      }
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify({
        tag_name: feed!.latest,
        name: `RubyMUD ${feed!.latest}`,
        html_url: releaseURL(feed!.latest),
        draft: false,
        prerelease: false,
      }));
    });
    await new Promise<void>((resolve, reject) => {
      server.once("error", reject);
      server.listen(0, "127.0.0.1", () => resolve());
    });
    const address = server.address();
    if (!address || typeof address === "string") throw new Error("fake release feed has no port");
    feed = new FakeReleaseFeed(server, `http://127.0.0.1:${address.port}`);
    return feed;
  }

  async stop(): Promise<void> {
    this.server.closeAllConnections();
    await new Promise<void>((resolve) => this.server.close(() => resolve()));
  }
}

function releaseURL(tag: string): string {
  return `https://github.com/Ruslan/rubymud/releases/tag/${tag}`;
}

let feed: FakeReleaseFeed;
let stack: LiveStack;
let failed = false;

test.beforeAll(async () => {
  feed = await FakeReleaseFeed.start();
  stack = await LiveStack.start({ mudhostEnv: { MUDHOST_TEST_UPDATE_CHECK_URL: feed.url } });
});
test.afterEach(async ({}, testInfo) => { if (testInfo.status !== testInfo.expectedStatus) failed = true; });
test.afterAll(async () => {
  const target = await stack?.cleanup(failed || process.env.KEEP_E2E_ARTIFACTS === "1");
  if (target) console.log(`E2E artifacts: ${target}`);
  await feed?.stop();
});

// Any navigation to GitHub gets a local stub page instead of the network.
async function stubGitHub(context: BrowserContext): Promise<string[]> {
  const opened: string[] = [];
  await context.route(/^https:\/\/([a-z0-9-]+\.)?github(usercontent)?\.com\//, async (route) => {
    opened.push(route.request().url());
    await route.fulfill({ status: 200, contentType: "text/html", body: "<!doctype html><title>release stub</title><h1>release stub</h1>" });
  });
  return opened;
}

function notice(page: Page) {
  return page.locator(".update-notice");
}

test("shows a newer release, opens it, remembers the dismissal and follows Check now live", async ({ browser }) => {
  const context = await browser.newContext();
  const githubOpened = await stubGitHub(context);
  const game = await context.newPage();
  await game.goto(`${stack.baseURL}/?session_id=${stack.seed.session_id}`);
  await expect(game.locator("#connection-status")).toBeVisible();

  // mudhost defaults to not checking: no notice, and the feed was never asked.
  await expect(notice(game)).toHaveCount(0);
  expect(feed.requests).toEqual([]);

  const settings = await context.newPage();
  await settings.goto(`${stack.baseURL}/settings#app`);
  const toggle = settings.getByLabel("Check for updates");
  await expect(toggle).not.toBeChecked();
  await toggle.check();
  await expect(settings.locator(".update-status")).toContainText("Version 98.0.0 is out");

  // The open game window learns about it without a reload.
  await game.evaluate(() => { (window as Window & { __noReload?: boolean }).__noReload = true; });
  await expect(notice(game)).toBeVisible();
  await expect(notice(game)).toContainText("Version 98.0.0 is out — download");
  expect(await game.evaluate(() => (window as Window & { __noReload?: boolean }).__noReload)).toBe(true);

  // The request identifies only the app version and carries nothing else.
  expect(feed.requests.length).toBe(1);
  const request = feed.requests[0]!;
  expect(request.url).toBe("/repos/Ruslan/rubymud/releases/latest");
  expect(request.headers["user-agent"]).toMatch(/^RubyMUD\/\S+$/);
  expect(request.headers.cookie).toBeUndefined();
  expect(request.headers.authorization).toBeUndefined();

  // The link opens the release page in a new tab.
  const [popup] = await Promise.all([
    context.waitForEvent("page"),
    notice(game).getByRole("link").click(),
  ]);
  await popup.waitForLoadState();
  expect(popup.url()).toBe(releaseURL("v98.0.0"));
  expect(githubOpened).toContain(releaseURL("v98.0.0"));
  await popup.close();

  // A reload still shows it (boot data), × hides it for good.
  await game.reload();
  await expect(notice(game)).toContainText("98.0.0");
  await notice(game).getByRole("button", { name: "Hide this version" }).click();
  await expect(notice(game)).toHaveCount(0);
  await expect.poll(() => stack.query<{ value: string }>(`SELECT value FROM app_settings WHERE key = 'update_check.dismissed'`)[0]?.value)
    .toBe("v98.0.0");
  await game.reload();
  await expect(game.locator("#connection-status")).toBeVisible();
  await expect(notice(game)).toHaveCount(0);

  // A newer release found by Check now reaches the open game window live.
  feed.latest = "v99.0.0";
  await game.evaluate(() => { (window as Window & { __noReload?: boolean }).__noReload = true; });
  await settings.reload();
  await settings.getByRole("button", { name: "Check now" }).click();
  await expect(settings.locator(".update-status")).toContainText("Version 99.0.0 is out");
  await expect(notice(game)).toContainText("Version 99.0.0 is out — download");
  expect(await game.evaluate(() => (window as Window & { __noReload?: boolean }).__noReload)).toBe(true);
  expect(feed.requests.length).toBe(2);

  // Turning the check off hides the notice and makes no further requests.
  await settings.getByLabel("Check for updates").uncheck();
  await expect(notice(game)).toHaveCount(0);
  await expect(settings.getByRole("button", { name: "Check now" })).toBeDisabled();
  expect(feed.requests.length).toBe(2);
  expect(githubOpened.every((url) => url.startsWith("https://github.com/Ruslan/rubymud/releases/"))).toBe(true);

  const shots = process.env.UPDATE_NOTICE_SCREENSHOTS;
  if (shots) await takeScreenshots(game, settings, shots);
  await context.close();
});

// Optional: en/ru pictures of the notice and the Settings → App row.
async function takeScreenshots(game: Page, settings: Page, dir: string): Promise<void> {
  mkdirSync(dir, { recursive: true });
  await settings.getByLabel("Check for updates").check();
  feed.latest = "v99.1.0";
  for (const locale of ["en", "ru"] as const) {
    const saved = await settings.evaluate(async (language) => {
      const token = (window as Window & { API_TOKEN?: string }).API_TOKEN ?? "";
      const res = await fetch("/api/app/settings", {
        method: "PUT",
        headers: { "Content-Type": "application/json", "X-Session-Token": token },
        body: JSON.stringify({ language }),
      });
      return res.ok;
    }, locale);
    expect(saved).toBe(true);
    await settings.reload();
    await settings.locator(".update-check-now").click();
    await expect(settings.locator(".update-status")).toContainText("99.1.0");
    await game.reload();
    await expect(notice(game)).toContainText("99.1.0");
    await game.locator(".bottom-toolbar").screenshot({ path: join(dir, `notice-${locale}.png`) });
    await game.screenshot({ path: join(dir, `game-${locale}.png`) });
    await settings.locator(".update-settings").screenshot({ path: join(dir, `settings-app-${locale}.png`) });
  }
}
