// Scripting as a player uses it: aliases, triggers, variables, highlights,
// substitutions and gags made by typing hash commands into the game input line
// or by clicking in Settings, then exercised against a loopback test MUD
// (bin/e2e-script-mud). The MUD pushes the lines the test asks for and records
// every command line the client sends, exactly as received; the API and the
// database are used only to assert, never to create what is under test.
import { appendFileSync, existsSync } from "node:fs";
import { join } from "node:path";
import { expect, test, type Locator, type Page } from "@playwright/test";

import { LiveStack } from "./live-stack";

const GREETING = "Welcome to the scripting test hall.";

let stack: LiveStack | undefined;
// Sequence number of the last MUD-received command already asserted.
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

test("hash commands typed into the input line script the game and persist", async ({ page }) => {
  test.setTimeout(150_000);
  const live = await startStack(page);
  await openGame(page);
  await connect(page, 1);

  // #alias with %1/%2, and %0 for all arguments.
  await typeLine(page, "#alias {gt} {get %1 from %2}");
  await typeLine(page, "#alias {yell} {shout %0!}");
  await typeLine(page, "gt coin chest");
  await typeLine(page, "yell the gate is open");
  await expectSent("get coin from chest", "shout the gate is open!");

  // #var and $var in a sent command; several commands split by `;`.
  await typeLine(page, "#var {target} {goblin}");
  await typeLine(page, "kill $target;stand;look");
  await expectSent("kill goblin", "stand", "look");

  // An alias that expands into several statements, another alias and a
  // variable read when the statement runs, not when the alias was made.
  await typeLine(page, "#alias {strike} {wield blade;kill $target;gt coin %1}");
  await typeLine(page, "strike pouch");
  await expectSent("wield blade", "kill goblin", "get coin from pouch");
  await typeLine(page, "#variable {target} {troll}");
  await typeLine(page, "strike sack");
  await expectSent("wield blade", "kill troll", "get coin from sack");

  // #N repeat, speedwalk and #if, all documented as core input syntax.
  await typeLine(page, "#3 bow");
  await typeLine(page, "2n1e");
  await expectSent("bow", "bow", "bow", "n", "n", "e");

  // #action / #act: a pushed MUD line fires the trigger, its command carries
  // the captured value; a trigger can store a capture in a variable and use it.
  await typeLine(page, "#action {/^(\\w+) waves at you\\.$/} {wave %1}");
  await typeLine(page, "#act {/^The chest holds (\\d+) coins\\.$/} {#var {loot} {%1};say found $loot coins}");
  await live.pushLines("Ilsa waves at you.");
  await expectSent("wave Ilsa");
  await live.pushLines("The chest holds 42 coins.");
  await expectSent("say found 42 coins");
  await expect.poll(() => sessionVariable("loot")).toBe("42");
  await typeLine(page, "#if {$loot > 10} {say rich} {say poor}");
  await expectSent("say rich");

  // Near misses must not fire: wrong punctuation, text after the anchor, text
  // before the anchor. A sentinel command proves nothing was sent before it.
  await pushAndShow(page, "Ilsa waves at you!", "Ilsa waves at you. Twice.", "Then Ilsa waves at you.", "The chest holds many coins.");
  await typeLine(page, "sentinel one");
  await expectSent("sentinel one");

  // #highlight (the documented comma color spec), #sub and #gag on incoming text.
  await typeLine(page, "#highlight {bold,256:196} {Alarm bell}");
  await typeLine(page, "#sub {secret door} {hidden hatch}");
  await typeLine(page, "#gag {^A rat squeaks}");
  await pushAndShow(page, "The Alarm bell rings twice.", "You spot a secret door here.", "A rat squeaks nearby.", "The torch flickers.");
  await expectConsoleRenderedRules(page);

  // Reload: the definitions are still there, still fire, and the restored
  // output keeps the highlight, the substitution and the gag.
  await page.reload();
  await expectAttached(page);
  await expectConsoleRenderedRules(page);
  await expectConsoleRulesFire(page, live, "after reload");

  // Server restart: the same, after reconnecting.
  await live.restartMudhost();
  await openGame(page);
  await connect(page, 2);
  await expectConsoleRenderedRules(page);
  await expectConsoleRulesFire(page, live, "after restart");
  await pushAndShow(page, "The Alarm bell rings again.", "Another secret door creaks.", "A rat squeaks again.", "The torch flickers again.");
  await expectHighlighted(outputLine(page, "The Alarm bell rings again."), "Alarm bell");
  await expect(lineWithText(page, "Another hidden hatch creaks.")).toHaveCount(1);
  await expect(lineWithText(page, "A rat squeaks again.")).toHaveCount(0);

  // What the console made shows up in Settings.
  const settings = await openSettings(page);
  await openSection(settings, "Aliases");
  await expectRow(settings, "gt", "get %1 from %2");
  await expectRow(settings, "yell", "shout %0!");
  await expectRow(settings, "strike", "wield blade;kill $target;gt coin %1");
  await openSection(settings, "Triggers");
  await expectRow(settings, "^(\\w+) waves at you\\.$", "wave %1");
  await expectRow(settings, "^The chest holds (\\d+) coins\\.$", "#var {loot} {%1};say found $loot coins");
  await openSection(settings, "Variables");
  await expectRow(settings, "target", "troll");
  await expectRow(settings, "loot", "7");
  await openSection(settings, "Substitutions");
  await expectRow(settings, "secret door", "hidden hatch");
  await expectRow(settings, "^A rat squeaks", "(hidden)");
  await openSection(settings, "Highlights");
  await expect(settings.locator("table.data-table tbody tr").filter({ hasText: "Alarm bell" })).toContainText("256:196");
  await settings.close();

  // #unalias removes the alias: the word now goes to the MUD as typed.
  await typeLine(page, "#unalias {gt}");
  await typeLine(page, "gt coin chest");
  await expectSent("gt coin chest");
  // #unaction removes the trigger: the line no longer fires it.
  await typeLine(page, "#unaction {/^(\\w+) waves at you\\.$/}");
  await pushAndShow(page, "Ilsa waves at you.");
  await typeLine(page, "sentinel two");
  await expectSent("sentinel two");
  expect(live.query(`SELECT name FROM alias_rules WHERE name = 'gt'`)).toEqual([]);
});

