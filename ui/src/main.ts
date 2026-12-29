import "./styles/main.css";
import { AnsiUp } from "ansi_up";

import { applyAnsiTheme } from "./ansi";
import { getAppElements, fetchWithToken } from "./dom";
import {
  applyFontSizeVars,
  defaultFontSize,
  fontSizeStorageKey,
  maxFontSize,
  minFontSize,
  parseStoredFontSize,
} from "./fontSize";
import { commandHistoryStorageKey, InputHistory } from "./history";
import { matchHotkey } from "./hotkeys";
import { safeCatchupCursor } from "./logCatchup";
import { ReverseSearchController } from "./reverseSearchController";
import { createRenderer } from "./render";
import { createSocket, sendSocketCommand } from "./socket";
import type { Hotkey, LogEntry, ServerMessage } from "./types";
import { parseRoomPosition, type RoomPositionMessage } from "./map/wsPosition";
import { parseMapWalk } from "./map/wsWalk";
import { ActiveMapSetRefresh, cowNotificationMapSetID } from "./map/activeMapSetRefresh";
import { applyAppLanguageMessage } from './liveLocale';
import { installDesktopLinkRouting, openAppWindow } from './desktopOpen';
import { settingsURL } from './settingsLink';
import { mountFirstRunHint } from './firstRunHint';
import { markWebKitEngine } from './engine';
import { readBootLocale, supportedLocale } from './i18n';
import { applyUiLocale, bindUiText, connectionStatusLabel, setUiLocale, uiI18n } from './uiI18n';
import { createFirstConnectCoach } from './firstConnectCoach';
import { createVariablesSync } from './variablesSync';
import { mountFirstRunWizard, wizardLocale } from './firstRunWizard';
import { createUpdateNotice, dismissUpdateRequest, parseUpdateRelease } from './updateNotice';

// Label the static chrome in index.html in the boot language before anything
// else renders; app_language_changed relabels it live later.
applyUiLocale(document, setUiLocale(readBootLocale()));

type WakeLockSentinelLike = {
  release(): Promise<void>;
  addEventListener(type: "release", listener: () => void): void;
};

type WakeLockNavigator = Navigator & {
  wakeLock?: {
    request(type: "screen"): Promise<WakeLockSentinelLike>;
  };
};

type LiveLogsResponse = {
  entries?: LogEntry[];
  has_more?: boolean;
};

const wakeLockEnabledStorageKey = "mudhost.wakeLockEnabled";
let currentFontSize = defaultFontSize;
const fontSizeControls = document.createElement("div");
fontSizeControls.className = "font-size-controls";
bindUiText(fontSizeControls, { ariaLabel: "fontSizeControls" });

const fontSizeDecreaseButton = document.createElement("button");
fontSizeDecreaseButton.className = "font-size-btn";
fontSizeDecreaseButton.type = "button";
bindUiText(fontSizeDecreaseButton, { title: "fontSizeDecrease", ariaLabel: "fontSizeDecrease" });
fontSizeDecreaseButton.textContent = "A-";

const fontSizeValue = document.createElement("span");
fontSizeValue.className = "font-size-value";
fontSizeValue.textContent = `${defaultFontSize}px`;

const fontSizeIncreaseButton = document.createElement("button");
fontSizeIncreaseButton.className = "font-size-btn";
fontSizeIncreaseButton.type = "button";
bindUiText(fontSizeIncreaseButton, { title: "fontSizeIncrease", ariaLabel: "fontSizeIncrease" });
fontSizeIncreaseButton.textContent = "A+";

fontSizeControls.appendChild(fontSizeDecreaseButton);
fontSizeControls.appendChild(fontSizeValue);
fontSizeControls.appendChild(fontSizeIncreaseButton);

function isWakeLockEnabled(): boolean {
  return localStorage.getItem(wakeLockEnabledStorageKey) !== "false";
}

function readFontSize(): number {
  return parseStoredFontSize(localStorage.getItem(fontSizeStorageKey));
}

function applyFontSize(value: number) {
  const next = applyFontSizeVars(document.documentElement, value);
  currentFontSize = next;
  localStorage.setItem(fontSizeStorageKey, String(next));
}

function renderFontSizeControls() {
  fontSizeValue.textContent = `${currentFontSize}px`;
  fontSizeDecreaseButton.disabled = currentFontSize <= minFontSize;
  fontSizeIncreaseButton.disabled = currentFontSize >= maxFontSize;
}

async function releaseWakeLock() {
  if (!wakeLock) {
    return;
  }

  const activeWakeLock = wakeLock;
  wakeLock = null;
  try {
    await activeWakeLock.release();
  } catch (err) {
    console.error("Failed to release wake lock:", err);
  }
}