test("console patterns follow variables, captures, buttons and un-commands", async ({ page }) => {
  test.setTimeout(120_000);
  const live = await startStack(page);
  await openGame(page);
  await connect(page, 1);

  // Pattern templates keep their $var: the trigger and the highlight follow
  // the variable when it changes (docs/agents/vm.md, Pattern Template Matchers).
  await typeLine(page, "#var {foe} {ogre}");
  await typeLine(page, "#highlight {underline} {$foe}");
  await typeLine(page, "#action {/^$foe blocks the way\\.$/} {kick $foe}");
  await pushAndShow(page, "ogre blocks the way.");
  await expectSent("kick ogre");
  await expectStyled(page, "ogre blocks the way.", "ogre", "text-decoration-line", "underline");
  await typeLine(page, "#var {foe} {troll}");
  await pushAndShow(page, "troll blocks the way.", "ogre blocks the way again.");
  await expectSent("kick troll");
  await expectStyled(page, "troll blocks the way.", "troll", "text-decoration-line", "underline");
  await expect(outputLine(page, "ogre blocks the way again.").locator(".output-text span")).toHaveCount(0);
  expect(live.query(`SELECT pattern FROM highlight_rules`)).toEqual([{ pattern: "$foe" }]);

  // #sub with captures in the replacement.
  await typeLine(page, "#sub {/^(\\w+) arrives from the (\\w+)\\.$/} {%1 comes in from the %2.}");
  await pushAndShow(page, "Bram arrives from the north.");
  await expect(lineWithText(page, "Bram comes in from the north.")).toHaveCount(1);
  await expect(lineWithText(page, "Bram arrives from the north.")).toHaveCount(0);

  // A button trigger sends nothing by itself; clicking its button sends the command.
  await typeLine(page, "#action {/^A coin glints\\.$/} {get coin} {loot} {button}");
  await pushAndShow(page, "A coin glints.");
  await typeLine(page, "sentinel button");
  await expectSent("sentinel button");
  const button = outputLine(page, "A coin glints.").locator(".trigger-button");
  await expect(button).toContainText("get coin");
  await button.click();
  await expectSent("get coin");

  // A Cyrillic alias name and arguments.
  await typeLine(page, "#alias {взять} {get %1 from %2}");
  await typeLine(page, "взять монету сундук");
  await expectSent("get монету from сундук");

  // The un-commands remove what they name, $var templates included.
  await typeLine(page, "#unaction {/^$foe blocks the way\\.$/}");
  await typeLine(page, "#unhighlight {$foe}");
  await typeLine(page, "#unsub {/^(\\w+) arrives from the (\\w+)\\.$/}");
  // $foe is still troll: this exact line fired the trigger and was
  // highlighted above, so only the removals keep it quiet and plain now.
  await expect(outputLine(page, "troll blocks the way.")).toHaveCount(1);
  await pushAndShow(page, "troll blocks the way.", "Bram arrives from the south.");
  await typeLine(page, "sentinel removed");
  await expectSent("sentinel removed");
  await expect(outputLine(page, "troll blocks the way.")).toHaveCount(2);
  await expect(outputLine(page, "troll blocks the way.").last().locator(".output-text span")).toHaveCount(0);
  await expect(lineWithText(page, "Bram arrives from the south.")).toHaveCount(1);
  expect(live.query(`SELECT pattern FROM trigger_rules`)).toEqual([{ pattern: "^A coin glints\\.$" }]);
  expect(live.query(`SELECT pattern FROM highlight_rules`)).toEqual([]);
  expect(live.query(`SELECT pattern FROM substitute_rules`)).toEqual([]);
  await typeLine(page, "#unvar {foe}");
  await expect.poll(() => sessionVariable("foe")).toBeUndefined();
});