function logBoot(stage: string, extra?: unknown) {
  const time = Math.round(performance.now());
  if (extra === undefined) {
    console.log(`[boot ${time}ms] ${stage}`);
    return;
  }

  console.log(`[boot ${time}ms] ${stage}`, extra);
}

logBoot("module start");
applyFontSize(readFontSize());

const wakeLockNavigator = navigator as WakeLockNavigator;
let wakeLock: WakeLockSentinelLike | null = null;

async function requestWakeLock() {
  if (!isWakeLockEnabled()) {
    await releaseWakeLock();
    return;
  }

  if (
    !wakeLockNavigator.wakeLock ||
    document.visibilityState !== "visible" ||
    wakeLock
  ) {
    return;
  }

  try {
    wakeLock = await wakeLockNavigator.wakeLock.request("screen");
    wakeLock.addEventListener("release", () => {
      wakeLock = null;
    });
    logBoot("wake lock acquired");
  } catch (err) {
    console.error("Failed to acquire wake lock:", err);
  }
}

document.addEventListener("visibilitychange", () => {
  if (document.visibilityState === "visible") {
    void requestWakeLock();
  }
});

window.addEventListener("focus", () => {
  void requestWakeLock();
});

window.addEventListener("storage", (event) => {
  if (event.key === wakeLockEnabledStorageKey) {
    void requestWakeLock();
  }
});

void requestWakeLock();

const elements = getAppElements();
logBoot("dom elements resolved");
renderFontSizeControls();

const params = new URLSearchParams(window.location.search);

type SessionSummary = {
  id: number;
  name: string;
  mud_host: string;
  mud_port: number;
  ansi_theme?: string;
  last_connected_at?: string | null;
};

function sessionTitle(session: SessionSummary): string {
  const name = session.name.trim();
  if (name) return name;
  return `${session.mud_host}:${session.mud_port}`;
}

function applyCurrentSessionSettings(sessions: SessionSummary[]) {
  if (!sessionID) return;
  const current = sessions.find((session) => session.id === sessionID);
  if (!current) return;
  document.title = sessionTitle(current);
  applyAnsiTheme(current.ansi_theme);
}

applyAnsiTheme("classic");

if (!params.get("session_id")) {
  fetchWithToken("/api/sessions")
    .then((res) => res.json())
    .then((sessions: SessionSummary[]) => {
      const firstSessionID = sessions[0]?.id;
      if (!firstSessionID) return;
      params.set("session_id", String(firstSessionID));
      window.location.search = params.toString();
    })
    .catch((err) => console.error("Failed to pick default session:", err));
}

const sessionID = params.get("session_id")
  ? parseInt(params.get("session_id")!, 10)
  : undefined;

function currentHotkeysViewportWidth(): number {
  return Math.round(window.visualViewport?.width || window.innerWidth);
}

const history = new InputHistory();
const reverseSearchController = new ReverseSearchController({
  input: elements.input,
  inputWrap: elements.input.closest(".input-wrap") as HTMLElement | null,
  searcher: history,
});
logBoot("history initialized");

let socket = createSocket(sessionID);
let reconnectTimer: number | null = null;
let reconnectAttempts = 0;
let lastHotkeysViewportWidth = currentHotkeysViewportWidth();
let connectionStatus = "connecting";
// Until this page's session has connected once, the status pill invites the
// player to click it (src/firstConnectCoach.ts).
const firstConnectCoach = createFirstConnectCoach({
  pill: elements.connectionStatus,
  locale: () => uiI18n().locale,
  connect: () => void connectMudSession(),
});
// "Version X is out": first in the status row (src/updateNotice.ts). Not while
// the first-run wizard covers the page; finishing it reloads into the app.
const statusRow = elements.connectionStatus.parentElement!;
const updateNotice = createUpdateNotice({
  container: statusRow,
  before: statusRow.firstChild,
  dismiss: dismissUpdateRequest(fetchWithToken),
  suppressed: () => window.APP_FIRST_RUN_WIZARD === true,
});
updateNotice.set(parseUpdateRelease(window.APP_UPDATE));
let logCatchupInFlight = false;
let logCatchupQueued = false;
let restoreCursor = 0;
let restoreCursorKnown = false;
logBoot("socket created", {
  readyState: socket.readyState,
  url: socket.url,
  sessionID,
});

const ansiUp = new AnsiUp();
ansiUp.use_classes = true;
logBoot("ansi initialized");

const state = {
  activePanel: null as "keyboard" | "variables" | "groups" | null,
  restoreInProgress: false,
};

let configuredHotkeys: Hotkey[] = [];
let lastInputAt: number | null = null;