test("rules created by clicking in Settings script the game and persist", async ({ page }) => {
  test.setTimeout(150_000);
  const live = await startStack(page);
  await openGame(page);
  await connect(page, 1);
  // The MUD's own red, as this client's theme renders it: a highlight chosen
  // as "red" in Settings must look the same.
  await pushAndShow(page, "\x1b[31mA crimson banner\x1b[0m hangs here.");
  const red = await page.locator(".output-text span").filter({ hasText: /^A crimson banner$/ }).evaluate((el) => getComputedStyle(el).color);

  const settings = await openSettings(page);
  await openSection(settings, "Variables");
  await settings.getByPlaceholder("Key", { exact: true }).fill("stash");
  await settings.getByPlaceholder("Value", { exact: true }).fill("backpack");
  await settings.getByRole("button", { name: "Save", exact: true }).click();
  await expectRow(settings, "stash", "backpack");

  await openSection(settings, "Aliases");
  await settings.getByPlaceholder("Alias Name").fill("fetch");
  await settings.getByPlaceholder("Template", { exact: true }).fill("get %1 from $stash");
  await settings.getByRole("button", { name: "Add", exact: true }).click();
  await expectRow(settings, "fetch", "get %1 from $stash");

  await openSection(settings, "Triggers");
  // A new rule starts as a simple pattern; this one is a regexp, chosen explicitly.
  await expect(settings.locator(".editor-box select.pattern-syntax")).toHaveValue("pattern");
  await settings.locator(".editor-box select.pattern-syntax").selectOption("regex");
  await settings.getByPlaceholder("Pattern ($vars literal)").fill("^(\\w+) bows to you\\.$");
  await settings.getByPlaceholder("Command", { exact: true }).fill("bow %1");
  await settings.getByRole("button", { name: "Add", exact: true }).click();
  await expectRow(settings, "^(\\w+) bows to you\\.$", "bow %1");

  await openSection(settings, "Substitutions");
  await settings.getByPlaceholder("Pattern ($vars literal)").fill("old mill");
  await settings.getByPlaceholder("Replacement (%0, %1, $vars)").fill("crooked mill");
  await settings.getByRole("button", { name: "Add", exact: true }).click();
  await expectRow(settings, "old mill", "crooked mill");
  await settings.getByPlaceholder("Pattern ($vars literal)").fill("^Dust swirls");
  await settings.locator(".editor-box label.checkbox-label").filter({ hasText: "Gag" }).locator("input").check();
  await settings.getByRole("button", { name: "Add", exact: true }).click();
  await expectRow(settings, "^Dust swirls", "(hidden)");

  await openSection(settings, "Highlights");
  await settings.getByPlaceholder("Pattern ($vars literal)").fill("Beacon");
  await settings.locator(".editor-box .color-field").filter({ hasText: "FG" }).locator("select").selectOption("red");
  await settings.locator(".editor-box label.checkbox-label").filter({ hasText: "Bold" }).locator("input").check();
  await settings.getByRole("button", { name: "Add", exact: true }).click();
  await expect(settings.locator("table.data-table tbody tr").filter({ hasText: "Beacon" })).toContainText("red");

  // Back to the game, which stayed open: the rules work without a reload.
  await page.bringToFront();
  await expectSettingsRulesFire(page, live, red, "live");
  // A console alias reads the variable made in Settings.
  await typeLine(page, "#alias {stow} {put %1 in $stash}");
  await typeLine(page, "stow lamp");
  await expectSent("put lamp in backpack");

  // An edit in Settings reaches the running game.
  await settings.bringToFront();
  await openSection(settings, "Variables");
  await settingsRow(settings, "stash").getByRole("button", { name: "Edit" }).click();
  await settings.getByLabel("Variable value").fill("satchel");
  await settings.locator(".inline-edit-actions").getByRole("button", { name: "Save" }).click();
  await expectRow(settings, "stash", "satchel");
  await settings.close();
  await page.bringToFront();
  await typeLine(page, "fetch rope");
  await expectSent("get rope from satchel");

  // Reload and server restart keep the Settings rules.
  await page.reload();
  await expectAttached(page);
  await expectSettingsRenderedRules(page, red);
  await expectSettingsRulesFire(page, live, red, "after reload", "satchel");
  await live.restartMudhost();
  await openGame(page);
  await connect(page, 2);
  await expectSettingsRenderedRules(page, red);
  await expectSettingsRulesFire(page, live, red, "after restart", "satchel");

  // Switching an alias off and deleting a trigger in Settings take effect in
  // the running game: the word goes out as typed, the line fires nothing.
  const again = await openSettings(page);
  await openSection(again, "Aliases");
  await settingsRow(again, "fetch").locator("input[type=checkbox]").uncheck();
  await expect(settingsRow(again, "fetch").locator(".status-dot")).toHaveClass(/off/);
  await openSection(again, "Triggers");
  again.once("dialog", (dialog) => void dialog.accept());
  await settingsRow(again, "^(\\w+) bows to you\\.$").getByRole("button", { name: "Delete" }).click();
  await expect(settingsRow(again, "^(\\w+) bows to you\\.$")).toHaveCount(0);
  await again.close();
  await page.bringToFront();
  await typeLine(page, "fetch rope");
  await expectSent("fetch rope");
  await pushAndShow(page, "Mira bows to you.");
  await typeLine(page, "sentinel off");
  await expectSent("sentinel off");
});

test("simple %N patterns, #group, #math and unknown commands work live", async ({ page }) => {
  test.setTimeout(150_000);
  const live = await startStack(page);
  await openGame(page);
  await connect(page, 1);

  // A %1 trigger typed in the console: no regexp, the capture goes into the
  // command. ^ and $ anchor only because they are written; the dot is a dot.
  await typeLine(page, "#action {^%1 salutes you.$} {salute %1}");
  await live.pushLines("Torvin salutes you.");
  await expectSent("salute Torvin");
  await pushAndShow(page, "Torvin salutes you!", "Torvin salutes you. Twice.");
  await typeLine(page, "sentinel pattern");
  await expectSent("sentinel pattern");
  // Unanchored by default: the text may sit anywhere in the line; %w is one word.
  await typeLine(page, "#act {%w hands you %d coins} {thank %1 for %2}");
  await live.pushLines("Suddenly Bram hands you 12 coins, grinning.");
  await expectSent("thank Bram for 12");
  expect(live.query(`SELECT pattern, pattern_syntax FROM trigger_rules ORDER BY id`)).toEqual([
    { pattern: "^%1 salutes you.$", pattern_syntax: "pattern" },
    { pattern: "%w hands you %d coins", pattern_syntax: "pattern" },
  ]);

  // The same kind of rule made in Settings in pattern mode, with the regexp
  // it compiles to shown before saving.
  const settings = await openSettings(page);
  await openSection(settings, "Triggers");
  await expectRow(settings, "^%1 salutes you.$", "salute %1");
  await expect(settingsRow(settings, "^%1 salutes you.$").locator(".syntax-badge")).toHaveAttribute("data-syntax", "pattern");
  await expect(settings.locator(".editor-box select.pattern-syntax")).toHaveValue("pattern");
  await settings.getByPlaceholder("Pattern ($vars literal)").fill("^%1 curtsies to you.$");
  await expect(settings.locator(".editor-box [data-testid=pattern-preview] code")).toHaveText("^(.*?) curtsies to you\\.$");
  await settings.getByPlaceholder("Command", { exact: true }).fill("curtsy %1");
  await settings.getByRole("button", { name: "Add", exact: true }).click();
  await expectRow(settings, "^%1 curtsies to you.$", "curtsy %1");
  await expect(settingsRow(settings, "^%1 curtsies to you.$").locator(".syntax-badge")).toHaveAttribute("data-syntax", "pattern");
  // Reopened for editing, it is still a simple pattern.
  await settingsRow(settings, "^%1 curtsies to you.$").getByRole("button", { name: "Edit" }).click();
  await expect(settings.locator(".inline-edit-panel select.pattern-syntax")).toHaveValue("pattern");
  await settings.locator(".inline-edit-actions").getByRole("button", { name: "Cancel" }).click();
  await page.bringToFront();
  await live.pushLines("Mira curtsies to you.");
  await expectSent("curtsy Mira");
  await pushAndShow(page, "Mira curtsies to you twice.");
  await typeLine(page, "sentinel settings pattern");
  await expectSent("sentinel settings pattern");

  // #group off silences every rule of the group in the running game, and
  // Settings shows the group switched off; #group on brings it back.
  await typeLine(page, "#action {^The gong sounds.$} {listen} {alarms}");
  await typeLine(page, "#highlight {bold,256:196} {gong} {alarms}");
  await live.pushLines("The gong sounds.");
  await expectSent("listen");
  await typeLine(page, "#group off alarms");
  await expect(lineWithText(page, "#group {alarms} off: 2 rules")).toHaveCount(1);
  await pushAndShow(page, "The gong sounds.");
  await typeLine(page, "sentinel group off");
  await expectSent("sentinel group off");
  await expect(outputLine(page, "The gong sounds.").last().locator(".output-text span")).toHaveCount(0);
  expect(live.query(`SELECT enabled FROM trigger_rules WHERE group_name = 'alarms'`)).toEqual([{ enabled: 0 }]);
  await settings.bringToFront();
  await openSection(settings, "Groups");
  const alarms = settings.locator("table.data-table tbody tr").filter({ has: settings.locator("td.value-cell", { hasText: /^alarms$/ }) });
  await expect(alarms).toContainText("0 on");
  await expect(alarms).toContainText("2 off");
  await page.bringToFront();
  await typeLine(page, "#group on alarms");
  await live.pushLines("The gong sounds.");
  await expectSent("listen");
  await settings.bringToFront();
  await openSection(settings, "Triggers");
  await openSection(settings, "Groups");
  await expect(alarms).toContainText("2 on");
  await settings.close();
  await page.bringToFront();

  // #math: a counter kept by a trigger, used in the command it sends.
  await typeLine(page, "#var {kills} {0}");
  await typeLine(page, "#action {^%1 dies.$} {#math {kills} {$kills + 1};say %1 down, kills $kills}");
  await live.pushLines("A rat dies.");
  await expectSent("say A rat down, kills 1");
  await live.pushLines("A bat dies.");
  await expectSent("say A bat down, kills 2");
  await typeLine(page, "#math {share} {int($kills * 10 / 3)}");
  await typeLine(page, "say share $share");
  await expectSent("say share 6");
  await expect.poll(() => sessionVariable("kills")).toBe("2");

  // An unknown #command is a local error and never reaches the MUD; #send
  // is how a line starting with # is sent.
  await typeLine(page, "#wiat 2");
  await expect(lineWithText(page, "#wiat: unknown command")).toHaveCount(1);
  await typeLine(page, "#alias {slow} {#delya 1;look}");
  await typeLine(page, "slow");
  await expectSent("look");
  await expect(lineWithText(page, "#delya: unknown command")).toHaveCount(1);
  await typeLine(page, "#send {#wiat 2}");
  await expectSent("#wiat 2");
  await typeLine(page, "sentinel unknown");
  await expectSent("sentinel unknown");
});