// Auto-buttons logic (Alt+0..9)
const autoButtons: (() => void)[] = new Array(10);
let autoButtonIndex = 0;

const onButtonRendered = (btn: any, el: HTMLButtonElement) => {
  autoButtonIndex = (autoButtonIndex + 1) % 10;
  const index = autoButtonIndex;

  const hint = document.createElement("span");
  hint.className = "button-hotkey-hint";
  hint.textContent = `Alt+${index}`;
  el.prepend(hint);

  autoButtons[index] = () => {
    if (el.disabled) return;
    el.click();
    el.classList.add("trigger-button_active");
    setTimeout(() => el.classList.remove("trigger-button_active"), 500);
  };
};

function isEditableElement(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  if (target instanceof HTMLInputElement) {
    const type = target.type.toLowerCase();
    return (
      type !== "button" &&
      type !== "checkbox" &&
      type !== "radio" &&
      type !== "range" &&
      type !== "submit"
    );
  }
  return (
    target instanceof HTMLTextAreaElement ||
    target instanceof HTMLSelectElement ||
    target.isContentEditable
  );
}

function isPrintableKey(event: KeyboardEvent): boolean {
  return (
    event.key.length === 1 && !event.ctrlKey && !event.metaKey && !event.altKey
  );
}

function insertInputText(text: string) {
  const { input } = elements;
  const start = input.selectionStart ?? input.value.length;
  const end = input.selectionEnd ?? input.value.length;
  input.value = `${input.value.slice(0, start)}${text}${input.value.slice(end)}`;
  const caret = start + text.length;
  input.setSelectionRange(caret, caret);
}

function focusInputForTyping(event: KeyboardEvent): boolean {
  if (!isPrintableKey(event)) return false;
  if (isEditableElement(event.target)) return false;
  if (document.activeElement === elements.input) return false;

  event.preventDefault();
  elements.input.focus();
  insertInputText(event.key);
  return true;
}

function applyHistoryValue(value: string) {
  elements.input.value = value;
  const length = value.length;
  elements.input.focus();
  elements.input.setSelectionRange(length, length);
}

// Replace the command input with a value and focus it, WITHOUT sending — used by
// the map pane's "click a room → route into the input" feature so the user can
// review/edit/send. Mirrors applyHistoryValue's focus+caret behavior.
function setInputText(value: string) {
  applyHistoryValue(value);
}

function renderHistorySuggestions(query: string, hide = false) {
  const container = elements.historySuggestions;
  container.innerHTML = "";

  if (hide) {
    container.hidden = true;
    return;
  }

  const matches = history.matches(query, 3);
  if (!matches.length) {
    container.hidden = true;
    return;
  }

  matches.forEach((match) => {
    const button = document.createElement("button");
    button.className = "history-suggestion";
    button.type = "button";
    button.textContent = match;
    button.title = match;
    button.addEventListener("click", () => {
      applyHistoryValue(match);
      renderHistorySuggestions(match, true);
    });
    container.appendChild(button);
  });

  container.hidden = false;
}

function syncHistoryFromStorage() {
  if (!history.syncFromStorage()) {
    return;
  }

  reverseSearchController.reset();
  renderHistorySuggestions(elements.input.value);
}

window.addEventListener("storage", (event) => {
  if (event.key === commandHistoryStorageKey) {
    syncHistoryFromStorage();
  }
});

function requestVariables() {
  if (!sessionID) {
    renderer.renderVariables([]);
    return;
  }
  void syncVariables();
}

// /resolved is the canonical source: declared vars + defaults + session
// overrides. Only the latest request's answer is rendered.
const syncVariables = createVariablesSync(
  () => fetchWithToken(`/api/sessions/${sessionID}/variables/resolved`),
  (data) => renderer.renderVariables(data),
);

function requestHotkeys() {
  if (!sessionID) {
    configuredHotkeys = [];
    renderer.renderHotkeys(configuredHotkeys);
    return;
  }
  fetchWithToken(`/api/sessions/${sessionID}/hotkeys`)
    .then((res) => res.json())
    .then((data: Hotkey[]) => {
      configuredHotkeys = data || [];
      renderer.renderHotkeys(configuredHotkeys);
    })
    .catch((err) => console.error("Failed to sync hotkeys:", err));
}

function requestGroups() {
  if (!sessionID) {
    renderer.renderGroups([]);
    return;
  }
  fetchWithToken(`/api/sessions/${sessionID}/groups`)
    .then((res) => res.json())
    .then((data) => renderer.renderGroups(data))
    .catch((err) => console.error("Failed to sync groups:", err));
}