async function startStack(page: Page): Promise<LiveStack> {
  const live = await LiveStack.start({ scriptMud: true });
  stack = live;
  const consolePath = join(live.artifactsDir, "browser.log");
  // The run directory is gone once the test is cleaned up; late page events
  // have nowhere to go.
  const log = (text: string) => { if (existsSync(live.artifactsDir)) appendFileSync(consolePath, text); };
  page.on("console", (message) => log(`[console:${message.type()}] ${message.text()}\n`));
  page.on("pageerror", (error) => log(`[pageerror] ${error.stack ?? error.message}\n`));
  return live;
}

async function openGame(page: Page): Promise<void> {
  await page.goto(`${stack!.baseURL}/?session_id=${stack!.seed.session_id}`);
}

// Connects through the status pill and waits for the n-th greeting, i.e. the
// n-th connection to the test MUD.
async function connect(page: Page, connection: number): Promise<void> {
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "disconnected");
  await page.locator("#connection-status").click();
  await expectAttached(page);
  await expect(lineWithText(page, GREETING)).toHaveCount(connection);
}

async function expectAttached(page: Page): Promise<void> {
  await expect(page.locator("#connection-status")).toHaveAttribute("data-state", "connected");
  await expect(lineWithText(page, GREETING).first()).toBeVisible();
}