function toggleGroup(groupName: string, enabled: boolean) {
  if (!sessionID) return;
  fetchWithToken(
    `/api/sessions/${sessionID}/groups/${encodeURIComponent(groupName)}/toggle`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ enabled }),
    },
  ).then(() => requestGroups());
}

function nextClientCommandID(): string {
  return `cmd-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
}

function sendCommand(value: string, source = "input"): boolean {
  if (!sessionID) {
    renderer.appendEntry({ text: uiI18n().t("echoNoSession") });
    updateConnectionStatus("no session");
    return false;
  }

  if (socket.readyState !== WebSocket.OPEN) {
    renderer.appendEntry({ text: uiI18n().t("echoDisconnected") });
    updateConnectionStatus("disconnected");
    return false;
  }

  if (connectionStatus !== "connected") {
    renderer.appendEntry({ text: uiI18n().t("echoStatus", { status: connectionStatusLabel(connectionStatus) }) });
    return false;
  }

  lastInputAt = performance.now();
  const clientCommandID = value ? nextClientCommandID() : undefined;
  if (value && clientCommandID) {
    renderer.appendCommandHint(value, clientCommandID);
  }
  sendSocketCommand(socket, value, source, clientCommandID);
  return true;
}

// The session's active map set, seeded from REST and updated on settings change.
// Map panes read this via getActiveMapSetID to fetch the right zones/rooms.
let activeMapSetID: number | null = null;

const renderer = createRenderer({
  elements,
  ansiUp,
  fontSizeControls,
  requestVariables,
  requestGroups,
  toggleGroup,
  sendCommand,
  onButtonRendered,
  state,
  sessionID,
  getActiveMapSetID: () => activeMapSetID,
  setInputText,
});
renderer.loadLayout();

// A fresh desktop database: the first-run wizard covers the (inert) app until
// the player has chosen, then the page reloads into the chosen setup.
if (window.APP_FIRST_RUN_WIZARD) {
  mountFirstRunWizard({
    container: document.body,
    app: document.querySelector<HTMLElement>(".app"),
    // The server's system language ("auto"), else the browser's.
    locale: supportedLocale(window.APP_SYSTEM_LANGUAGE)
      ?? wizardLocale(navigator.languages?.length ? navigator.languages : [navigator.language]),
    systemLocale: supportedLocale(window.APP_SYSTEM_LANGUAGE) ?? undefined,
    submit: (choice) => fetchWithToken("/api/first-run", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(choice),
    }),
    loadFormats: async () => {
      const res = await fetchWithToken("/api/mapper-profiles");
      if (!res.ok) throw new Error(res.statusText);
      const formats = (await res.json()) as { ref: string; title: string; builtin: boolean; hosts?: string[] | null }[];
      return formats.filter((format) => format.builtin);
    },
    // The page behind follows the wizard's language, map panes included.
    onLocaleChange: (locale) => {
      applyAppLanguageMessage({ type: "app_language_changed", app_language: locale } as ServerMessage, renderer);
    },
    onDone: () => window.location.replace("/"),
  });
}

// Fetch the active map set so any mounted `~map` pane can load its data, then
// tell map panes to (re)load.
const activeMapSetRefresh = new ActiveMapSetRefresh(
  async () => {
    if (!sessionID) throw new Error("no session");
    const res = await fetchWithToken(
      `/api/sessions/${sessionID}/active-map-set`,
    );
    if (!res.ok) throw new Error("active map set request failed");
    const data: { active_map_set_id: number | null } = await res.json();
    return data.active_map_set_id ?? null;
  },
  () => activeMapSetID,
  (next) => { activeMapSetID = next; },
  (preserveView) => renderer.reloadMapPanes({ preserveView }),
);

function refreshActiveMapSet(forceReload = false, preserveForMapSetID?: number): Promise<void> {
  return activeMapSetRefresh.refresh(forceReload, preserveForMapSetID);
}
void refreshActiveMapSet();
logBoot("renderer initialized");

function latestEntryID(entries: LogEntry[], fallback: number): number {
  return entries.reduce(
    (latest, entry) => (entry.id && entry.id > latest ? entry.id : latest),
    fallback,
  );
}

async function requestLogCatchup() {
  if (!sessionID || state.restoreInProgress) return;

  if (logCatchupInFlight) {
    logCatchupQueued = true;
    return;
  }

  const usingRestoreCursor = restoreCursorKnown;
  const cursor = safeCatchupCursor(
    renderer.latestEntryID(),
    restoreCursor,
    restoreCursorKnown,
  );
  if (cursor === null) return;
  let afterID = cursor;

  logCatchupInFlight = true;
  if (usingRestoreCursor) {
    restoreCursorKnown = false;
  }
  try {
    for (let page = 0; page < 20; page += 1) {
      const res = await fetchWithToken(
        `/api/sessions/${sessionID}/logs/live?after_id=${afterID}&limit=1000`,
      );
      if (!res.ok) {
        throw new Error((await res.text()) || res.statusText);
      }
      const data: LiveLogsResponse = await res.json();
      const entries = data.entries || [];
      if (entries.length === 0) {
        break;
      }
      renderer.appendEntries(entries);
      const nextAfterID = latestEntryID(entries, afterID);
      if (nextAfterID <= afterID) {
        break;
      }
      afterID = nextAfterID;
      if (!data.has_more) {
        break;
      }
    }
  } catch (err) {
    if (usingRestoreCursor) {
      restoreCursorKnown = true;
    }
    console.error("Failed to catch up logs:", err);
  } finally {
    logCatchupInFlight = false;
    if (logCatchupQueued) {
      logCatchupQueued = false;
      void requestLogCatchup();
    }
  }
}

fetchWithToken("/api/sessions")
  .then((res) => res.json())
  .then((sessions: SessionSummary[]) => {
    applyCurrentSessionSettings(sessions);
    firstConnectCoach.setSession(sessions.find((session) => session.id === sessionID));
    renderer.refreshAnsiTheme();
  })
  .catch((err) => console.error("Failed to load sessions for settings:", err));

function clearReconnectTimer() {
  if (reconnectTimer === null) {
    return;
  }

  window.clearTimeout(reconnectTimer);
  reconnectTimer = null;
}

function updateConnectionStatus(status: string) {
  connectionStatus = status;
  renderer.updateConnectionStatus(status);
  firstConnectCoach.setStatus(status);
}

async function connectMudSession() {
  if (!sessionID) {
    updateConnectionStatus("no session");
    return;
  }

  clearReconnectTimer();
  updateConnectionStatus("connecting");
  try {
    const res = await fetchWithToken(`/api/sessions/${sessionID}/connect`, {
      method: "POST",
    });
    if (!res.ok) {
      throw new Error((await res.text()) || res.statusText);
    }
    if (socket.readyState === WebSocket.OPEN) {
      socket.send(JSON.stringify({ method: "attach", sess_id: sessionID }));
    } else {
      connectSocket();
    }
  } catch (err) {
    console.error("Failed to connect session:", err);
    updateConnectionStatus("disconnected");
    renderer.appendEntry({
      text: uiI18n().t("echoConnectFailed", { error: err instanceof Error ? err.message : String(err) }),
    });
  }
}

function scheduleReconnect() {
  if (reconnectTimer !== null) {
    return;
  }

  const delay = Math.min(1000 * 2 ** reconnectAttempts, 10000);
  reconnectAttempts += 1;
  reconnectTimer = window.setTimeout(() => {
    reconnectTimer = null;
    connectSocket();
  }, delay);
}

function attachSocketHandlers(target: WebSocket) {
  target.onopen = () => {
    if (socket !== target) {
      return;
    }

    clearReconnectTimer();
    reconnectAttempts = 0;
    logBoot("socket open");
    // A reconnect may have missed any number of moves — the last room we saw is
    // no longer trustworthy until the server pushes a fresh `room`.
    renderer.clearLiveRoom();
    elements.input.focus();
  };

  target.onmessage = (event) => {
    if (socket !== target) {
      return;
    }

    logBoot("socket message received", { length: event.data.length });
    const message: ServerMessage = JSON.parse(event.data);
    logBoot("socket message parsed", { type: message.type });

    if (applyAppLanguageMessage(message, renderer)) {
      firstConnectCoach.refresh();
      updateNotice.refresh();
    }

    if (message.type === "update_notice") {
      updateNotice.set(parseUpdateRelease(message.update));
    }

    if (message.type === "status") {
      updateConnectionStatus(message.status || "connected");
      if (message.status === "disconnected" || message.status === "no session") {
        // The permission belongs to the closed connection (the server drops it).
        renderer.handleDeathTrapAllow(false);
        renderer.handleMapWalk({
          active: false,
          current: 0,
          total: 0,
          state: "stopped",
          reason: "session disconnected",
        });
      }
    }

    if (message.type === "restore_begin") {
	  renderer.resetMapRecordingRevision();
      logBoot("restore begin", {
        history: message.history?.length || 0,
        hotkeys: message.hotkeys?.length || 0,
        variables: message.variables?.length || 0,
        buffers: Object.keys(message.buffers || {}).join(", ") || "none",
        restoreCursor: message.restore_cursor || 0,
      });
      restoreCursor = message.restore_cursor || 0;
      restoreCursorKnown = Object.prototype.hasOwnProperty.call(
        message,
        "restore_cursor",
      );
      state.restoreInProgress = true;
      renderer.clearOutput();
      renderer.setAvailableBuffers(Object.keys(message.buffers || {}));
      history.merge(message.history || []);
      configuredHotkeys = message.hotkeys || [];
      renderer.renderHotkeys(configuredHotkeys);
      if (message.timers) {
        renderer.renderTimers(message.timers);
      }
      requestVariables();
      for (const entries of Object.values(message.buffers || {})) {
        renderer.appendEntries(entries);
      }
    }

    if (message.type === "tick" && message.timers) {
      renderer.renderTimers(message.timers);
    }

    if (message.type === "restore_chunk") {
      logBoot("restore chunk (legacy)", {
        entries: message.entries?.length || 0,
      });
      renderer.appendEntries(message.entries || []);
    }

    if (message.type === "restore_end") {
      logBoot("restore end");
      state.restoreInProgress = false;
      renderer.scrollOutputToBottom();
      void requestLogCatchup();
    }

    if (message.type === "output" || message.type === "variables") {
      if (lastInputAt !== null) {
        const delta = Math.round(performance.now() - lastInputAt);
        console.log(`[ping] ${delta}ms`);
        lastInputAt = null;
      }
    }

    if (message.type === "output") {
      logBoot("output message", { entries: message.entries?.length || 0 });
      renderer.appendEntries(message.entries || []);
    }

    if (message.type === "variables") {
      logBoot("variables message -> fetch resolved");
      requestVariables();
    }

    if (
      message.type === "settings.changed" &&
      (message.settings?.domain === "variables" ||
        message.settings?.domain === "profiles")
    ) {
      logBoot("settings changed -> request variables");
      requestVariables();
    }

    if (
      message.type === "settings.changed" &&
      (message.settings?.domain === "hotkeys" ||
        message.settings?.domain === "profiles")
    ) {
      logBoot("settings changed -> request hotkeys");
      requestHotkeys();
    }

    if (
      message.type === "command_hint" &&
      message.entry_id &&
      message.command
    ) {
      logBoot("command hint received", {
        id: message.entry_id,
        buffer: message.buffer,
        cmd: message.command,
      });
      renderer.addCommandHint(
        message.entry_id,
        message.buffer || "main",
        message.command,
      );
    }

    if (message.type === "command_trace" && message.client_command_id) {
      logBoot("command trace received", {
        id: message.client_command_id,
        commands: message.commands,
      });
      renderer.resolveCommandTrace(
        message.client_command_id,
        message.commands || [],
      );
    }

    // Mapper: live tracker position → map panes update the "you are here"
    // marker, confidence badge, and (if following) re-center.
    // Lua script panels (prototype): the latest frame for every `~panels` pane.
    if (message.type === "script_panels") {
      renderer.handleScriptPanels((message as unknown as { panels?: unknown }).panels as never ?? null);
    }

    if (message.type === "room_position") {
      renderer.handleRoomPosition(
        parseRoomPosition(message as unknown as RoomPositionMessage),
      );
    }

    // Mapper: the live room block (name/desc/exits, no coords). The map pane
    // needs it to label a candidate cell and to enable «Записать комнату» — the
    // autorecord writes exactly this text into the map.
    if (message.type === "room") {
      renderer.handleRoomEvent({
        hint: message.room_hint ?? "",
        desc: message.room_desc ?? "",
        exits: message.room_exits ?? "",
        brief: message.room_brief === true,
        noColumn: message.room_no_column === true,
      });
    }

    if (message.type === "room_scan") {
      renderer.handleRoomScan({
        mapSetID: message.map_set_id ?? 0,
        recordingRevision: message.room_scan_recording_revision ?? 0,
        zone: message.zone ?? "",
        x: message.room_x ?? 0,
        y: message.room_y ?? 0,
        l: message.room_l ?? 0,
        hints: message.room_scan ?? [],
      });
    }

    if (message.type === "map_recording_state" && message.map_recording) {
      renderer.handleMapRecording(message.map_recording);
    }

    // Mapper: the room format this session ended up parsing with. Delivered both
    // on restore (connect AND page reload) and whenever the format is changed
    // live, so the ONE place a broken profile surfaces to the user is here.
    //
    // Only a failure is worth a line in the output: `error` is non-empty exactly
    // when the stored format could not be loaded and the session silently fell
    // back to the builtin — which otherwise looks identical to working normally
    // while every room name comes out wrong.
    if (message.type === "mapper_profile") {
      // The door-opening command a route sends for an unannotated door belongs to
      // the room format — i.e. to the MUD on the other end — so the map pane takes
      // it from here rather than holding a literal of its own. An absent field means
      // "this format does not describe doors", and the editor says so.
      renderer.handleDoorOpenTemplate(message.mapper_door_open ?? "");
      renderer.handleMapperFormat(message.mapper_format ?? "");
      if (message.mapper_profile_error) {
        renderer.appendEntry({
          text: `\u001b[31m[mapper] ${message.mapper_profile_error}\u001b[0m`,
        });
      }
    }

    if (message.type === "map_dt_allow") {
      renderer.handleDeathTrapAllow(message.map_dt_allow === true, message.map_dt_allow_seq, message.map_dt_allow_left_ms, message.map_dt_allow_epoch);
    }
    if (message.type === "annotations_changed" && message.map_set_id != null) {
      renderer.handleAnnotationsChanged(message.map_set_id, message.zone ?? "", {
        x: message.room_x ?? 0, y: message.room_y ?? 0, l: message.room_l ?? 0,
      });
    }

    if (message.type === "map_walk") {
      renderer.handleMapWalk(parseMapWalk(message));
    }

    // Active corpus changes can invalidate every cached zone. An editor write
    // only refreshes the open zone in place, without following the player.
    if (message.type === "map_sets_changed") {
      // A non-zero map_set_id is emitted by Session.WriteTopology's COW fork.
      // It changes the active corpus but not the operator's view intent.
      void refreshActiveMapSet(true, cowNotificationMapSetID(message.map_set_id));
    }
    if (message.type === "rooms_changed") {
      renderer.refreshMapPanes();
    }
    if (message.type === "room_knowledge_changed" && message.map_set_id != null && message.zone != null) {
      renderer.handleRoomKnowledgeChanged(
        message.map_set_id,
        message.zone,
        message.room_x ?? 0,
        message.room_y ?? 0,
        message.room_l ?? 0,
      );
    }
    if (message.type === "map_knowledge_changed" && message.map_set_id != null) {
      renderer.handleMapKnowledgeChanged(message.map_set_id);
    }
    // A different map set means the cached live room may describe a room that
    // does not belong to the new corpus. (rooms_changed does NOT clear it — the
    // player is still standing in the same room after a topology write.)
    if (message.type === "map_sets_changed") {
      renderer.clearLiveRoom();
    }
  };

  target.onerror = (event) => {
    if (socket !== target) {
      return;
    }

    logBoot("socket error", event);
  };

  target.onclose = () => {
    if (socket !== target) {
      return;
    }

    logBoot("socket close", {
      readyState: target.readyState,
      reconnectAttempts,
    });
    updateConnectionStatus("disconnected");
    if (reconnectAttempts === 0) {
      renderer.appendEntry({ text: uiI18n().t("echoDisconnected") });
    }
    scheduleReconnect();
  };
}

function connectSocket() {
  if (
    socket.readyState === WebSocket.OPEN ||
    socket.readyState === WebSocket.CONNECTING
  ) {
    return;
  }

  updateConnectionStatus("connecting");
  socket = createSocket(sessionID);
  logBoot("socket reconnect created", {
    readyState: socket.readyState,
    url: socket.url,
    sessionID,
  });
  attachSocketHandlers(socket);
}
attachSocketHandlers(socket);

function rerenderHotkeysForViewportWidth() {
  const nextWidth = currentHotkeysViewportWidth();
  if (nextWidth === lastHotkeysViewportWidth) {
    return;
  }
  lastHotkeysViewportWidth = nextWidth;
  renderer.renderHotkeys(configuredHotkeys);
}

window.addEventListener("resize", rerenderHotkeysForViewportWidth);
window.visualViewport?.addEventListener(
  "resize",
  rerenderHotkeysForViewportWidth,
);

window.addEventListener("keydown", (event) => {
  if (reverseSearchController.handleGlobalKeydown(event)) {
    return;
  }

  const match = matchHotkey(event, configuredHotkeys);
  if (match) {
    logBoot("hotkey matched", {
      shortcut: match.shortcut,
      command: match.command,
    });
    event.preventDefault();
    sendCommand(match.command, "key");
    return;
  }

  // Scrollback shortcuts run after hotkey matching so a profile binding wins.
  if (renderer.handleScrollbackKey(event)) {
    event.preventDefault();
    return;
  }

  if (focusInputForTyping(event)) {
    return;
  }

  // Handle Alt+0..9 for auto-buttons.
  // Use event.code (layout-independent) because on macOS event.key for Alt+digit
  // produces special characters (¡, ™, …) instead of the digit character.
  if (event.altKey && event.code >= "Digit0" && event.code <= "Digit9") {
    const index = parseInt(event.code.slice(5), 10); // 'Digit3' → 3
    if (autoButtons[index]) {
      event.preventDefault();
      autoButtons[index]!();
      return;
    }
  }
});

elements.keyboardToggle.addEventListener("click", () =>
  renderer.setActivePanel("keyboard"),
);
elements.variablesToggle.addEventListener("click", () =>
  renderer.setActivePanel("variables"),
);
elements.groupsToggle.addEventListener("click", () =>
  renderer.setActivePanel("groups"),
);
elements.settingsToggle.addEventListener("click", () =>
  openAppWindow(settingsURL(sessionID), "settings"),
);
markWebKitEngine(document.documentElement, navigator.userAgent);

// Game-text links are target=_blank anchors; the desktop app's window
// ignores those, so they go to the system browser there.
installDesktopLinkRouting(document);

// The desktop app's first-run preset leaves a key hint for new players.
{
  const boot = window as Window & { APP_FIRST_RUN_HINT?: string; APP_FIRST_RUN_KEY_MAP?: string };
  const inputBar = document.querySelector<HTMLElement>(".input-bar");
  if (inputBar?.parentElement) {
    mountFirstRunHint({
      container: inputBar.parentElement,
      before: inputBar,
      text: boot.APP_FIRST_RUN_HINT,
      keyMapURL: boot.APP_FIRST_RUN_KEY_MAP,
      locale: uiI18n().locale,
      openHotkeySettings: () => openAppWindow(settingsURL(sessionID, "hotkeys"), "settings"),
    });
  }
}
elements.historyUp.addEventListener("click", () => {
  reverseSearchController.reset();
  applyHistoryValue(history.up(elements.input.value));
  renderHistorySuggestions(elements.input.value, true);
});
elements.historyDown.addEventListener("click", () => {
  reverseSearchController.reset();
  applyHistoryValue(history.down(elements.input.value));
  renderHistorySuggestions(elements.input.value, true);
});
fontSizeDecreaseButton.addEventListener("click", () => {
  applyFontSize(currentFontSize - 1);
  renderFontSizeControls();
});
fontSizeIncreaseButton.addEventListener("click", () => {
  applyFontSize(currentFontSize + 1);
  renderFontSizeControls();
});
elements.connectionStatus.addEventListener("click", () => {
  if (connectionStatus !== "disconnected") {
    return;
  }

  void connectMudSession();
});

elements.panesContainer.addEventListener("click", (event) => {
  const selection = window.getSelection();
  if (selection && selection.toString()) {
    return;
  }

  if (
    (event.target as HTMLElement | null)?.closest(
      "button, input, select, textarea",
    )
  ) {
    return;
  }

  elements.input.focus();
});
logBoot("event listeners attached");

window.addEventListener("focus", () => {
  logBoot("window focus -> request variables");
  syncHistoryFromStorage();
  requestVariables();
  void requestLogCatchup();
  elements.input.focus();
});
document.addEventListener("visibilitychange", () => {
  logBoot("visibility change", { hidden: document.hidden });
  if (!document.hidden) {
    syncHistoryFromStorage();
    requestVariables();
    void requestLogCatchup();
  }
});
elements.input.addEventListener("keydown", (event) => {
  if (reverseSearchController.handleInputKeydown(event)) {
    renderHistorySuggestions(elements.input.value, true);
    return;
  }

  // A bound key is the window handler's alone: Numpad8 with NumLock off
  // arrives as ArrowUp and must not also walk the history.
  if (matchHotkey(event, configuredHotkeys)) return;

  if (event.key === "ArrowUp") {
    event.preventDefault();
    elements.input.value = history.up(elements.input.value);
    const length = elements.input.value.length;
    elements.input.setSelectionRange(length, length);
    renderHistorySuggestions(elements.input.value, true);
    return;
  }

  if (event.key === "ArrowDown") {
    event.preventDefault();
    elements.input.value = history.down(elements.input.value);
    const length = elements.input.value.length;
    elements.input.setSelectionRange(length, length);
    renderHistorySuggestions(elements.input.value, true);
    return;
  }

  if (event.key !== "Enter") return;

  const value = elements.input.value.trim();
  logBoot("input enter", { value, readyState: socket.readyState });

  if (value) {
    history.push(value);
  }

  if (sendCommand(value, "input")) {
    history.resetNavigation();
    reverseSearchController.reset();
    elements.input.value = "";
    renderHistorySuggestions("", true);
  }
});

elements.input.addEventListener("input", () => {
  history.resetNavigation();
  reverseSearchController.reset();
  renderHistorySuggestions(elements.input.value);
});

elements.input.addEventListener("focus", () => {
  renderHistorySuggestions(elements.input.value);
});

elements.input.addEventListener("blur", () => {
  window.setTimeout(() => renderHistorySuggestions("", true), 120);
});

logBoot("main ready");