async function typeLine(page: Page, line: string): Promise<void> {
  const input = page.locator("#input");
  await input.click();
  await input.fill(line);
  await input.press("Enter");
  await expect(input).toHaveValue("");
}

// The MUD received exactly these command lines since the last check, in order.
async function expectSent(...lines: string[]): Promise<void> {
  await expect.poll(async () => (await stack!.receivedCommands(cursor)).map((row) => row.line), {
    message: `MUD should receive ${JSON.stringify(lines)}`,
  }).toEqual(lines);
  cursor += lines.length;
}

// Pushes lines followed by a marker line and waits until the marker shows, so
// every pushed line has been processed (triggers, substitutions, gags).
let markers = 0;
async function pushAndShow(page: Page, ...lines: string[]): Promise<void> {
  markers += 1;
  const marker = `Marker stone ${markers} glows.`;
  await stack!.pushLines(...lines, marker);
  await expect(lineWithText(page, marker)).toHaveCount(1);
}

// The output line whose text is exactly `text`.
function outputLine(page: Page, text: string): Locator {
  return page.locator(".pane-output .output-line").filter({ has: page.locator(".output-text", { hasText: new RegExp(`^${escapeRegExp(text)}$`) }) });
}

// Output text containing `text` anywhere.
function lineWithText(page: Page, text: string): Locator {
  return page.locator(".pane-output .output-line .output-text").filter({ hasText: text });
}

function sessionVariable(key: string): string | undefined {
  return stack!.query<{ value: string }>(`SELECT value FROM variables WHERE session_id = ${stack!.seed.session_id} AND key = '${key}'`)[0]?.value;
}

async function expectStyled(page: Page, lineText: string, text: string, property: string, value: string): Promise<void> {
  const span = outputLine(page, lineText).locator(".output-text span").filter({ hasText: new RegExp(`^${text}$`) });
  await expect(span).toHaveCount(1);
  await expect(span).toHaveCSS(property, value);
}

// The span holding exactly `text` is bold and colored, unlike the line's own text.
async function expectHighlighted(line: Locator, text: string, color = "rgb(255, 0, 0)"): Promise<void> {
  const span = line.locator(".output-text span").filter({ hasText: new RegExp(`^${text}$`) });
  await expect(span).toHaveCount(1);
  await expect(span).toHaveCSS("font-weight", "700");
  await expect(span).toHaveCSS("color", color);
  const plain = await line.locator(".output-text").evaluate((el) => getComputedStyle(el).color);
  expect(plain).not.toBe(color);
}

async function expectConsoleRenderedRules(page: Page): Promise<void> {
  await expectHighlighted(outputLine(page, "The Alarm bell rings twice."), "Alarm bell");
  await expect(lineWithText(page, "You spot a hidden hatch here.")).toHaveCount(1);
  await expect(lineWithText(page, "You spot a secret door here.")).toHaveCount(0);
  await expect(lineWithText(page, "The torch flickers.")).toHaveCount(1);
  await expect(lineWithText(page, "A rat squeaks nearby.")).toHaveCount(0);
}

async function expectConsoleRulesFire(page: Page, live: LiveStack, when: string): Promise<void> {
  await typeLine(page, "gt coin chest");
  await typeLine(page, "yell all clear");
  await typeLine(page, "strike purse");
  await expectSent("get coin from chest", "shout all clear!", "wield blade", "kill troll", "get coin from purse");
  await live.pushLines("Oskar waves at you.");
  await expectSent("wave Oskar");
  await live.pushLines("The chest holds 7 coins.");
  await expectSent("say found 7 coins");
  await typeLine(page, `#if {$loot > 10} {say rich} {say poor ${when}}`);
  await expectSent(`say poor ${when}`);
}

// The lines pushed while the rules were first used, as the restored output
// shows them after a reload or a restart.
async function expectSettingsRenderedRules(page: Page, red: string): Promise<void> {
  await expect(lineWithText(page, "Near the crooked mill live.")).toHaveCount(1);
  await expect(lineWithText(page, "Near the old mill live.")).toHaveCount(0);
  await expect(lineWithText(page, "Dust swirls live.")).toHaveCount(0);
  await expectHighlighted(outputLine(page, "The Beacon is lit live."), "Beacon", red);
}

async function expectSettingsRulesFire(page: Page, live: LiveStack, red: string, when: string, stash = "backpack"): Promise<void> {
  await typeLine(page, "fetch rope");
  await expectSent(`get rope from ${stash}`);
  await live.pushLines("Mira bows to you.");
  await expectSent("bow Mira");
  await pushAndShow(page, `Near the old mill ${when}.`, `Dust swirls ${when}.`, `The Beacon is lit ${when}.`);
  await expect(lineWithText(page, `Near the crooked mill ${when}.`)).toHaveCount(1);
  await expect(lineWithText(page, `Near the old mill ${when}.`)).toHaveCount(0);
  await expect(lineWithText(page, `Dust swirls ${when}.`)).toHaveCount(0);
  await expectHighlighted(outputLine(page, `The Beacon is lit ${when}.`), "Beacon", red);
  // Near miss: the bow trigger is anchored at both ends.
  await pushAndShow(page, "Mira bows to you twice.");
  await typeLine(page, `sentinel ${when}`);
  await expectSent(`sentinel ${when}`);
}

// Opens Settings through the client's own button; it opens a named window.
async function openSettings(page: Page): Promise<Page> {
  const [settings] = await Promise.all([
    page.context().waitForEvent("page"),
    page.locator("#btn-open-settings").click(),
  ]);
  await settings.waitForLoadState();
  return settings;
}

async function openSection(settings: Page, label: string): Promise<void> {
  await settings.locator("nav.sidebar").getByRole("button", { name: label, exact: true }).click();
  await expect(settings.locator(".content-header h2")).toHaveText(label);
  if (label !== "Variables") await expect(settings.locator("#profile-selector option:checked")).toHaveText("default");
}

// The Settings table row whose key cell (name, pattern or variable) is `key`.
function settingsRow(settings: Page, key: string): Locator {
  return settings.locator("table.data-table tbody tr").filter({ has: settings.locator(".key-cell", { hasText: new RegExp(`^${escapeRegExp(key)}$`) }) });
}

async function expectRow(settings: Page, key: string, value: string): Promise<void> {
  const row = settingsRow(settings, key);
  await expect(row).toHaveCount(1);
  await expect(row.locator(".value-cell").first()).toHaveText(value);
}

function escapeRegExp(text: string): string {
  return text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}
