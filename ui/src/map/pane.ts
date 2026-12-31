import { fetchWithToken } from "../dom";
import { openAppWindow } from "../desktopOpen";
import { settingsURL } from "../settingsLink";
import { supportedLocale } from '../i18n';
import { createMapperI18n, type MapperI18n, type MapperMessageKey } from './i18n';
import {
  canRoute,
  cellPatchPayload,
  clampMenuPosition,
  formatExitDiff,
  ghostCandidate,
  hasExitDiff,
  isCurrentCell,
  newExitAddLabel,
  newExitCandidate,
  newExitHintText,
  nextStatusState,
  recordAction,
  recordButtonState,
  recordPreview,
  statusAutoHideDelay,
  statusHeaderText,
} from "./cellMenu";
import {
  attrsSummary,
  buildEdgeModel,
  canClear,
  dirName,
  markFor,
  provenanceLabel,
  renderDefaultOpen,
  seamAttrs,
  verticalMarks,
  type Cell,
  type EdgeMark,
  type EdgeModel,
  type EdgeSide,
  type EdgeAttrs,
} from "./edgeEditor";
import {
  findZoneName,
  parseZoneList,
  portalExpectation,
  resolveSeamTarget,
  sameSeamIdentity,
  seamNeedsTargetRepair,
  seamDirection,
  seamsOf,
} from "./geometry";
import { MapRenderer, dtConditionHolds, type DTCondition } from "./renderer";
import { LatestRequest } from "./latestRequest";
import { canonicalExits, sameRoomText } from "./exitsNotation";
import { RoomKnowledgeDialog, type KnowledgeRoom } from "./inhabitants";
import type { CellKnowledge } from "./knowledgeNotes";
import {
  aheadCells,
  cellKey,
  hasNotes,
  parseBookmarks,
  parseWalkAhead,
  parseZoneKnowledge,
  routeCardModel,
  type BookmarkEntry,
  type MapWalkAhead,
  type RouteCardResponse,
  type ZoneKnowledgeEntry,
  WALK_HAZARD_CLEARED_CODE,
} from "./knowledge";
import { BookmarkList } from "./bookmarks";
import { AddRoomDialog, addRoomDoneText } from "./addRoom";
import { ShiftDialog, passageDirections, shiftDoneText, SHIFT_DIRS, type ShiftTarget } from "./stretch";
import { RouteCard, tipKnowledgeRows, walkAheadLines, type RouteTarget } from "./routeCard";
import {
  canonicalZoneName,
  canonicalCoords,
  postZoneMove,
  ZONE_STALE_REVISION_CODE,
  previewSummary,
  type ZoneCoord,
  type ZoneMovePreview,
} from "./zoneCrud";
import type {
  Confidence,
  LiveRoom,
  MapRecordingState,
  MapRoomSearchResult,
  PlayerPosition,
  RoomScan,
  SlimRoom,
  SlimCrossZoneGrid,
  SeamTarget,
} from "./types";

// Confidence glyphs and marker ring colors.
const CONF_GLYPH: Record<Confidence, string> = {
  green: "🟢",
  yellow: "🟡",
  red: "🔴",
};
const CONF_COLOR: Record<Confidence, string> = {
  green: "#54e888",
  yellow: "#f0b64e",
  red: "#ff5d5d",
};
let nextZoneDialogID = 0;

// Reserved system buffer name for the map pane. The server rejects it as a
// trigger TargetBuffer; here it is the content-type trigger.
export const MAP_BUFFER = "~map";

type AttrPatch = {
  weight?: number;
  phrase?: string;
  door?: boolean;
  locked?: boolean;
  open_cmd?: string;
  open_delay_ms?: number;
  no_route?: boolean;
};

type AttrControlBinding = {
  sync(attrs: EdgeAttrs): void;
};

type EdgeSideBlock = {
  element: HTMLElement;
  attrs: AttrControlBinding | null;
};

function applyAttrPatch(attrs: EdgeAttrs, patch: AttrPatch): EdgeAttrs {
  return {
    ...attrs,
    ...(patch.weight !== undefined ? { weight: patch.weight } : {}),
    ...(patch.phrase !== undefined ? { phrase: patch.phrase } : {}),
    ...(patch.door !== undefined ? { door: patch.door } : {}),
    ...(patch.locked !== undefined ? { locked: patch.locked } : {}),
    ...(patch.open_cmd !== undefined ? { openCmd: patch.open_cmd } : {}),
    ...(patch.open_delay_ms !== undefined ? { openDelayMS: patch.open_delay_ms } : {}),
    ...(patch.no_route !== undefined ? { noRoute: patch.no_route } : {}),
  };
}

// NO CONSTANT LIVES HERE. The command that opens an unannotated door is a property
// of the MUD on the other end, carried by the session's ROOM-FORMAT PROFILE
// (mapper.ProfileSpec.DoorOpen) and delivered in the `mapper_profile` message; a
// literal in the client would show "откр две север" to a player on an English Diku.
// The pane holds whatever the server told it, "" until it is told anything — and ""
// is also the honest value for a format that describes no door verb, in which case
// the editor says so instead of promising a command.

// describeAttrPatch renders what a one-field attribute write just did, for the
// status line. It reads the patch rather than the new state so the message names
// the thing the operator actually touched.
function describeAttrPatch(
  patch: AttrPatch,
  dir: string,
  doorOpen: string,
  i18n: MapperI18n,
): string {
  if (patch.phrase !== undefined) {
    return patch.phrase
      ? i18n.t('phraseSet', { phrase: patch.phrase })
      : i18n.t('phraseRemoved');
  }
  if (patch.door !== undefined) {
    return patch.door
      ? i18n.t('doorSet')
      : i18n.t('doorRemoved');
  }
  if (patch.locked !== undefined) {
    return patch.locked
      ? i18n.t('lockedSet')
      : i18n.t('lockedRemoved');
  }
  if (patch.open_cmd !== undefined) {
    if (patch.open_cmd) return i18n.t('openSet', { command: patch.open_cmd });
    return doorOpen
      ? i18n.t('openReset', { command: renderDefaultOpen(doorOpen, dir) })
      : i18n.t('openResetEmpty');
  }
  if (patch.open_delay_ms !== undefined) {
    return patch.open_delay_ms > 0
      ? i18n.t('openDelaySet', { milliseconds: patch.open_delay_ms })
      : i18n.t('openDelayRemoved');
  }
  if (patch.no_route !== undefined) {
    return patch.no_route
      ? i18n.t('noRouteSet')
      : i18n.t('noRouteRemoved');
  }
  return i18n.t('attrSaved');
}

interface MapPaneConfig {
  sessionID: number | undefined;
  getActiveMapSetID: () => number | null;
  // Populate (replace + focus, do NOT send) the main command input — the cell
  // menu's "Вставить путь в чат" action. Optional so the map module stays
  // decoupled from the input DOM.
  setInputText?: (text: string) => void;
  locale?: unknown;
}

// Endpoint response for POST /api/sessions/{id}/map-path.
interface MapPathResponse {
  reachable: boolean;
  directions?: string[];
  summary?: string;
  reason?: string;
  dt?: boolean;
  seams?: number;
  doors?: number;
  total_weight?: number;
  // How many hops cross a door the operator marked LOCKED by default. The route
  // still plans through them (the player may hold the key), so this is a warning.
  locked?: number;
  phrases?: number;
  delayed_openings?: number;
  open_delay_ms?: number;
  // The target is unreachable ONLY because of hand-drawn "не водить сюда" marks.
  vetoed_only?: boolean;
  // The target is unreachable ONLY through a death trap; the reason says so in
  // full ("no route: ..."), so it is shown as it is.
  trap_only?: boolean;
  // Conditional death traps the route goes through, safe while their
  // condition holds (the walk checks each before stepping in).
  conditional_traps?: Array<{ zone: string; x: number; y: number; l: number; var: string; value: string }>;
  here?: boolean;
}

export interface MapWalkState {
  active: boolean;
  epoch?: number;
  job_id?: number;
  current: number;
  total: number;
  reason?: string;
  reason_code?: string;
  state: string;
  can_resume?: boolean;
  revision?: number;
  // The conditions of the conditional death traps a starting walk goes
  // through ("fly = 1").
  conditions?: string[];
  // The walk pauses before a hazard cell; `ahead` is the cell it paused
  // before (REST `ahead`, WebSocket `walk_ahead`).
  stop_before_hazard?: boolean;
  ahead?: MapWalkAhead;
}

// One death-trap entry of /api/map-sets/{id}/death-traps: dt is the mark; a
// condition makes the trap safe while a session variable equals a value (an
// entry with dt=false only gives a native is_dt room its condition).
export type DeathTrapEntry = ZoneCoord & { dt: boolean; condition?: DTCondition };

// "fly = 1".
export function dtConditionText(cond: DTCondition): string {
  return `${cond.var} = ${cond.value}`;
}

// A REST walk state (start, resume, cancel) with its `ahead` cell checked.
export function normalizeWalkState(raw: unknown): MapWalkState {
  const state = { ...(raw as MapWalkState) };
  const ahead = parseWalkAhead((raw as { ahead?: unknown } | null)?.ahead);
  if (ahead) state.ahead = ahead;
  else delete state.ahead;
  return state;
}

// Message for a failed (non-2xx) response. Recording refusals for a bad body,
// bad session or disconnected session are plain text; a JSON body's reason is
// used when present.
async function failedResponseMessage(res: Response): Promise<string> {
  const text = (await res.text()).trim();
  try {
    const data: unknown = JSON.parse(text);
    if (data && typeof data === "object" && typeof (data as { reason?: unknown }).reason === "string") {
      const reason = (data as { reason: string }).reason;
      if (reason) return reason;
    }
  } catch { /* plain-text refusal */ }
  return text || `HTTP ${res.status}`;
}

// A grid neighbour (N/S/E/W/U/D, same zone) of the player's valid position:
// the cells a single step could enter, where marking an unknown cell matters.
// dtAllowNewer orders map_dt_allow changes: by the session epoch first (a newer
// session — after a reconnect or a restart — wins whatever its sequence), then
// by the per-session sequence.
export function dtAllowNewer(next: { seq?: number; epoch?: number }, last: { seq?: number; epoch?: number }): boolean {
  const nextEpoch = next.epoch ?? 0;
  const lastEpoch = last.epoch ?? 0;
  if (nextEpoch !== lastEpoch) return nextEpoch > lastEpoch;
  return (next.seq ?? 0) > (last.seq ?? 0);
}

export function isNeighbourOfPlayer(
  pos: PlayerPosition | null,
  cell: { z: string; x: number; y: number; l: number },
): boolean {
  if (!pos?.valid || pos.zone !== cell.z) return false;
  return Math.abs(pos.x - cell.x) + Math.abs(pos.y - cell.y) + Math.abs(pos.l - cell.l) === 1;
}

// Server reason code of a walk that reached its target. walk_reason itself is
// localized, so completion must be recognised by code.
const WALK_COMPLETED_CODE = "mapper.walk.completed";

// MapPaneController owns one map pane: its canvas renderer plus the surrounding
// controls (zone selector, floor stack, follow toggle, confidence badge). It
// fetches slim rooms lazily per zone from the REST feed and follows live
// `room_position` broadcasts. Clicking a room cell opens a context menu (route
// here / anchor here / update cell from live state); the top bar no longer
// carries an "I'm here" button — that action moved into the menu.
export class MapPaneController {
  readonly root: HTMLElement;
  private renderer: MapRenderer;
  private zoneSelect: HTMLSelectElement;
  private floorStack: HTMLElement;
  private confidenceBadge: HTMLElement;
  private recordButton: HTMLButtonElement;
  private walkProgress: HTMLElement;
  private walkResumeButton: HTMLButtonElement;
  private walkStopButton: HTMLButtonElement;
  private searchInput: HTMLInputElement;
  private searchButton: HTMLButtonElement;
  private managerButton: HTMLButtonElement;
  private searchPopover: HTMLElement | null = null;
  private managerPopover: HTMLElement | null = null;
  private searchOpener: HTMLElement | null = null;
  private managerOpener: HTMLElement | null = null;
  private searchResults: HTMLElement | null = null;
  private searchTimer: ReturnType<typeof window.setTimeout> | null = null;
  private searchRequest: AbortController | null = null;
  private searchGeneration = 0;
  private popoverListeners = new AbortController();
  private tip: HTMLElement;
  private followToggle: HTMLInputElement;
  private statusLine: HTMLElement;
  // "New exit opened: north" — one node, shown only while the player's mapped
  // cell prints an exit it does not store (see refreshNewExit).
  private newExitHint: HTMLElement;
  private emptyState: HTMLElement;
  private emptyStateText: HTMLElement;
  private emptyStateButton: HTMLButtonElement;
  // The active map set has no rooms yet (a new empty set): anchor the player
  // on the first cell of a named zone so Record room can write it.
  private startState: HTMLElement;
  private startStateText: HTMLElement;
  private startZoneInput: HTMLInputElement;
  private startButton: HTMLButtonElement;
  // Lost on a map set that has zones (a portal into an unmapped area): start a
  // new zone with the live room. See refreshLostPanel.
  private lostState: HTMLFormElement;
  private bottomDock: HTMLElement;
  // A zone the followed player entered before the pane's zone list knew it
  // (a zone just created by «New zone here» or kxwt): shown once a zone list
  // refresh brings it. See applyPosition and loadMapSet.
  private pendingFollowZone: string | null = null;
  // The far-empty-cell menu only the lost offers open; closed when they lapse.
  private lostCellMenu: HTMLElement | null = null;
  // The status the pane set when it started a walk, and what of it outlives
  // the walk (the conditional death traps it went through): when the walk
  // ends, the progress goes and only that note stays.
  private walkStatus = "";
  private walkStatusNote = "";
  // The walk this pane started (its target's name and job): the status line
  // follows that walk's map_walk messages until it ends.
  private walkStatusRoom = "";
  private walkStatusJob = 0;
  private lostStateText: HTMLElement;
  private lostZoneInput: HTMLInputElement;
  private lostButton: HTMLButtonElement;
  private newExitText: HTMLElement;
  private newExitIcon: HTMLElement;
  private statusText: HTMLElement;
  private statusTimer: ReturnType<typeof window.setTimeout> | null = null;
  // The open cell context menu element (null when closed). Only one at a time.
  private cellMenu: HTMLElement | null = null;
  private cellMenuAnchor: { clientX: number; clientY: number } | null = null;
  // Attribute menus bind to a room/edge in the cached map. A refresh may replace
  // that map underneath them, so close the popup rather than leave an editor for
  // a disappeared transition on screen.
  private cellMenuValid: (() => boolean) | null = null;
  private portalWriteGeneration = 0;

  private mapSetID: number | null = null;
  private zoneNames: string[] = [];
  private zoneCache = new Map<string, SlimRoom[]>();
  private currentZone = "";
  private lastPosition: PlayerPosition | null = null;
  private roomScan: RoomScan | null = null;
  // The live room block (the `room` WS message) — what «Записать комнату» writes.
  private liveRoom: LiveRoom | null = null;
  // When a sticky status message was set (0 = none). See setStatus.
  private stickyStatusAt = 0;
  // The session's room-format door-opening template, from the server (see above).
  private doorOpen = "";
  private mapperFormat = "";
  private walk: MapWalkState = {
    active: false,
    current: 0,
    total: 0,
    state: "stopped",
  };
  // A REST start response can arrive after the WebSocket completion for the
  // same job. Keep its terminal generation so that older active snapshots never
  // resurrect a finished route.
  private walkTerminalJobID = 0;
  private walkSeenJobID = 0;
  private walkEpoch = 0;
  private disposed = false;
  private loadGeneration = 0;
  // Only the latest loadMapSet may fill the zone list. Kept apart from
  // loadGeneration, which every zone show (a followed position included) bumps:
  // a position landing while the list is in flight must not throw the list away.
  private mapSetLoadGeneration = 0;
  // The map set whose zone list zoneNames holds; null while it is not loaded.
  // An empty zoneNames means "an empty set" only when this matches mapSetID.
  private zoneListSetID: number | null = null;
  private positionRequest: AbortController | null = null;
  private positionEpoch = 0;
  private attrWriteGeneration = new Map<string, number>();
  private attrWriteTail = new Map<string, Promise<void>>();
  private selectionToggle: HTMLButtonElement;
  private recordingToggle: HTMLButtonElement;
  // «Разрешить шаг в ловушку»: the session's one-step permission (server state,
  // map_dt_allow). Shows the armed state; pressing it again withdraws it.
  private dtAllowButton: HTMLButtonElement;
  private dtAllowArmed = false;
  // The last applied permission change (server sequence), the armed deadline
  // and the once-a-second countdown while armed.
  private dtAllowSeq = 0;
  private dtAllowEpoch = 0;
  private dtAllowDeadline = 0;
  private dtAllowTicker: number | null = null;
  // Only the latest death-trap marks request may land.
  private readonly deathTrapRequest = new LatestRequest();
  // Death-trap annotations per zone of the current set (logical coordinates,
  // with or without a room), from /api/map-sets/{id}/death-traps.
  private deathTrapCache = new Map<string, DeathTrapEntry[]>();
  // The session's variables (session values only, as the server judges a
  // trap's safety condition), from the main page's variables refresh.
  private trapVariables: ReadonlyMap<string, string> = new Map();
  private recordingState: MapRecordingState = { mode: "off", pending: 0, revision: 0 };
  private reconciliationDialog: HTMLDialogElement | null = null;
  private addRoomDialog: AddRoomDialog | null = null;
  private shiftDialog: ShiftDialog | null = null;
  private reconciliationOpener: HTMLElement | null = null;
  private reconciliationGeneration = 0;
  private reconciliationZoneRequest: AbortController | null = null;
  private reconciliationDialogRevision = -1;
  private reconciliationDialogConflictID = 0;
  private selectionCount: HTMLElement;
  private moveZoneButton: HTMLButtonElement;
  private shiftButton: HTMLButtonElement;
  private renameZoneButton: HTMLButtonElement;
  private selectedCoords: ZoneCoord[] = [];
  private zoneDialog: HTMLElement | null = null;
  private zoneDialogOpener: HTMLElement | null = null;
  private zoneRequest: AbortController | null = null;
  private zoneRequestGeneration = 0;
  private zoneListRequest: AbortController | null = null;
  private zoneListGeneration = 0;
  private zoneOperationBusy = false;
  private keyboardListeners = new AbortController();
  private knowledgeDialog: RoomKnowledgeDialog;
  // Room knowledge per zone of the current set (hazard, strategy, note and
  // battle-log flags, bookmark), from /api/map-sets/{id}/knowledge: the map's
  // markers, the hover tip and the cell menu's bookmark star.
  private knowledgeCache = new Map<string, ZoneKnowledgeEntry[]>();
  private zoneKnowledge = new Map<string, ZoneKnowledgeEntry>();
  private readonly knowledgeRequest = new LatestRequest();
  private stage: HTMLElement;
  private bookmarksButton: HTMLButtonElement;
  private bookmarksPopover: HTMLElement | null = null;
  private bookmarkList: BookmarkList | null = null;
  private bookmarksListeners = new AbortController();
  private routeCard: RouteCard | null = null;
  // The room at the route card's target cell when it opened (null: none or its
  // zone not loaded): a refresh that finds another room there (a shift moved
  // it) closes the card instead of routing to whatever stands there now.
  // The room the route card opened on (its id), to tell when it left the cell.
  private routeCardRoom: { id: number } | null = null;
  private readonly routeCardRequest = new LatestRequest();
  private routeCardPositionKey = "";
  private walkAheadBox: HTMLElement;
  private walkAheadText: HTMLElement;
  private walkAheadResume: HTMLButtonElement;
  private walkAheadStop: HTMLButtonElement;
  private walkAheadAnnounce: HTMLElement;
  private routeCardOpener: HTMLElement | null = null;
  private annotationsPending: {
    mapSetID: number; all: boolean; zones: Set<string>;
    cells: Map<string, { zone: string; x: number; y: number; l: number }>; since: number;
  } | null = null;
  private annotationsTimer: number | null = null;
  // The pause last announced (job, step, cells, cleared): one announcement per pause.
  private walkAheadAnnounced = "";
  private i18n: MapperI18n;

  constructor(private config: MapPaneConfig) {
    this.i18n = createMapperI18n(config.locale);
    this.root = document.createElement("div");
    this.root.className = "map-pane";
    this.knowledgeDialog = new RoomKnowledgeDialog(this.root, this.i18n.locale, {
      sessionID: config.sessionID,
      onSaved: (room, data) => this.applyCellKnowledge(room.mapSetID, room.zone, data),
    });

    // --- control bar -------------------------------------------------------
    const bar = document.createElement("div");
    bar.className = "map-pane__bar";

    this.zoneSelect = document.createElement("select");
    this.zoneSelect.className = "map-pane__zone";
    this.zoneSelect.title = this.i18n.t('zone');
    this.zoneSelect.addEventListener("change", () => {
      // The user picked a zone to look at: a zone the player entered earlier
      // no longer takes the view when the list learns it.
      this.pendingFollowZone = null;
      void this.showZone(this.zoneSelect.value, { resetView: true }, this.nextLoadGeneration());
    });
    bar.appendChild(this.zoneSelect);

    this.searchButton = this.iconButton("🔍", this.i18n.t('findRoom'));
    this.searchButton.addEventListener("click", () => this.toggleSearchPopover());
    bar.appendChild(this.searchButton);

    this.searchInput = document.createElement("input");
    this.searchInput.type = "search";
    this.searchInput.className = "map-pane__search";
    this.searchInput.placeholder = this.i18n.t('findRoom');
    this.searchInput.addEventListener("input", () => void this.onSearch());

    this.bookmarksButton = this.iconButton("★", this.i18n.t('bookmarks'));
    this.bookmarksButton.classList.add("map-pane__bookmarks");
    this.bookmarksButton.addEventListener("click", () => this.toggleBookmarksPopover());
    bar.appendChild(this.bookmarksButton);

    this.managerButton = this.iconButton("⌗", this.i18n.t('zoneManager'));
    this.managerButton.addEventListener("click", () => this.toggleManagerPopover());
    bar.appendChild(this.managerButton);

    this.recordingToggle = this.iconButton(this.i18n.t('recordingIdle'), this.i18n.t('recordingDiagnostic'));
    this.recordingToggle.classList.add("map-pane__recording-toggle");
    this.recordingToggle.setAttribute("aria-pressed", "false");
    this.recordingToggle.addEventListener("click", () => void this.toggleMapRecording());
    bar.appendChild(this.recordingToggle);

    this.dtAllowButton = document.createElement("button");
    this.dtAllowButton.type = "button";
    this.dtAllowButton.className = "map-pane__dt-allow";
    this.dtAllowButton.addEventListener("click", () => void this.toggleDeathTrapAllow());
    bar.appendChild(this.dtAllowButton);
    this.renderDeathTrapAllow();

    this.selectionToggle = document.createElement("button");
    this.selectionToggle.type = "button";
    this.selectionToggle.className = "map-pane__tool";
    this.selectionToggle.textContent = "⌗";
    this.selectionToggle.title = this.i18n.t('selectRooms');
    this.selectionToggle.setAttribute("aria-label", this.i18n.t('selectRooms'));
    this.selectionToggle.setAttribute("aria-pressed", "false");
    this.selectionToggle.addEventListener("click", () => this.toggleSelectionMode());
    this.selectionToggle.hidden = true;
    bar.appendChild(this.selectionToggle);

    this.selectionCount = document.createElement("span");
    this.selectionCount.className = "map-pane__selection-count";
    this.selectionCount.setAttribute("aria-live", "polite");
    this.selectionCount.hidden = true;
    this.managerButton.appendChild(this.selectionCount);

    this.moveZoneButton = document.createElement("button");
    this.moveZoneButton.type = "button";
    this.moveZoneButton.className = "map-pane__zone-command";
    this.moveZoneButton.textContent = this.i18n.t('moveToZone');
    this.moveZoneButton.title = this.i18n.t('moveSelectedTitle');
    this.moveZoneButton.disabled = true;
    this.moveZoneButton.addEventListener("click", () => this.openZoneDialog("move"));
    this.moveZoneButton.hidden = true;
    bar.appendChild(this.moveZoneButton);

    this.shiftButton = document.createElement("button");
    this.shiftButton.type = "button";
    this.shiftButton.className = "map-pane__zone-command map-pane__shift-command";
    this.shiftButton.textContent = this.i18n.t('shiftSelected');
    this.shiftButton.title = this.i18n.t('shiftSelectedTitle');
    this.shiftButton.disabled = true;
    this.shiftButton.addEventListener("click", () => this.openShiftSelection());
    this.shiftButton.hidden = true;
    bar.appendChild(this.shiftButton);

    this.renameZoneButton = document.createElement("button");
    this.renameZoneButton.type = "button";
    this.renameZoneButton.className = "map-pane__zone-command";
    this.renameZoneButton.textContent = this.i18n.t('renameZone');
    this.renameZoneButton.title = this.i18n.t('renameZoneTitle');
    this.renameZoneButton.disabled = true;
    this.renameZoneButton.addEventListener("click", () => this.openZoneDialog("rename"));
    this.renameZoneButton.hidden = true;
    bar.appendChild(this.renameZoneButton);

    const followLabel = document.createElement("label");
    followLabel.className = "map-pane__follow";
    followLabel.title = this.i18n.t('followTitle');
    this.followToggle = document.createElement("input");
    this.followToggle.type = "checkbox";
    this.followToggle.setAttribute("aria-label", this.i18n.t('followTitle'));
    this.followToggle.checked = true;
    followLabel.classList.add("on");
    this.followToggle.addEventListener("change", () => {
      followLabel.classList.toggle("on", this.followToggle.checked);
      if (!this.followToggle.checked) this.pendingFollowZone = null;
      if (this.followToggle.checked && this.lastPosition?.valid) {
        void this.applyPosition(this.lastPosition, true);
      }
    });
    followLabel.appendChild(this.followToggle);
    const followText = document.createElement("span");
    followText.textContent = this.i18n.t('follow');
    followLabel.appendChild(followText);
    bar.appendChild(followLabel);

    this.confidenceBadge = document.createElement("span");
    this.confidenceBadge.className = "map-pane__confidence";
    this.confidenceBadge.title = this.i18n.t('trackerConfidence');
    this.confidenceBadge.textContent = "⚪";
    bar.appendChild(this.confidenceBadge);

    // «Записать комнату» next to the confidence badge — the second entry point to
    // the SAME write the cell menu offers, for the case the menu is bad at: a new
    // location, where every room is a fresh record and hunting for the right cell
    // to right-click every time is the whole friction. It never grows its own
    // write logic; it re-uses recordRoom() with the tracker's own coord.
    this.recordButton = document.createElement("button");
    this.recordButton.type = "button";
    this.recordButton.className = "map-pane__record";
    this.recordButton.addEventListener("click", () => void this.onRecordClick());
    bar.appendChild(this.recordButton);
    this.updateRecordButton();

    this.walkProgress = document.createElement("span");
    this.walkProgress.className = "map-pane__walk-progress";
    this.walkProgress.hidden = true;
    bar.appendChild(this.walkProgress);

    this.walkResumeButton = document.createElement("button");
    this.walkResumeButton.type = "button";
    this.walkResumeButton.className = "map-pane__walk-resume";
    this.walkResumeButton.textContent = this.i18n.t('continue');
    this.walkResumeButton.setAttribute("aria-label", this.i18n.t('continueWalk'));
    this.walkResumeButton.title = this.i18n.t('continueWalk');
    this.walkResumeButton.hidden = true;
    this.walkResumeButton.addEventListener("click", () => void this.resumeMapWalk());
    bar.appendChild(this.walkResumeButton);

    this.walkStopButton = document.createElement("button");
    this.walkStopButton.type = "button";
    this.walkStopButton.className = "map-pane__walk-stop";
    this.walkStopButton.textContent = this.i18n.t('stop');
    this.walkStopButton.setAttribute("aria-label", this.i18n.t('stopWalk'));
    this.walkStopButton.title = this.i18n.t('stopWalk');
    this.walkStopButton.hidden = true;
    this.walkStopButton.addEventListener("click", () => void this.cancelMapWalk());
    bar.appendChild(this.walkStopButton);

    this.root.appendChild(bar);

    // --- canvas + overlays -------------------------------------------------
    const stage = document.createElement("div");
    stage.className = "map-pane__stage";
    this.stage = stage;
    const canvas = document.createElement("canvas");
    canvas.className = "map-pane__canvas";
    stage.appendChild(canvas);

    this.floorStack = document.createElement("div");
    this.floorStack.className = "map-pane__floors";
    stage.appendChild(this.floorStack);

    this.tip = document.createElement("div");
    this.tip.className = "map-pane__tip";
    this.tip.style.opacity = "0";
    stage.appendChild(this.tip);

    this.statusLine = document.createElement("div");
    this.statusLine.className = "map-pane__status";
    this.statusText = document.createElement("span");
    this.statusText.className = "map-pane__status-text";
    this.statusLine.appendChild(this.statusText);
    const closeStatus = document.createElement("button");
    closeStatus.type = "button";
    closeStatus.className = "map-pane__status-close";
    closeStatus.textContent = "×";
    closeStatus.setAttribute("aria-label", this.i18n.t('dismiss'));
    closeStatus.title = this.i18n.t('dismiss');
    closeStatus.addEventListener("click", () => this.dismissStatus());
    this.statusLine.appendChild(closeStatus);
    this.statusLine.style.display = "none";
    // The status line and the lost-position banner share one bottom dock, so
    // they stack instead of overlapping: the banner's zone field and button
    // stay clickable whatever status is shown.
    this.bottomDock = document.createElement("div");
    this.bottomDock.className = "map-pane__dock";
    // A walk paused before a hazard: what is ahead and how to go on.
    this.walkAheadBox = document.createElement("div");
    this.walkAheadBox.className = "map-pane__walk-ahead";
    // Not a live region itself: it re-renders on every map_walk message.
    // The announcer below speaks once per pause.
    this.walkAheadBox.setAttribute("role", "group");
    this.walkAheadBox.hidden = true;
    this.walkAheadAnnounce = document.createElement("div");
    this.walkAheadAnnounce.className = "map-pane__walk-ahead-announce";
    this.walkAheadAnnounce.setAttribute("aria-live", "assertive");
    this.walkAheadText = document.createElement("div");
    this.walkAheadText.className = "map-pane__walk-ahead-text";
    const aheadActions = document.createElement("div");
    aheadActions.className = "map-pane__walk-ahead-actions";
    this.walkAheadResume = document.createElement("button");
    this.walkAheadResume.type = "button";
    this.walkAheadResume.className = "map-pane__walk-ahead-resume";
    this.walkAheadResume.textContent = this.i18n.t('continue');
    this.walkAheadResume.addEventListener("click", () => void this.resumeMapWalk());
    this.walkAheadStop = document.createElement("button");
    this.walkAheadStop.type = "button";
    this.walkAheadStop.className = "map-pane__walk-ahead-stop";
    this.walkAheadStop.textContent = this.i18n.t('stop');
    this.walkAheadStop.addEventListener("click", () => void this.cancelMapWalk());
    aheadActions.append(this.walkAheadResume, this.walkAheadStop);
    this.walkAheadBox.append(this.walkAheadText, aheadActions);
    this.bottomDock.appendChild(this.walkAheadBox);
    stage.appendChild(this.walkAheadAnnounce);
    this.bottomDock.appendChild(this.statusLine);
    stage.appendChild(this.bottomDock);

    this.newExitHint = document.createElement("div");
    this.newExitHint.className = "map-pane__new-exit";
    this.newExitHint.setAttribute("role", "status");
    this.newExitHint.setAttribute("aria-live", "polite");
    this.newExitHint.hidden = true;
    // The box ignores pointer input (pans and clicks reach the map); only the
    // small icon takes hover, for the explanation.
    this.newExitIcon = document.createElement("span");
    this.newExitIcon.className = "map-pane__new-exit-icon";
    this.newExitIcon.textContent = "ⓘ";
    this.newExitIcon.setAttribute("aria-hidden", "true");
    this.newExitText = document.createElement("span");
    this.newExitText.className = "map-pane__new-exit-text";
    this.newExitHint.append(this.newExitText, this.newExitIcon);
    stage.appendChild(this.newExitHint);

    // No map set imported at all: say how to get maps, with a way straight
    // to Settings → Map Sets (a desktop window in the desktop app).
    this.emptyState = document.createElement("div");
    this.emptyState.className = "map-pane__empty";
    this.emptyState.hidden = true;
    this.emptyStateText = document.createElement("p");
    this.emptyStateButton = document.createElement("button");
    this.emptyStateButton.type = "button";
    this.emptyStateButton.className = "map-pane__empty-open";
    this.emptyStateButton.addEventListener("click", () => openAppWindow(settingsURL(this.config.sessionID, "map_sets"), "settings"));
    this.emptyState.append(this.emptyStateText, this.emptyStateButton);
    this.startState = document.createElement("form");
    // Its own class, not map-pane__empty: that one is the "no maps at all"
    // notice, and tests (and users' styles) address it alone.
    this.startState.className = "map-pane__start";
    this.startState.hidden = true;
    this.startStateText = document.createElement("p");
    this.startZoneInput = document.createElement("input");
    this.startZoneInput.type = "text";
    this.startZoneInput.maxLength = 256;
    this.startZoneInput.className = "map-pane__start-zone";
    this.startButton = document.createElement("button");
    this.startButton.type = "submit";
    this.startButton.className = "map-pane__start-button";
    this.startState.addEventListener("submit", (event) => {
      event.preventDefault();
      void this.startMappingHere();
    });
    this.startState.append(this.startStateText, this.startZoneInput, this.startButton);
    this.lostState = document.createElement("form");
    this.lostState.className = "map-pane__lost";
    this.lostState.hidden = true;
    this.lostStateText = document.createElement("p");
    this.lostZoneInput = document.createElement("input");
    this.lostZoneInput.type = "text";
    this.lostZoneInput.maxLength = 256;
    this.lostZoneInput.className = "map-pane__lost-zone";
    this.lostButton = document.createElement("button");
    this.lostButton.type = "submit";
    this.lostButton.className = "map-pane__lost-button";
    this.lostState.addEventListener("submit", (event) => {
      event.preventDefault();
      void this.newZoneHere();
    });
    this.lostState.append(this.lostStateText, this.lostZoneInput, this.lostButton);
    this.localizeEmptyState();
    stage.appendChild(this.emptyState);
    stage.appendChild(this.startState);
    this.bottomDock.appendChild(this.lostState);

    this.root.appendChild(stage);

    this.renderer = new MapRenderer(canvas);
    // Every room, including one with seam metadata, opens the same cell menu.
    // Cross-zone jumps are direct actions in the room menu.
    this.renderer.onRoomClick = (room, clientX, clientY) =>
      this.openCellMenu(
        { z: room.z, x: room.x, y: room.y, l: room.l },
        room,
        clientX,
        clientY,
      );
    // The candidate (ghost) cell has no SlimRoom behind it — the menu opens with
    // room=null and offers the "draw a new room here" record action.
    this.renderer.onGhostClick = (ghost, clientX, clientY) =>
      this.openCellMenu(
        { z: this.currentZone, x: ghost.x, y: ghost.y, l: ghost.l },
        null,
        clientX,
        clientY,
      );
    // An empty cell gets a menu only where marking it makes sense: next to the
    // player (the unknown neighbour a step would enter), where a death-trap
    // mark already is (to take it back), or anywhere while the position is lost
    // with a live room to place (its menu offers «Record the live room here»,
    // as the lost banner says). Elsewhere a click on empty map does nothing.
    this.renderer.onEmptyCellClick = (cell, clientX, clientY) => {
      const target = { z: this.currentZone, x: cell.x, y: cell.y, l: cell.l };
      if (this.renderer.isDeathTrapMarked(cell) || this.zoneKnowledge.has(cellKey(cell)) || isNeighbourOfPlayer(this.lastPosition, target)) {
        this.openCellMenu(target, null, clientX, clientY, { empty: true });
      } else if (this.currentZone && this.lostOffersShown()) {
        // Only the lost offer brings this cell a menu: nothing else is
        // offered on it (no death-trap mark far from the player).
        this.openCellMenu(target, null, clientX, clientY, { empty: true, lostOnly: true });
      }
    };
    // Click on the boundary BETWEEN two cells opens the edge editor — a separate
    // surface from the cell menu, because an edge is two directed facts and a cell
    // menu can only speak about one cell.
    this.renderer.onEdgeClick = (room, dir, clientX, clientY) =>
      this.openEdgeMenu(
        { z: this.currentZone, x: room.x, y: room.y, l: room.l },
        dir,
        clientX,
        clientY,
      );
    this.renderer.onRoomHover = (room, cx, cy) => this.showTip(room, cx, cy);
    this.renderer.onKnowledgeCellHover = (cell, cx, cy) => this.showCellTip(cell, cx, cy);
    this.renderer.onSelectionChange = (coords) => this.setSelection(coords);
    this.renderer.onLevelChange = () => {
      this.closeZoneDialog();
      this.closeMapEditDialogs();
      this.closeSearchPopover(false);
      this.closeManagerPopover(false);
      this.clearZoneSelection();
    };
    window.addEventListener("keydown", (event) => {
      if (event.key === "Escape" && this.searchPopover) {
        event.preventDefault(); this.closeSearchPopover(); return;
      }
      if (event.key === "Escape" && this.managerPopover) {
        event.preventDefault(); this.closeManagerPopover(); return;
      }
      if (event.key === "Escape" && this.bookmarksPopover) {
        event.preventDefault(); this.closeBookmarksPopover(); return;
      }
      if (event.key !== "Escape" || this.zoneDialog || !this.renderer.isSelectionMode()) return;
      event.preventDefault();
      if (this.selectedCoords.length > 0) this.clearZoneSelection();
      else this.exitSelectionMode();
    }, { signal: this.keyboardListeners.signal });

    void this.loadMapSet({}, this.nextLoadGeneration());
  }

  // Called when the pane is (re)mounted into the DOM so the canvas can size.
  onMounted(): void {
    // Defer to next frame so clientWidth/Height are valid.
    requestAnimationFrame(() => {
      if (this.disposed) return;
      this.renderer.resize();
    });
  }

  // Locale changes normally arrive with a page reload, but keeping the controller
  // switchable makes an eventual live settings broadcast safe: static controls are
  // refreshed and coordinate-bound overlays are closed before they can mix locales.
  setLocale(locale: unknown): void {
    const accepted = supportedLocale(locale);
    if (!accepted) return;
    const next = createMapperI18n(accepted);
    if (next.locale === this.i18n.locale) return;
    this.positionEpoch++;
    this.positionRequest?.abort();
    this.positionRequest = null;
    const opener = this.searchPopover ? this.searchOpener
      : this.managerPopover ? this.managerOpener
        : this.zoneDialog ? this.zoneDialogOpener
          : this.reconciliationDialog ? this.reconciliationOpener : null;
    this.i18n = next;
    this.knowledgeDialog.setLocale(accepted);
    this.closeCellMenu();
    this.closeSearchPopover(false);
    this.closeManagerPopover(false);
    this.closeBookmarksPopover(false);
    this.closeRouteCard(false);
    this.closeZoneDialog(false);
    this.closeReconciliationDialog(false);
    this.closeMapEditDialogs();
    this.dismissStatus();
    // position_reason is localized server copy, but the current wire/UI model has
    // no reason_code/args with which to rebuild it. Drop only the cached display
    // reason; the next room_position event restores a reason in the new locale.
    // Replacing the snapshot avoids mutating an object owned by the caller.
    if (this.lastPosition?.reason) this.lastPosition = { ...this.lastPosition, reason: undefined };
    this.localizeEmptyState();
    this.zoneSelect.title = next.t('zone');
    this.searchButton.title = next.t('findRoom');
    this.searchButton.setAttribute('aria-label', next.t('findRoom'));
    this.searchInput.placeholder = next.t('findRoom');
    this.managerButton.title = next.t('zoneManager');
    this.managerButton.setAttribute('aria-label', next.t('zoneManager'));
    this.bookmarksButton.title = next.t('bookmarks');
    this.bookmarksButton.setAttribute('aria-label', next.t('bookmarks'));
    this.walkAheadResume.textContent = next.t('continue');
    this.walkAheadStop.textContent = next.t('stop');
    this.selectionToggle.title = next.t('selectRooms');
    this.selectionToggle.setAttribute('aria-label', next.t('selectRooms'));
    this.moveZoneButton.textContent = next.t('moveToZone');
    this.moveZoneButton.title = next.t('moveSelectedTitle');
    this.shiftButton.textContent = next.t('shiftSelected');
    this.shiftButton.title = next.t('shiftSelectedTitle');
    this.renameZoneButton.textContent = next.t('renameZone');
    this.renameZoneButton.title = next.t('renameZoneTitle');
    const follow = this.followToggle.closest('label');
    if (follow) follow.title = next.t('followTitle');
    this.followToggle.setAttribute('aria-label', next.t('followTitle'));
    const followText = follow?.querySelector('span');
    if (followText) followText.textContent = next.t('follow');
    this.confidenceBadge.title = next.t('trackerConfidence');
    this.recordingToggle.setAttribute('aria-label', next.t('recordingDiagnostic'));
    this.renderDeathTrapAllow();
    this.walkResumeButton.textContent = next.t('continue');
    this.walkResumeButton.title = next.t('continueWalk');
    this.walkResumeButton.setAttribute('aria-label', next.t('continueWalk'));
    this.walkStopButton.textContent = next.t('stop');
    this.walkStopButton.title = next.t('stopWalk');
    this.walkStopButton.setAttribute('aria-label', next.t('stopWalk'));
    const dismiss = this.statusLine.querySelector<HTMLButtonElement>('.map-pane__status-close');
    if (dismiss) { dismiss.title = next.t('dismiss'); dismiss.setAttribute('aria-label', next.t('dismiss')); }
    this.setSelection(this.selectedCoords);
    this.updateRecordButton();
    if (this.lastPosition) this.updateConfidence(this.lastPosition);
    this.renderRecordingControl(this.recordingState, false);
    this.renderWalkControl(this.walk, false);
    this.refreshNewExit();
    if (opener?.isConnected) opener.focus();
  }

  dispose(): void {
    this.disposed = true;
    if (this.dtAllowTicker != null) window.clearInterval(this.dtAllowTicker);
    this.dtAllowTicker = null;
    this.loadGeneration++;
    this.positionEpoch++;
    this.positionRequest?.abort();
    this.positionRequest = null;
    this.clearStatusTimer();
    this.closeCellMenu();
    this.closeSearchPopover(false);
    this.closeManagerPopover(false);
    this.closeBookmarksPopover(false);
    this.closeRouteCard(false);
    this.closeZoneDialog(false);
    this.closeReconciliationDialog(false);
    this.closeMapEditDialogs();
    this.knowledgeDialog.dispose();
    if (this.annotationsTimer != null) window.clearTimeout(this.annotationsTimer);
    this.annotationsTimer = null;
    this.annotationsPending = null;
    this.keyboardListeners.abort();
    this.renderer.destroy();
  }

  // Force a canvas repaint (e.g. on theme refresh).
  render(): void {
    this.renderer.render();
  }

  // Reload the active corpus. A COW topology write changes its id but not the
  // administrator's intent to inspect a remote zone, unlike an explicit active
  // map-set selection which keeps the historical reset-to-player behaviour.
  // Resolves true when this load is still the current one once it finishes, and
  // false when a newer load superseded it.
  async reload(opts: { preserveView?: boolean; applyPosition?: boolean } = {}): Promise<boolean> {
    if (opts.preserveView !== true) {
      this.closeZoneDialog();
      this.closeMapEditDialogs();
    }
    const generation = this.nextLoadGeneration();
    const preserveView = opts.preserveView === true;
    const preferredZone = preserveView ? this.currentZone : undefined;
    this.zoneCache.clear();
    this.deathTrapCache.clear();
    this.knowledgeCache.clear();
    await this.loadMapSet({
      preferredZone,
      preserveView: preferredZone !== undefined,
      applyPosition: opts.applyPosition ?? !preserveView,
    }, generation);
    return this.isCurrentLoad(generation, this.mapSetID);
  }

  // Refresh rooms within the active corpus after an editor write. This keeps an
  // administrator's selected zone and camera independent from player follow.
  async refreshRooms(): Promise<void> {
    const settled = await this.reload({ preserveView: true, applyPosition: false });
    // rooms_changed fires on every autorecord commit (with no debounce), so the
    // coordinate-bound Knowledge dialog closes only when a settled refresh shows
    // its room gone; otherwise it defers so an unsaved form or save survives.
    const knowledgeOpen = this.knowledgeDialog.openRoom() !== null;
    this.knowledgeDialog.topologyRefreshed(this.knowledgeRoomPresence, settled);
    if (settled) this.bindKnowledgeRoomID();
    const notes: string[] = [];
    if (settled && knowledgeOpen && this.knowledgeDialog.openRoom() === null) notes.push(this.i18n.t('knowledgeRoomMoved'));
    // The route from here may run differently over the changed rooms (a new
    // exit, a removed room, a door): an open route card asks again — unless its
    // room left the cell (a shift moved it), then the card closes.
    if (settled && this.routeCard) {
      if (this.routeTargetLeft(this.routeCard.target)) {
        this.closeRouteCard(false);
        notes.push(this.i18n.t('routeTargetMoved'));
      } else {
        void this.loadRouteCard(this.routeCard);
      }
    }
    if (notes.length > 0) this.setStatus(notes.join(' '), { autoHide: true });
    // Bookmarks are keyed by cell: an open list reads them again.
    if (settled) void this.bookmarkList?.refresh();
  }

  // Whether the route card's room has positively left its target cell.
  private routeTargetLeft(target: RouteTarget): boolean {
    const before = this.routeCardRoom;
    const rooms = this.zoneCache.get(target.zone);
    if (!before || !rooms) return false;
    const now = rooms.find((r) => r.x === target.x && r.y === target.y && r.l === target.l);
    return !now || now.id !== before.id;
  }

  // Whether the Knowledge dialog's room is on the map, judged from the zone cache
  // at call time. Undefined means unknown: the room's zone is not loaded (a
  // reload in progress or failed), which must never be mistaken for removal.
  private readonly knowledgeRoomPresence = (room: KnowledgeRoom): boolean | undefined => {
    if (room.mapSetID !== this.mapSetID) return false;
    const rooms = this.zoneCache.get(room.zone);
    if (!rooms) return undefined;
    // The room must still be the one at the cell: a shift can put another
    // room there, and the dialog must not quietly edit that one. By id (a
    // rename keeps it); after a fork dropped the id, by name until it is
    // bound again (bindKnowledgeRoomID).
    return rooms.some((r) => r.x === room.x && r.y === room.y && r.l === room.l &&
      (room.roomID !== undefined ? r.id === room.roomID : room.name === "" || r.h === room.name));
  };

  // A Knowledge dialog that follows a fork has no room id there: take it from
  // the cell once the room there is still the one it opened on (by name).
  private bindKnowledgeRoomID(): void {
    const room = this.knowledgeDialog.openRoom();
    if (!room || room.roomID !== undefined || room.mapSetID !== this.mapSetID) return;
    const there = this.zoneCache.get(room.zone)?.find((r) => r.x === room.x && r.y === room.y && r.l === room.l);
    if (there?.id !== undefined && (room.name === "" || there.h === room.name)) this.knowledgeDialog.bindRoomID(there.id);
  }

  private nextLoadGeneration(): number { return ++this.loadGeneration; }

  private isCurrentLoad(generation: number, mapSetID: number | null): boolean {
    return !this.disposed && generation === this.loadGeneration && mapSetID === this.mapSetID;
  }

  private isCurrentZoneRequest(generation: number | null, mapSetID: number | null): boolean {
    return generation === null
      ? !this.disposed && mapSetID === this.mapSetID
      : this.isCurrentLoad(generation, mapSetID);
  }

  private localizeEmptyState(): void {
    this.emptyStateText.textContent = this.i18n.t('noMapsYet');
    this.emptyStateButton.textContent = this.i18n.t('openMapSets');
    this.startStateText.textContent = this.i18n.t('emptySetStart');
    this.startZoneInput.setAttribute("aria-label", this.i18n.t('startZoneAria'));
    if (!this.startZoneInput.value) this.startZoneInput.value = this.i18n.t('startZoneDefault');
    this.startButton.textContent = this.i18n.t('startMapping');
    this.lostZoneInput.setAttribute("aria-label", this.i18n.t('newZoneAria'));
    if (!this.lostZoneInput.value) this.lostZoneInput.value = this.i18n.t('newZoneDefault');
    this.lostButton.textContent = this.i18n.t('newZoneHere');
    this.refreshLostPanel();
  }

  // With no active map set, tell a player who has no maps at all how to get
  // them, instead of pointing at a session setting with nothing to choose.
  private async showEmptyStateIfNoMapSets(generation: number): Promise<void> {
    try {
      const res = await fetchWithToken("/api/map-sets");
      if (!res.ok) return;
      const sets: unknown = await res.json();
      if (!this.isCurrentLoad(generation, null) || !Array.isArray(sets) || sets.length > 0) return;
      this.dismissStatus();
      this.emptyState.hidden = false;
    } catch {
      // Keep the "no active map set" status.
    }
  }

  private clearMapView(): void {
    this.clearZoneSelection();
    this.zoneCache.clear();
    this.zoneNames = [];
    this.currentZone = "";
    this.renameZoneButton.disabled = true;
    this.zoneSelect.innerHTML = "";
    this.floorStack.innerHTML = "";
    this.floorStack.style.display = "none";
    this.closeCellMenu();
    this.closeSearchPopover(false);
    this.closeManagerPopover(false);
    this.closeBookmarksPopover(false);
    this.closeRouteCard(false);
    this.knowledgeDialog.closeForView();
    this.closeMapEditDialogs();
    this.zoneKnowledge = new Map();
    this.renderer.clear();
    this.refreshNewExit();
  }

  // Fetch the live room the SERVER currently holds. Without this a page reload
  // leaves the pane with no live room — and therefore nothing to preview — while
  // the backend would still happily record one, so the UI's gate and the
  // backend's state disagree. Best-effort: a failure just leaves liveRoom unset,
  // which disables the record action (the safe direction).
  private async fetchLiveRoom(generation: number, mapSetID: number | null): Promise<void> {
    if (this.config.sessionID == null) return;
    try {
      const res = await fetchWithToken(
        `/api/sessions/${this.config.sessionID}/map-live-room`,
      );
      if (!res.ok) return;
      const data: {
        seen?: boolean;
        hint?: string;
        desc?: string;
        exits?: string;
        brief?: boolean;
        no_column?: boolean;
      } = await res.json();
      if (!this.isCurrentLoad(generation, mapSetID) || !data.seen) return;
      // A `room` broadcast that landed while this request was in flight is
      // fresher than the reply — do not overwrite it.
      if (this.liveRoom) return;
      this.liveRoom = {
        hint: data.hint ?? "",
        desc: data.desc ?? "",
        exits: data.exits ?? "",
        brief: data.brief === true,
        noColumn: data.no_column === true,
      };
      this.refreshGhost();
    } catch {
      // ignore — no live room is the safe default
    }
  }

  private async loadMapSet(opts: {
    preferredZone?: string;
    preserveView?: boolean;
    applyPosition?: boolean;
    mapSetID?: number;
  } = {}, generation = this.nextLoadGeneration()): Promise<void> {
    const id = opts.mapSetID ?? this.config.getActiveMapSetID();
    const setLoad = ++this.mapSetLoadGeneration;
    if (id !== this.mapSetID) {
      this.pendingFollowZone = null;
      this.zoneListSetID = null;
      this.closeZoneDialog();
      this.closeMapEditDialogs();
      this.closeSearchPopover(false);
      this.closeManagerPopover(false);
      this.closeReconciliationDialog(false);
      this.followKnowledgeDialog(id);
      this.closeBookmarksPopover(false);
      this.closeRouteCard(false);
      this.knowledgeCache.clear();
    }
    const preserveSelection = opts.preserveView === true &&
      opts.preferredZone === this.currentZone && id === this.mapSetID;
    this.mapSetID = id;
    if (!preserveSelection) this.clearZoneSelection();
    void this.fetchLiveRoom(generation, id);
    this.emptyState.hidden = true;
    this.startState.hidden = true;
    if (id == null) {
      if (!this.isCurrentLoad(generation, id)) return;
      this.clearMapView();
      this.setStatus(this.i18n.t('noActiveMapSet'));
      void this.showEmptyStateIfNoMapSets(generation);
      return;
    }
    try {
      const res = await fetchWithToken(`/api/map-sets/${id}/zones`);
      if (!res.ok) throw new Error(await res.text());
      // /api/map-sets/{id}/zones returns [{zone, room_count}], NOT string[].
      const infos = parseZoneList(await res.json());
      if (this.disposed || setLoad !== this.mapSetLoadGeneration || id !== this.mapSetID) return;
      this.zoneNames = infos.map((z) => z.zone);
      this.zoneListSetID = id;
      this.zoneSelect.innerHTML = "";
      for (const info of infos) {
        const opt = document.createElement("option");
        opt.value = info.zone;
        opt.textContent =
          info.room_count > 0 ? `${info.zone} (${info.room_count})` : info.zone;
        this.zoneSelect.appendChild(opt);
      }
      if (!this.isCurrentLoad(generation, id)) {
        // A newer zone show owns the view (and its own status); the list still
        // belongs to this set, so it follows the shown zone, and the boot-time
        // "no active map set" note no longer holds.
        if (this.zoneNames.includes(this.currentZone)) this.zoneSelect.value = this.currentZone;
        if (this.statusText.textContent === this.i18n.t('noActiveMapSet')) this.setStatus("");
        return;
      }
      this.setStatus("");
      if (this.zoneNames.length === 0) {
        this.clearMapView();
        // An empty set (no rooms yet). A player already anchored in it sees
        // their cell; otherwise offer to start mapping where they stand.
        if (this.lastPosition?.valid && this.lastPosition.zone) {
          await this.showZone(this.lastPosition.zone, { resetView: true }, generation);
          if (this.isCurrentLoad(generation, id)) await this.applyPosition(this.lastPosition, true);
        } else if (this.config.sessionID != null) {
          this.startState.hidden = false;
        }
        return;
      }
      const preferred = opts.preferredZone;
      const start =
        preferred && this.zoneNames.includes(preferred)
          ? preferred
          : this.lastPosition?.valid &&
              this.zoneNames.includes(this.lastPosition.zone)
            ? this.lastPosition.zone
            : this.zoneNames[0];
      if (start) {
        this.zoneSelect.value = start;
        await this.showZone(start, {
          resetView: !(opts.preserveView && start === preferred),
        }, generation);
        // Re-apply a pending position now that a zone is loaded.
        if (this.isCurrentLoad(generation, id) && opts.applyPosition !== false && this.lastPosition?.valid)
          await this.applyPosition(
            this.lastPosition,
            this.followToggle.checked,
          );
        // The followed player entered a zone this refresh just brought: follow
        // them there now, as a step between known zones would have.
        const pending = this.pendingFollowZone;
        if (pending && this.followToggle.checked && this.isCurrentLoad(generation, id) && this.zoneNames.includes(pending) &&
          this.lastPosition?.valid && this.lastPosition.zone === pending && this.currentZone !== pending) {
          this.pendingFollowZone = null;
          await this.applyPosition(this.lastPosition, true);
        }
      }
    } catch (err) {
      if (!this.isCurrentLoad(generation, id)) return;
      this.setStatus(
        this.i18n.t('failedLoadZones', { error: err instanceof Error ? err.message : String(err) }),
      );
    }
  }

  private async fetchZone(
    zone: string,
    generation: number | null,
    mapSetID: number | null,
    signal?: AbortSignal,
  ): Promise<SlimRoom[] | null> {
    if (signal?.aborted) return null;
    if (!this.isCurrentZoneRequest(generation, mapSetID)) return null;
    if (this.zoneCache.has(zone)) return this.zoneCache.get(zone)!;
    if (mapSetID == null) return [];
    const res = await fetchWithToken(
      `/api/rooms?map_set=${mapSetID}&zone=${encodeURIComponent(zone)}`,
      signal ? { signal } : undefined,
    );
    if (!res.ok) throw new Error(await res.text());
    const rooms: SlimRoom[] = await res.json();
    if (signal?.aborted || !this.isCurrentZoneRequest(generation, mapSetID)) return null;
    this.zoneCache.set(zone, rooms);
    return rooms;
  }

  private async showZone(
    zone: string,
    opts: { resetView: boolean },
    generation = this.nextLoadGeneration(),
    signal?: AbortSignal,
  ): Promise<SlimRoom[] | null> {
    try {
      if (signal?.aborted) return null;
      if (zone !== this.currentZone) {
        this.closeZoneDialog();
        this.closeMapEditDialogs();
        this.closeSearchPopover(false);
        this.closeManagerPopover(false);
        this.knowledgeDialog.closeForView();
        this.clearZoneSelection();
      }
      const preserveTransform = !opts.resetView && zone === this.currentZone;
      const mapSetID = this.mapSetID;
      const rooms = await this.fetchZone(zone, generation, mapSetID, signal);
      if (rooms === null || signal?.aborted || !this.isCurrentLoad(generation, mapSetID)) return null;
      this.currentZone = zone;
      this.renameZoneButton.disabled = this.zoneOperationBusy || this.config.sessionID == null;
      if (this.zoneSelect.value !== zone) this.zoneSelect.value = zone;
      if (preserveTransform) this.renderer.replaceRooms(rooms);
      else this.renderer.setZone(zone, rooms);
      this.showDeathTraps(this.deathTrapCache.get(zone) ?? []);
      void this.loadDeathTraps(zone, mapSetID);
      this.showKnowledge(this.knowledgeCache.get(zone) ?? []);
      void this.loadKnowledge(zone, mapSetID);
      this.buildFloorStack();
      // Re-place the marker if the player is in this zone.
      if (this.lastPosition?.valid && this.lastPosition.zone === zone) {
        this.placeMarker(this.lastPosition);
      } else {
        this.renderer.setMarker(null);
      }
      // The zone's rooms just changed, so whether the player's coord is mapped
      // may have changed too (this is also what turns a freshly RECORDED ghost
      // back into a real room after rooms_changed → reload()).
      this.refreshGhost();
      this.reconcileCellMenu();
      return rooms;
    } catch (err) {
      if (signal?.aborted || !this.isCurrentLoad(generation, this.mapSetID)) return null;
      this.setStatus(
        this.i18n.t('failedLoadZone', { error: err instanceof Error ? err.message : String(err) }),
      );
      return null;
    }
  }

  private buildFloorStack(): void {
    this.floorStack.innerHTML = "";
    const levels = this.renderer.levelList();
    if (levels.length <= 1) {
      this.floorStack.style.display = "none";
      return;
    }
    this.floorStack.style.display = "";
    for (const L of [...levels].sort((a, b) => b - a)) {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.textContent = String(L);
      btn.className = L === this.renderer.level ? "on" : "";
      btn.addEventListener("click", () => {
        this.clearZoneSelection();
        this.renderer.setLevel(L);
        [...this.floorStack.children].forEach((b) =>
          (b as HTMLElement).classList.toggle(
            "on",
            (b as HTMLElement).textContent === String(L),
          ),
        );
      });
      this.floorStack.appendChild(btn);
    }
  }

  // --- zone operations ---------------------------------------------------

  private toggleSelectionMode(): void {
    if (this.renderer.isSelectionMode()) {
      this.exitSelectionMode();
      return;
    }
    this.closeCellMenu();
    this.renderer.setSelectionMode(true);
    this.selectionToggle.setAttribute("aria-pressed", "true");
    this.selectionToggle.classList.add("on");
    this.managerButton.classList.add("on");
    this.closeManagerPopover(false);
  }

  private exitSelectionMode(): void {
    this.renderer.setSelectionMode(false);
    this.clearZoneSelection();
    this.selectionToggle.setAttribute("aria-pressed", "false");
    this.selectionToggle.classList.remove("on");
    this.managerButton.classList.remove("on");
  }

  private setSelection(coords: ZoneCoord[]): void {
    this.selectedCoords = canonicalCoords(coords, this.i18n);
    const count = this.selectedCoords.length;
    this.selectionCount.hidden = count === 0;
    this.selectionCount.textContent = String(count);
    this.selectionCount.title = this.i18n.plural('selectedRoom', count);
    this.selectionCount.setAttribute("aria-label", this.selectionCount.title);
    this.moveZoneButton.disabled = this.zoneOperationBusy || count === 0 || count > 8000 || this.config.sessionID == null;
    this.shiftButton.disabled = this.moveZoneButton.disabled;
    this.managerButton.classList.toggle("on", this.renderer.isSelectionMode() || count > 0);
  }

  private clearZoneSelection(): void {
    this.selectedCoords = [];
    this.selectionCount.hidden = true;
    this.selectionCount.textContent = "";
    this.selectionCount.setAttribute("aria-label", this.i18n.plural('selectedRoom', 0));
    this.moveZoneButton.disabled = true;
    this.shiftButton.disabled = true;
    this.managerButton.classList.toggle("on", this.renderer?.isSelectionMode() ?? false);
    this.renderer?.clearSelection(false);
  }

  private iconButton(icon: string, label: string): HTMLButtonElement {
    const button = document.createElement("button");
    button.type = "button";
    button.className = "map-pane__icon";
    button.textContent = icon;
    button.title = label;
    button.setAttribute("aria-label", label);
    return button;
  }

  private toggleSearchPopover(): void {
    if (this.searchPopover) { this.closeSearchPopover(); return; }
    this.closeManagerPopover(false);
    this.popoverListeners.abort();
    this.popoverListeners = new AbortController();
    this.searchOpener = this.searchButton;
    const popover = document.createElement("div");
    popover.className = "map-pane__popover map-pane__search-popover";
    popover.setAttribute("role", "dialog");
    popover.setAttribute("aria-label", this.i18n.t('findRoom'));
    this.searchResults = document.createElement("div");
    this.searchResults.className = "map-pane__search-results";
    popover.append(this.searchInput, this.searchResults);
    this.root.appendChild(popover);
    this.searchPopover = popover;
    this.placePopover(popover, this.searchButton);
    queueMicrotask(() => {
      if (this.searchPopover === popover) this.searchInput.focus();
    });
    const close = (event: MouseEvent) => {
      if (!popover.contains(event.target as Node) && !this.searchButton.contains(event.target as Node)) this.closeSearchPopover();
    };
    document.addEventListener("mousedown", close, { signal: this.popoverListeners.signal });
    void this.onSearch();
  }

  private closeSearchPopover(returnFocus = true): void {
    if (!this.searchPopover) return;
    this.cancelMapSearch();
    this.searchPopover.remove();
    this.searchPopover = null;
    this.searchResults = null;
    this.popoverListeners.abort();
    if (returnFocus) this.searchOpener?.focus();
    this.searchOpener = null;
  }

  private toggleManagerPopover(): void {
    if (this.managerPopover) { this.closeManagerPopover(); return; }
    this.closeSearchPopover(false);
    this.popoverListeners.abort();
    this.popoverListeners = new AbortController();
    this.managerOpener = this.managerButton;
    const popover = document.createElement("div");
    popover.className = "map-pane__popover map-pane__manager-popover";
    popover.setAttribute("role", "dialog");
    popover.setAttribute("aria-label", this.i18n.t('zoneManager'));
    const select = document.createElement("button");
    select.type = "button";
    select.className = "map-pane__manager-action";
    select.textContent = this.renderer.isSelectionMode() ? this.i18n.t('stopSelecting') : this.i18n.t('selectRooms');
    select.addEventListener("click", () => {
      this.toggleSelectionMode();
      this.managerButton.focus();
    });
    const count = document.createElement("div");
    count.className = "map-pane__manager-count";
    count.textContent = this.i18n.t('selected', { count: this.selectedCoords.length });
    this.moveZoneButton.hidden = false;
    this.shiftButton.hidden = false;
    this.renameZoneButton.hidden = false;
    popover.append(select, count, this.moveZoneButton, this.shiftButton, this.renameZoneButton);
    this.root.appendChild(popover);
    this.managerPopover = popover;
    this.placePopover(popover, this.managerButton);
    queueMicrotask(() => {
      if (this.managerPopover === popover) select.focus();
    });
    const close = (event: MouseEvent) => {
      if (!popover.contains(event.target as Node) && !this.managerButton.contains(event.target as Node)) this.closeManagerPopover();
    };
    document.addEventListener("mousedown", close, { signal: this.popoverListeners.signal });
  }

  private closeManagerPopover(returnFocus = true): void {
    if (!this.managerPopover) return;
    this.moveZoneButton.hidden = true;
    this.shiftButton.hidden = true;
    this.renameZoneButton.hidden = true;
    this.root.querySelector(".map-pane__bar")?.append(this.moveZoneButton, this.shiftButton, this.renameZoneButton);
    this.managerPopover.remove();
    this.managerPopover = null;
    this.popoverListeners.abort();
    if (returnFocus) this.managerOpener?.focus();
    this.managerOpener = null;
  }

  private placePopover(popover: HTMLElement, opener: HTMLElement): void {
    const root = this.root.getBoundingClientRect();
    const anchor = opener.getBoundingClientRect();
    const width = Math.min(300, Math.max(0, root.width - 12));
    popover.style.width = `${width}px`;
    const left = Math.max(6, Math.min(anchor.left - root.left, root.width - width - 6));
    popover.style.left = `${left}px`;
    popover.style.top = `${Math.max(6, anchor.bottom - root.top + 4)}px`;
  }

  private openZoneDialog(kind: "move" | "rename"): void {
    if (this.zoneOperationBusy || this.zoneDialog || !this.currentZone || this.config.sessionID == null) return;
    const opener = this.managerPopover
      ? this.managerButton
      : document.activeElement instanceof HTMLElement ? document.activeElement : null;
    this.closeManagerPopover(false);
    const source = this.currentZone;
    const selection = canonicalCoords(this.selectedCoords, this.i18n);
    if (kind === "move" && (selection.length === 0 || selection.length > 8000)) {
      this.setStatus(selection.length > 8000 ? this.i18n.t('selectionTooLarge') : this.i18n.t('selectFirst'), { sticky: true });
      return;
    }

    this.closeCellMenu();
    this.zoneDialogOpener = opener;
    const backdrop = document.createElement("div");
    backdrop.className = "map-zone-dialog-backdrop";
    const dialog = document.createElement("dialog");
    dialog.className = "map-zone-dialog";
    dialog.setAttribute("role", "dialog");
    dialog.setAttribute("aria-modal", "true");
    dialog.setAttribute("aria-label", kind === "move" ? this.i18n.t('moveToZone') : this.i18n.t('renameZone'));
    backdrop.appendChild(dialog);

    const title = document.createElement("h2");
    title.textContent = kind === "move" ? this.i18n.t('moveToZone') : this.i18n.t('renameZone');
    dialog.appendChild(title);
    const sourceLine = document.createElement("div");
    sourceLine.className = "map-zone-dialog__source";
    sourceLine.textContent = source;
    dialog.appendChild(sourceLine);

    const existingLabel = document.createElement("label");
    existingLabel.textContent = this.i18n.t('existingZone');
    const search = document.createElement("input");
    search.type = "search";
    search.placeholder = this.i18n.t('searchZones');
    search.className = "map-zone-dialog__search";
    existingLabel.appendChild(search);
    const existing = document.createElement("select");
    existing.className = "map-zone-dialog__select";
    existingLabel.appendChild(existing);
    dialog.appendChild(existingLabel);

    const newLabel = document.createElement("label");
    newLabel.textContent = this.i18n.t('newZone');
    const newName = document.createElement("input");
    newName.type = "text";
    newName.autocomplete = "off";
    newLabel.appendChild(newName);
    dialog.appendChild(newLabel);

    const info = document.createElement("div");
    info.className = "map-zone-dialog__result";
    info.setAttribute("aria-live", "polite");
    info.setAttribute("aria-atomic", "true");
    info.setAttribute("role", "status");
    info.id = `map-zone-dialog-result-${++nextZoneDialogID}`;
    dialog.setAttribute("aria-describedby", info.id);
    dialog.appendChild(info);
    const actions = document.createElement("div");
    actions.className = "map-zone-dialog__actions";
    const cancel = document.createElement("button");
    cancel.type = "button";
    cancel.textContent = this.i18n.t('cancel');
    const preview = document.createElement("button");
    preview.type = "button";
    preview.textContent = this.i18n.t('preview');
    const apply = document.createElement("button");
    apply.type = "button";
    apply.textContent = this.i18n.t('apply');
    apply.disabled = true;
    actions.append(cancel, preview, apply);
    dialog.appendChild(actions);

    const renderOptions = () => {
      const needle = search.value.trim().toLocaleLowerCase();
      const prior = existing.value;
      existing.innerHTML = "";
      const blank = document.createElement("option");
      blank.value = "";
      blank.textContent = this.i18n.t('selectZone');
      existing.appendChild(blank);
      for (const zone of this.zoneNames) {
        if (zone === source || (needle && !zone.toLocaleLowerCase().includes(needle))) continue;
        const option = document.createElement("option");
        option.value = zone;
        option.textContent = zone;
        existing.appendChild(option);
      }
      if ([...existing.options].some((option) => option.value === prior)) existing.value = prior;
    };
    renderOptions();

    const listController = new AbortController();
    this.zoneListRequest?.abort();
    this.zoneListRequest = listController;
    const listGeneration = ++this.zoneListGeneration;
    const listMapSetID = this.mapSetID;
    void (async () => {
      if (listMapSetID == null) return;
      try {
        const response = await fetchWithToken(`/api/map-sets/${listMapSetID}/zones`, { signal: listController.signal });
        if (!response.ok) throw new Error(await response.text());
        const names = parseZoneList(await response.json()).map((zone) => zone.zone);
        if (listController.signal.aborted || this.zoneDialog !== backdrop ||
          listGeneration !== this.zoneListGeneration || this.mapSetID !== listMapSetID) return;
        this.zoneNames = names;
        renderOptions();
      } catch (err) {
        if (listController.signal.aborted || this.zoneDialog !== backdrop || listGeneration !== this.zoneListGeneration) return;
        if (!info.textContent) {
          info.textContent = this.i18n.t('failedLoadZones', { error: err instanceof Error ? err.message : String(err) });
          info.dataset.error = "true";
        }
      }
    })();

    let previewResult: ZoneMovePreview | null = null;
    let applying = false;
    const target = (): string => canonicalZoneName(newName.value || existing.value, this.i18n).value;
    const invalidate = () => {
      // A response for the old target must not re-enable Apply after an
      // operator has already changed the form.
      this.zoneRequest?.abort();
      this.zoneRequest = null;
      this.zoneRequestGeneration++;
      previewResult = null;
      preview.disabled = false;
      apply.disabled = true;
      if (info.dataset.error !== "true") info.textContent = "";
      info.dataset.error = "false";
    };
    const setError = (message: string) => {
      info.textContent = message;
      info.dataset.error = "true";
      apply.disabled = true;
    };
    const body = (withRevision = false): Record<string, unknown> => {
      const result: Record<string, unknown> = { source_zone: source, target_zone: target() };
      if (kind === "move") result.rooms = selection;
      if (withRevision && previewResult) result.expected_revision = previewResult.revision;
      return result;
    };
    const latest = (generation: number) => !this.disposed && this.zoneDialog === backdrop && generation === this.zoneRequestGeneration;
    const request = async (applyNow: boolean) => {
      const checkedTarget = canonicalZoneName(newName.value || existing.value, this.i18n);
      const targetZone = checkedTarget.value;
      if (checkedTarget.error) {
        setError(checkedTarget.value === '' ? this.i18n.t('chooseZoneOrName') : checkedTarget.error);
        return;
      }
      if (targetZone === source) { setError(this.i18n.t('distinctZones')); return; }
      if (applyNow && !previewResult) return;
      this.zoneRequest?.abort();
      const controller = new AbortController();
      this.zoneRequest = controller;
      const generation = ++this.zoneRequestGeneration;
      preview.disabled = true;
      apply.disabled = true;
      if (applyNow) applying = true;
      info.dataset.error = "false";
      info.textContent = applyNow ? this.i18n.t('applying') : this.i18n.t('previewing');
      const path = kind === "rename"
        ? (applyNow ? "map-zones/rename/apply" : "map-zones/rename/preview")
        : (applyNow ? "map-zones/apply" : "map-zones/preview");
      try {
        const response = await postZoneMove(this.config.sessionID!, path, body(applyNow), controller.signal);
        if (!latest(generation)) return;
        if (!response.ok || !response.preview) {
          const reason = response.reason ?? this.i18n.t('operationRefused');
          if (response.reason_code === ZONE_STALE_REVISION_CODE) await this.handleStaleZoneOperation(source, setError);
          else setError(reason);
          return;
        }
        if (!applyNow) {
          previewResult = response.preview;
          if (!Number.isSafeInteger(response.preview.revision) || response.preview.revision == null || response.preview.revision < 0) {
            previewResult = null;
            setError(this.i18n.t('previewRevision'));
            return;
          }
          info.textContent = previewSummary(response.preview, this.i18n) + (response.preview.source_empties ? ` · ${this.i18n.t('sourceEmpty')}` : '');
          apply.disabled = response.preview.collision_count > 0;
          return;
        }
        this.zoneOperationBusy = true;
        this.renameZoneButton.disabled = true;
        this.moveZoneButton.disabled = true;
        this.closeZoneDialog(false);
        this.exitSelectionMode();
        try {
          const activeMapSet = response.active_map_set ?? response.forked_to ?? this.mapSetID;
          await this.refreshAfterZoneOperation(activeMapSet, source, targetZone, response.preview.source_empties);
          if (!this.disposed) this.setStatus(kind === "move" ? this.i18n.t('roomsMoved') : this.i18n.t('zoneRenamed'), { autoHide: true });
        } finally {
          this.zoneOperationBusy = false;
          this.renameZoneButton.disabled = !this.currentZone || this.config.sessionID == null;
          this.setSelection(this.selectedCoords);
        }
      } catch (err) {
        if (controller.signal.aborted || !latest(generation)) return;
        setError(err instanceof Error ? err.message : String(err));
      } finally {
        if (!latest(generation)) return;
        applying = false;
        preview.disabled = false;
        if (previewResult && !apply.disabled) apply.disabled = false;
      }
    };
    search.addEventListener("input", () => { renderOptions(); invalidate(); });
    existing.addEventListener("change", () => { newName.value = ""; invalidate(); });
    newName.addEventListener("input", invalidate);
    preview.addEventListener("click", () => void request(false));
    apply.addEventListener("click", () => { if (!applying) void request(true); });
    cancel.addEventListener("click", () => this.closeZoneDialog());
    backdrop.addEventListener("mousedown", (event) => { if (event.target === backdrop) this.closeZoneDialog(); });
    dialog.addEventListener("mousedown", (event) => {
      if (!dialog.open || event.target !== dialog) return;
      const rect = dialog.getBoundingClientRect();
      if (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom)
        this.closeZoneDialog();
    });
    dialog.addEventListener("cancel", (event) => { event.preventDefault(); this.closeZoneDialog(); });
    dialog.addEventListener("keydown", (event) => {
      if (event.key === "Escape") { event.preventDefault(); this.closeZoneDialog(); return; }
      if (event.key !== "Tab") return;
      const focusable = [...dialog.querySelectorAll<HTMLElement>("button:not([disabled]), input, select")];
      const first = focusable[0], last = focusable.at(-1);
      if (!first || !last) return;
      if (event.shiftKey && document.activeElement === first) { event.preventDefault(); last.focus(); }
      else if (!event.shiftKey && document.activeElement === last) { event.preventDefault(); first.focus(); }
    });
    this.zoneDialog = backdrop;
    this.root.appendChild(backdrop);
    if (typeof dialog.showModal === "function") {
      try { dialog.showModal(); } catch { /* regular positioned-dialog fallback */ }
    }
    window.setTimeout(() => newName.focus(), 0);
  }

  private closeZoneDialog(returnFocus = true): void {
    this.zoneRequest?.abort();
    this.zoneRequest = null;
    this.zoneRequestGeneration++;
    this.zoneListRequest?.abort();
    this.zoneListRequest = null;
    this.zoneListGeneration++;
    const dialog = this.zoneDialog?.querySelector<HTMLDialogElement>("dialog");
    if (dialog?.open) dialog.close();
    this.zoneDialog?.remove();
    this.zoneDialog = null;
    if (returnFocus) this.zoneDialogOpener?.focus();
    this.zoneDialogOpener = null;
  }

  private async handleStaleZoneOperation(source: string, setError: (message: string) => void): Promise<void> {
    setError(this.i18n.t('topologyChanged'));
    // Fetch exactly the currently displayed zone once. Form fields and the
    // canvas-owned selection remain untouched, so retry does not lose operator work.
    if (this.currentZone !== source) return;
    const generation = this.nextLoadGeneration();
    this.zoneCache.delete(source);
    await this.showZone(source, { resetView: false }, generation);
  }

  private async refreshAfterZoneOperation(
    mapSetID: number | null,
    source: string,
    target: string,
    sourceEmpties: boolean,
  ): Promise<void> {
    if (mapSetID == null) return;
    const forkedFrom = this.mapSetID;
    this.mapSetID = mapSetID; // COW reply is authoritative before any zone fetch.
    // The write forked the shown set. A Knowledge dialog bound to that set
    // follows its cell into the copy; one bound elsewhere (text kept from an
    // earlier set, stale or still being checked) is not this fork's to move —
    // followKnowledgeDialog decides it like any other set change.
    const open = this.knowledgeDialog.openRoom();
    if (open && mapSetID !== forkedFrom) {
      if (open.mapSetID === forkedFrom && !this.knowledgeDialog.notesHeld()) this.knowledgeDialog.rebindMapSet(mapSetID);
      else this.followKnowledgeDialog(mapSetID);
    }
    this.zoneCache.clear();
    const destination = sourceEmpties && this.currentZone === source ? target : this.currentZone;
    await this.loadMapSet({
      mapSetID,
      preferredZone: destination,
      preserveView: destination === this.currentZone && !sourceEmpties,
      applyPosition: false,
    });
  }

  // --- live position following ------------------------------------------

  // Handle a room_position WS broadcast. Updates the confidence badge and, when
  // the position is valid, the marker + (if following) the view.
  async onRoomPosition(pos: PlayerPosition): Promise<void> {
    const prior = this.lastPosition;
    if (this.roomScan && (!pos.valid || pos.confidence !== 'green' || !pos.eventDescribesCell || pos.zone !== this.roomScan.zone || pos.x !== this.roomScan.x || pos.y !== this.roomScan.y || pos.l !== this.roomScan.l)) {
      this.roomScan = null;
      this.renderer.setFrontier(null);
    }
    const repeatedCoord = prior?.valid && pos.valid &&
      prior.zone === pos.zone && prior.x === pos.x && prior.y === pos.y && prior.l === pos.l;
    this.positionRequest?.abort();
    const controller = new AbortController();
    this.positionRequest = controller;
    const epoch = this.positionEpoch;
    this.lastPosition = pos;
    this.refreshRouteCardForPosition(pos);
    try {
      this.updateConfidence(pos);
      if (!pos.valid) {
        this.pendingFollowZone = null;
        // Lost/red: keep the last marker where it was, just recolor via confidence.
        // The candidate cell is dropped — there is no coord to offer recording at.
        this.refreshGhost();
        return;
      }
      await this.applyPosition(
        pos,
        // ReloadActiveMapSet/WriteTopology replay the unchanged tracker snapshot.
        // Follow reacts to movement, not to that administrative re-broadcast.
        this.followToggle.checked && !repeatedCoord,
        controller.signal,
      );
      if (controller.signal.aborted || epoch !== this.positionEpoch) return;
      this.refreshGhost();
    } finally {
      if (this.positionRequest === controller) this.positionRequest = null;
    }
  }

  onRoomScan(scan: RoomScan | null): void {
    if (scan == null) {
      this.roomScan = null;
      this.renderer.setFrontier(null);
      return;
    }
    const pos = this.lastPosition;
    if (!pos?.valid || pos.confidence !== 'green' || !pos.eventDescribesCell || pos.zone !== scan.zone || pos.x !== scan.x || pos.y !== scan.y || pos.l !== scan.l) return;
    if (this.mapSetID != null && scan.mapSetID > 0 && scan.mapSetID !== this.mapSetID) return;
    this.roomScan = scan;
    this.renderer.setFrontier({ zone: scan.zone, x: scan.x, y: scan.y, l: scan.l, hints: scan.hints });
  }

  // Tell the pane which door-opening command this session's ROOM FORMAT supplies,
  // from the `mapper_profile` message. It changes what the edge editor PROMISES a
  // route will send, so a pane already showing the editor is closed rather than left
  // displaying the previous mud's verb.
  // The session's room format reference ("builtin:rmud", "builtin:alter-aeon",
  // "db:7"), from the `mapper_profile` message. The lost-position offers are
  // for formats whose maps are built by hand; RMUD's pane stays as it was.
  setMapperFormat(ref: string): void {
    if (ref === this.mapperFormat) return;
    this.mapperFormat = ref;
    this.refreshLostPanel();
  }

  // lostOffersAllowed: the format is known and is not one whose maps are
  // imported rather than built by hand (RMUD, diku-en): Alter Aeon and any
  // custom (db:N) format get the offers.
  private lostOffersAllowed(): boolean {
    return this.mapperFormat !== "" && this.mapperFormat !== "builtin:rmud" && this.mapperFormat !== "builtin:diku-en";
  }

  setDoorOpenTemplate(tmpl: string): void {
    if (tmpl === this.doorOpen) return;
    this.doorOpen = tmpl;
    this.closeCellMenu();
  }

  // Handle a `room` WS broadcast (the live room block). It carries no coords —
  // it only says WHAT the player is looking at — so it never moves the marker;
  // it enables the record action and labels the candidate cell.
  onRoomEvent(live: LiveRoom): void {
    this.liveRoom = live;
    this.refreshGhost();
  }

  onMapRecordingState(state: MapRecordingState): void {
    if (state.revision < this.recordingState.revision) return;
    const previousMode = this.recordingState.mode;
    const previousReason = this.recordingState.reason;
    this.recordingState = state;
    this.renderRecordingControl(state);
    this.refreshLostPanel();
    if (state.mode === "off") this.onRoomScan(null);
    // A note the recorder leaves while it keeps going (kxwt: a room placed
    // off its coordinates), and the reason a kxwt write stopped it.
    if ((state.mode === "recording" || state.mode === "armed") && state.reason && state.reason !== previousReason) {
      this.setStatus(state.reason);
    }
    if (state.mode === "off" && previousMode !== "off" && state.reason?.startsWith("kxwt record:")) {
      this.setStatus(state.reason, { sticky: true });
    }
    if (state.mode === "off" && previousMode !== "off" && state.reason && (state.reason_code === "mapper.recording.room_obscured" || state.reason_code === "mapper.recording.brief_room" || state.reason_code === "mapper.recording.no_column_room" || state.reason_code === "mapper.recording.placeholder_unconfirmed")) {
      this.setStatus(state.reason, { sticky: true });
    }
    if (state.mode === "conflict" && state.conflict) {
      const staleDialog = this.reconciliationDialog &&
        (this.reconciliationDialogRevision !== state.revision ||
          this.reconciliationDialogConflictID !== state.conflict.id);
      if (staleDialog) this.closeReconciliationDialog(false);
      if (!this.reconciliationDialog) this.openReconciliationDialog();
    }
    if (state.mode !== "conflict") this.closeReconciliationDialog();
  }

  private renderRecordingControl(state: MapRecordingState, useSnapshotReason = true): void {
    const active = state.mode === "recording" || state.mode === "armed";
    this.recordingToggle.setAttribute("aria-pressed", String(active));
    this.recordingToggle.classList.toggle("on", active);
    this.recordingToggle.textContent = state.mode === "conflict"
      ? this.i18n.t('recordingAlert')
      : active ? this.i18n.t('recordingStop') : this.i18n.t('recordingIdle');
    this.recordingToggle.title = state.mode === "conflict"
      ? this.i18n.t('recordingConflictTitle', { reason: useSnapshotReason ? state.reason ?? this.i18n.t('conflict') : this.i18n.t('conflict') })
      : active
        ? this.i18n.t('recordingActiveTitle')
        : this.i18n.t('recordingStartTitle');
  }

  resetMapRecordingState(state: MapRecordingState): void {
    this.recordingState = state;
    this.onMapRecordingState(state);
  }

  private async toggleMapRecording(): Promise<void> {
    if (this.config.sessionID == null) return;
    if (this.recordingState.mode === "conflict") { this.openReconciliationDialog(); return; }
    const stopping = this.recordingState.mode !== "off";
    try {
      const res = await fetchWithToken(`/api/sessions/${this.config.sessionID}/${stopping ? "map-recording-stop" : "map-recording-start"}`, {
        method: "POST", headers: { "Content-Type": "application/json" }, body: "{}",
      });
      if (!res.ok) throw new Error(await failedResponseMessage(res));
      const data = await res.json();
      if (data.state) this.onMapRecordingState(data.state as MapRecordingState);
      if (!data.started && !stopping) this.setStatus(this.i18n.t('recordingStartFailed', { reason: data.reason ?? '?' }), { sticky: true });
    } catch (err) {
      this.setStatus(this.i18n.t('recordingControlFailed', { error: err instanceof Error ? err.message : String(err) }), { sticky: true });
    }
  }

  private closeReconciliationDialog(returnFocus = true): void {
    this.reconciliationGeneration++;
    this.reconciliationZoneRequest?.abort();
    this.reconciliationZoneRequest = null;
    const d = this.reconciliationDialog;
    this.reconciliationDialog = null;
    this.reconciliationDialogRevision = -1;
    this.reconciliationDialogConflictID = 0;
    d?.closest(".map-zone-dialog-backdrop")?.remove();
    const opener = this.reconciliationOpener;
    this.reconciliationOpener = null;
    if (returnFocus && opener?.isConnected) opener.focus();
  }

  private openReconciliationDialog(): void {
    const conflict = this.recordingState.conflict;
    if (!conflict || this.reconciliationDialog || this.config.sessionID == null) return;
    const revision = this.recordingState.revision;
    const conflictID = conflict.id;
    const targetZone = conflict.expected.zone;
    this.reconciliationGeneration++;
    const generation = this.reconciliationGeneration;
    this.reconciliationZoneRequest?.abort();
    this.reconciliationZoneRequest = null;
    const cached = this.zoneCache.get(targetZone);
    if (cached) {
      this.buildReconciliationDialog(conflict, cached);
      return;
    }
    const controller = new AbortController();
    this.reconciliationZoneRequest = controller;
    // This request fills the expected-zone cache without changing the visible
    // zone. It must survive an unrelated position-driven view generation; the
    // fetch still fences on the active map-set id and the reconciliation token.
    void this.fetchZone(targetZone, null, this.mapSetID, controller.signal)
      .then((rooms) => {
        if (
          controller.signal.aborted ||
          generation !== this.reconciliationGeneration ||
          this.recordingState.mode !== "conflict" ||
          this.recordingState.revision !== revision ||
          this.recordingState.conflict?.id !== conflictID ||
          !rooms
        ) return;
        this.buildReconciliationDialog(conflict, rooms);
      })
      .catch((error) => {
        if (
          controller.signal.aborted ||
          generation !== this.reconciliationGeneration ||
          this.recordingState.mode !== "conflict" ||
          this.recordingState.revision !== revision ||
          this.recordingState.conflict?.id !== conflictID
        ) return;
        this.setStatus(this.i18n.t('failedLoadZone', { error: error instanceof Error ? error.message : String(error) }));
      })
      .finally(() => {
        if (this.reconciliationZoneRequest === controller) this.reconciliationZoneRequest = null;
      });
  }

  private buildReconciliationDialog(
    conflict: NonNullable<MapRecordingState["conflict"]>,
    rooms: SlimRoom[],
  ): void {
    this.reconciliationOpener=this.root.contains(document.activeElement)?document.activeElement as HTMLElement:this.recordingToggle;
    const backdrop=document.createElement("div");backdrop.className="map-zone-dialog-backdrop";
    const dialog=document.createElement("dialog");dialog.className="map-zone-dialog";dialog.setAttribute("aria-modal","true");dialog.setAttribute("aria-label",this.i18n.t('reconcileDialog'));backdrop.appendChild(dialog);
    const title=document.createElement("h3");title.textContent=this.i18n.t('reconcileTitle');dialog.appendChild(title);
    const expectedName=conflict.expected_hint || `${conflict.expected.zone} (${conflict.expected.x}, ${conflict.expected.y}, ${conflict.expected.l})`;const summary=document.createElement("p");summary.textContent=this.i18n.t('reconcileSummary',{observed:conflict.observed.hint||this.i18n.t('unnamed'),expected:expectedName,command:conflict.move.command});dialog.appendChild(summary);
    const fieldLabels={hint:this.i18n.t('fieldHint'),desc:this.i18n.t('fieldDesc'),exits:this.i18n.t('fieldExits')};const diff=document.createElement("div");diff.className="map-reconciliation-diff";for(const field of ["hint","desc","exits"] as const){const row=document.createElement("div");const heading=document.createElement("strong");heading.textContent=fieldLabels[field];
      // Both sides in one notation (the map stores "N S E W", the server prints
      // "north east south west"), and a field that agrees is shown once.
      let expectedValue=conflict.expected_room?.[field]??'';let observedValue=conflict.observed[field]??'';
      if(field==="exits"){expectedValue=canonicalExits(expectedValue);observedValue=canonicalExits(observedValue)}
      if(sameRoomText(expectedValue,observedValue)){const same=document.createElement("pre");same.className="map-reconciliation-same";same.textContent=this.i18n.t('sameOnBothSides',{value:observedValue});row.append(heading,same)}
      else{const expected=document.createElement("pre");expected.textContent=this.i18n.t('expected',{value:expectedValue});const observed=document.createElement("pre");observed.textContent=this.i18n.t('observed',{value:observedValue});row.append(heading,expected,observed)}
      diff.appendChild(row)}dialog.appendChild(diff);
    const targetZone = conflict.expected.zone;
    const targetRooms = rooms.filter((room) => room.z === targetZone);
    const expected = conflict.expected;
    if (!targetRooms.some((room) => room.x === expected.x && room.y === expected.y && room.l === expected.l)) {
      targetRooms.push({
        z: targetZone,
        x: expected.x,
        y: expected.y,
        l: expected.l,
        h: conflict.expected_hint || conflict.expected_room?.hint || "",
      } as SlimRoom);
    }
    const select=document.createElement("select");select.setAttribute("aria-label",this.i18n.t('existingTargetRoom'));for(const room of targetRooms){const o=document.createElement("option");o.value=JSON.stringify({zone:room.z,x:room.x,y:room.y,l:room.l});o.textContent=`${room.h||this.i18n.t('unnamed')} — (${room.x}, ${room.y}, ${room.l})`;if(room.x===expected.x&&room.y===expected.y&&room.l===expected.l)o.selected=true;select.appendChild(o)}dialog.appendChild(select);
    const source=conflict.move.from;const coords=["display_x","display_y","display_l"] as const;const values=[source.x,source.y,source.l];const inputs:HTMLInputElement[]=[];coords.forEach((name,i)=>{const copy=this.i18n.t('displayCoord',{axis:name.slice(-1).toUpperCase()});const label=document.createElement("label");label.textContent=copy+' ';const input=document.createElement("input");input.type="number";input.value=String(values[i]);input.setAttribute("aria-label",copy);label.appendChild(input);dialog.appendChild(label);inputs.push(input)});
    const status=document.createElement("p");status.setAttribute("aria-live","polite");dialog.appendChild(status);const actions=document.createElement("div");actions.className="map-zone-dialog__actions";const preview=document.createElement("button");preview.type="button";preview.textContent=this.i18n.t('preview');const apply=document.createElement("button");apply.type="button";apply.textContent=this.i18n.t('apply');apply.disabled=true;const discard=document.createElement("button");discard.type="button";discard.textContent=this.i18n.t('discardObservation');const cancel=document.createElement("button");cancel.type="button";cancel.textContent=this.i18n.t('cancel');actions.append(preview,apply,discard,cancel);dialog.appendChild(actions);
    const mutableCandidates = conflict.mutable_exit_candidates ?? [];
    if (mutableCandidates.length > 0) {
      const directions = mutableCandidates.join(" ");
      const note = document.createElement("p");
      note.className = "map-reconciliation-mutable";
      note.textContent = this.i18n.t('mutableExitSuggestion', { directions });
      dialog.insertBefore(note, status);
      const accept = document.createElement("button");
      accept.type = "button";
      accept.className = "map-reconciliation-accept-mutable";
      accept.textContent = this.i18n.t('acceptMutableExits', { directions });
      actions.prepend(accept);
      accept.addEventListener("click", async () => {
        accept.disabled = true;
        try {
          const res = await fetchWithToken(`/api/sessions/${this.config.sessionID}/map-reconciliation/accept-mutable-exits`, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ conflict_id: conflict.id, directions: mutableCandidates }) });
          if (!res.ok) throw new Error(await res.text());
          const data = await res.json();
          if (data.state) this.onMapRecordingState(data.state as MapRecordingState);
          this.closeReconciliationDialog();
        } catch (err) {
          status.textContent = this.i18n.t('mutableExitAcceptFailed', { error: err instanceof Error ? err.message : String(err) });
          accept.disabled = false;
        }
      });
    }
    let token="";const invalidate=()=>{token="";apply.disabled=true};select.addEventListener("change",invalidate);inputs.forEach(i=>i.addEventListener("input",invalidate));
    preview.addEventListener("click",async()=>{try{if(!select.value)throw new Error(this.i18n.t('chooseTarget'));if(inputs.some(input=>input.value.trim()===""||!Number.isSafeInteger(Number(input.value))))throw new Error(this.i18n.t('displayCoordsInteger'));const target=JSON.parse(select.value);const layouts=[{zone:source.zone,x:source.x,y:source.y,l:source.l,display_x:Number(inputs[0].value),display_y:Number(inputs[1].value),display_l:Number(inputs[2].value),pinned:false}];const res=await fetchWithToken(`/api/sessions/${this.config.sessionID}/map-reconciliation/preview`,{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify({conflict_id:conflict.id,target,layouts})});if(!res.ok)throw new Error(await res.text());const data=await res.json();token=data.token;apply.disabled=!token;status.textContent=this.i18n.t('previewReady',{command:data.command,zone:data.target.zone,coords:`${data.target.x}, ${data.target.y}, ${data.target.l}`});}catch(err){invalidate();status.textContent=this.i18n.t('previewFailed',{error:err instanceof Error?err.message:String(err)})}});
    apply.addEventListener("click",async()=>{if(!token)return;apply.disabled=true;try{const res=await fetchWithToken(`/api/sessions/${this.config.sessionID}/map-reconciliation/apply`,{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify({conflict_id:conflict.id,token})});if(!res.ok)throw new Error(await res.text());const data=await res.json();if(data.state)this.onMapRecordingState(data.state);this.closeReconciliationDialog();}catch(err){status.textContent=this.i18n.t('applyFailed',{error:err instanceof Error?err.message:String(err)});token="";apply.disabled=true;}});
    discard.addEventListener("click",async()=>{discard.disabled=true;try{const res=await fetchWithToken(`/api/sessions/${this.config.sessionID}/map-recording-stop`,{method:"POST",headers:{"Content-Type":"application/json"},body:"{}"});if(!res.ok)throw new Error(await failedResponseMessage(res));const data=await res.json();if(data.state)this.onMapRecordingState(data.state);else this.closeReconciliationDialog();}catch(err){status.textContent=this.i18n.t('discardObservationFailed',{error:err instanceof Error?err.message:String(err)});discard.disabled=false;}});
    cancel.addEventListener("click",()=>this.closeReconciliationDialog());dialog.addEventListener("cancel",e=>{e.preventDefault();this.closeReconciliationDialog()});dialog.addEventListener("keydown",event=>{if(event.key==="Escape"){event.preventDefault();this.closeReconciliationDialog();return}if(event.key!=="Tab")return;const focusable=[...dialog.querySelectorAll<HTMLElement>("button:not([disabled]), input, select")];if(focusable.length===0)return;const first=focusable[0]!,last=focusable.at(-1)!;if(event.shiftKey&&document.activeElement===first){event.preventDefault();last.focus()}else if(!event.shiftKey&&document.activeElement===last){event.preventDefault();first.focus()}});backdrop.addEventListener("mousedown",e=>{if(e.target===backdrop)this.closeReconciliationDialog()});this.root.appendChild(backdrop);this.reconciliationDialog=dialog;this.reconciliationDialogRevision=this.recordingState.revision;this.reconciliationDialogConflictID=conflict.id;if(typeof dialog.showModal==="function"){try{dialog.showModal()}catch{}}select.focus();
  }

  // A knowledge write is an overlay invalidation, not a map mutation. Only an
  // open dialog for this exact cell refetches; the zone cache and tracker stay
  // untouched.
  onRoomKnowledgeChanged(mapSetID: number, zone: string, x: number, y: number, l: number): void {
    this.knowledgeDialog.changed(mapSetID, zone, x, y, l);
  }

  onMapKnowledgeChanged(mapSetID: number): void {
    this.knowledgeDialog.changedMapSet(mapSetID);
  }

  // Handle server-owned map-walk progress. This is intentionally independent of
  // room_position: a page may restore while a hop is in flight, before another
  // room event arrives, and must still offer Stop.
  onMapWalk(next: MapWalkState): void {
    if (next.epoch && next.epoch < this.walkEpoch) return;
    if (next.epoch && next.epoch > this.walkEpoch) {
      this.walkEpoch = next.epoch;
      this.walkTerminalJobID = 0;
      this.walkSeenJobID = 0;
      this.walk = { active: false, current: 0, total: 0, state: "stopped" };
    }
    const jobID = next.job_id ?? 0;
    if (jobID > 0 && jobID < this.walkSeenJobID) return;
    if (jobID > this.walkSeenJobID) this.walkSeenJobID = jobID;
	if (!next.active && jobID === 0 && this.walk.active && (this.walk.job_id ?? 0) > 0) return;
    if (next.active && jobID > 0 && jobID <= this.walkTerminalJobID) return;
	if (
	  next.active && this.walk.active && jobID > 0 && jobID === this.walk.job_id &&
	  (next.revision ?? 0) < (this.walk.revision ?? 0)
	) return;
    if (
      next.active && this.walk.active && jobID > 0 && jobID === this.walk.job_id &&
      (next.current < this.walk.current || (this.walk.state === "stopping" && next.state === "running"))
    ) return;
    if (!next.active && jobID > 0) {
      this.walkTerminalJobID = Math.max(this.walkTerminalJobID, jobID);
    }
    this.walk = next;
    this.renderWalkControl(next);
    const completed = next.reason_code === WALK_COMPLETED_CODE || (next.reason_code === undefined && next.reason === "completed");
    // The status line is this walk's while it shows its progress (or nothing:
    // a reload may have blanked it) and the message is the same job's.
    const shown = this.statusText.textContent ?? "";
    const ours = this.walkStatus !== "" && (shown === this.walkStatus || shown === "") &&
      (jobID === 0 || this.walkStatusJob === 0 || jobID === this.walkStatusJob);
    if (next.active) {
      if (ours) {
        this.setStatus(this.walkStatusLine(next));
        this.walkStatus = this.statusText.textContent ?? "";
      }
      return;
    }
    const note = this.walkStatusNote ? ` · ${this.walkStatusNote}` : "";
    if (next.reason && !completed) {
      this.setStatus(ours ? this.i18n.t('routeToEnded', { room: this.walkStatusRoom, reason: next.reason }) + note : next.reason);
    } else if (ours) {
      this.setStatus(this.i18n.t('routeToArrived', { room: this.walkStatusRoom }) + note, { autoHide: true });
    }
    this.walkStatus = "";
    this.walkStatusNote = "";
    this.walkStatusRoom = "";
    this.walkStatusJob = 0;
  }

  // The status line of the walk this pane started: where it is (the hop in
  // flight of the total), a pause — before a hazard, with the step that would
  // enter it — or a stop in progress, and the route's conditional-trap note.
  private walkStatusLine(next: MapWalkState): string {
    const room = this.walkStatusRoom;
    const total = next.total;
    let text: string;
    if (next.state === "paused") {
      text = next.ahead
        ? this.i18n.t('routeToPausedHazard', { room, current: next.current, total, step: next.ahead.step })
        : this.i18n.t('routeToPaused', { room, current: next.current, total });
    } else if (next.state === "stopping") {
      text = this.i18n.t('routeToStopping', { room, current: next.current, total });
    } else {
      text = this.i18n.t('routeToProgress', { room, current: total > 0 ? Math.min(next.current + 1, total) : 0, total });
    }
    return this.walkStatusNote ? `${text} · ${this.walkStatusNote}` : text;
  }

  private renderWalkControl(next: MapWalkState, useSnapshotReason = true): void {
    this.renderWalkAhead(next);
    this.walkProgress.hidden = !next.active;
    this.walkStopButton.hidden = !next.active;
    this.walkResumeButton.hidden = !next.active || next.state !== "paused";
    this.walkResumeButton.disabled = !next.can_resume;
    this.walkStopButton.disabled = !next.active || next.state === "stopping";
    if (!next.active) {
      this.walkProgress.textContent = "";
      this.walkProgress.removeAttribute("title");
      return;
    }
    const hop = next.total > 0 ? Math.min(next.current + 1, next.total) : 0;
    let label: string;
    if (next.state === "paused") {
      const reason = useSnapshotReason ? next.reason ?? this.i18n.t('paused') : this.i18n.t('paused');
      label = this.i18n.t('walkFailed', { current: next.current, total: next.total, reason });
    } else if (next.state === "waiting_open") {
      label = this.i18n.t('walkWaitingOpen', { current: hop, total: next.total });
    } else {
      label = next.state === "stopping"
        ? this.i18n.t('walkStopping', { current: next.current, total: next.total })
        : this.i18n.t('walkGeneric', { current: hop, total: next.total });
    }
    this.setWalkProgressLabel(label);
    this.walkProgress.title = label;
  }

  // The toolbar counter on a narrow bar: the words around the first "N/M"
  // shrink (the reason first, then the word) and the count never does.
  private setWalkProgressLabel(label: string): void {
    const m = /\d+\/\d+/.exec(label);
    if (!m) {
      this.walkProgress.textContent = label;
      return;
    }
    const part = (text: string, cls: string): HTMLElement => {
      const span = document.createElement("span");
      span.className = cls;
      span.textContent = text;
      return span;
    };
    const before = label.slice(0, m.index);
    const after = label.slice(m.index + m[0].length);
    this.walkProgress.replaceChildren(
      ...(before ? [part(before, "map-pane__walk-progress-word")] : []),
      part(m[0], "map-pane__walk-progress-count"),
      ...(after ? [part(after, "map-pane__walk-progress-rest")] : []),
    );
  }

  // A walk paused before a hazard: the cell ahead, its hazard and the
  // player's strategy there, with the walk's own Continue and Stop.
  // A walk paused before a hazard: every hazard cell of the next move, or —
  // when they were cleared meanwhile (ahead gone, still paused) — that the way
  // is clear, with Continue and Stop either way.
  private renderWalkAhead(next: MapWalkState): void {
    const paused = next.active && next.state === "paused";
    const ahead = paused ? next.ahead : undefined;
    const cleared = paused && !ahead && next.reason_code === WALK_HAZARD_CLEARED_CODE;
    this.walkAheadBox.hidden = !ahead && !cleared;
    this.walkAheadBox.classList.toggle("is-cleared", cleared);
    if (!ahead && !cleared) {
      this.walkAheadText.replaceChildren();
      this.walkAheadAnnounced = "";
      this.walkAheadAnnounce.textContent = "";
      return;
    }
    const spoken: string[] = [];
    const row = (text: string, cls: string): HTMLElement => {
      const div = document.createElement("div");
      div.className = cls;
      div.textContent = text;
      spoken.push(text);
      return div;
    };
    let key: string;
    if (ahead) {
      const lines = walkAheadLines(ahead, next.total, this.i18n);
      this.walkAheadText.replaceChildren(
        row(lines.title, "map-pane__walk-ahead-title"),
        ...lines.cells.map((cell) => {
          const box = document.createElement("div");
          box.className = "map-pane__walk-ahead-cell";
          box.append(
            row(cell.place, "map-pane__walk-ahead-place"),
            row(cell.hazard, "map-pane__walk-ahead-hazard"),
            row(cell.strategy, "map-pane__walk-ahead-strategy"),
          );
          return box;
        }),
        row(lines.hint, "map-pane__walk-ahead-hint"),
      );
      key = `${next.job_id ?? ""}:${ahead.step}:${aheadCells(ahead).map((c) => `${c.zone}/${cellKey(c)}`).join(";")}`;
    } else {
      this.walkAheadText.replaceChildren(
        row(this.i18n.t('walkAheadClearedTitle', { step: Math.min(next.current + 1, next.total), total: next.total }), "map-pane__walk-ahead-title"),
        row(this.i18n.t('walkAheadCleared'), "map-pane__walk-ahead-hint"),
      );
      key = `${next.job_id ?? ""}:${next.current}:cleared`;
    }
    if (key !== this.walkAheadAnnounced) {
      this.walkAheadAnnounced = key;
      this.walkAheadAnnounce.textContent = spoken.join(" ");
    }
    this.walkAheadResume.disabled = !next.can_resume;
    this.walkAheadStop.disabled = next.state === "stopping";
  }

  private async cancelMapWalk(): Promise<void> {
    if (this.config.sessionID == null || !this.walk.active) return;
    try {
      const res = await fetchWithToken(
        `/api/sessions/${this.config.sessionID}/map-walk/cancel`,
        { method: "POST" },
      );
      if (!res.ok) throw new Error(await res.text());
      this.onMapWalk(normalizeWalkState(await res.json()));
    } catch (err) {
      this.setStatus(
        this.i18n.t('stopFailed', { error: err instanceof Error ? err.message : String(err) }),
      );
    }
  }

  private async resumeMapWalk(): Promise<void> {
    if (this.config.sessionID == null || !this.walk.active || this.walk.state !== "paused" || !this.walk.can_resume) return;
    try {
      const res = await fetchWithToken(
        `/api/sessions/${this.config.sessionID}/map-walk/resume`,
        { method: "POST" },
      );
      if (!res.ok) throw new Error(await res.text());
      this.onMapWalk(normalizeWalkState(await res.json()));
    } catch (err) {
      this.setStatus(this.i18n.t('continueFailed', { error: err instanceof Error ? err.message : String(err) }));
    }
  }

  // Recompute the candidate (ghost) cell from the current position + the rooms
  // loaded for the displayed zone. Called after every position/zone/live-room
  // change; setGhost no-ops when nothing actually changed.
  // positionLostWithLiveRoom: the tracker has no trustworthy position (invalid or
  // red) while the parser holds a recordable live room — the case a portal into
  // an unmapped area leaves on a map set that already has zones.
  private positionLostWithLiveRoom(): boolean {
    const pos = this.lastPosition;
    const live = this.liveRoom;
    return (!pos || !pos.valid || pos.confidence === "red") &&
      !!live && !!live.hint && !live.brief && !live.noColumn;
  }

  // lostOffersShown: the lost-position offers apply now (the banner, and
  // «Record the live room here» on an empty cell): a session on a map set
  // with zones, a format that offers them, the position lost with a live
  // room, and no recording conflict waiting.
  private lostOffersShown(): boolean {
    return this.config.sessionID != null && this.mapSetID != null && this.lostOffersAllowed() &&
      this.zoneNames.length > 0 && this.positionLostWithLiveRoom() &&
      this.recordingState.mode !== "conflict";
  }

  private refreshLostPanel(): void {
    if (!this.lostState) return;
    const show = this.lostOffersShown();
    if (show) {
      const text = this.i18n.t('lostHere', { room: this.liveRoom?.hint ?? "" });
      if (this.lostStateText.textContent !== text) this.lostStateText.textContent = text;
    }
    this.lostState.hidden = !show;
    // A conflict started or the position came back: the lost-only menu of a
    // far cell has nothing left to offer.
    if (!show && this.lostCellMenu && this.cellMenu === this.lostCellMenu) this.closeCellMenu();
  }

  // anchorAndRecord puts the player on an unmapped cell they chose and records
  // the live room there: the same two steps as «Я здесь» on that cell followed by
  // «Записать комнату», for a position the tracker lost.
  private async anchorAndRecord(cell: { z: string; x: number; y: number; l: number }): Promise<boolean> {
    if (this.config.sessionID == null) return false;
    const res = await fetchWithToken(`/api/sessions/${this.config.sessionID}/map-anchor`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ zone: cell.z, x: cell.x, y: cell.y, l: cell.l }),
    });
    if (!res.ok) throw new Error(await res.text());
    const data: { ok?: boolean; reason?: string } = await res.json();
    if (!data.ok) throw new Error(data.reason ?? "?");
    await this.recordRoom(cell);
    return true;
  }

  private async newZoneHere(): Promise<void> {
    const { value: zone, error } = canonicalZoneName(this.lostZoneInput.value, this.i18n);
    if (error) {
      this.setStatus(this.i18n.t('newZoneFailed', { error }));
      return;
    }
    if (this.zoneNames.includes(zone)) {
      this.setStatus(this.i18n.t('newZoneExists', { zone }), { sticky: true });
      return;
    }
    this.lostButton.disabled = true;
    try {
      if (await this.anchorAndRecord({ z: zone, x: 0, y: 0, l: 0 })) this.lostState.hidden = true;
    } catch (err) {
      this.setStatus(this.i18n.t('newZoneFailed', { error: err instanceof Error ? err.message : String(err) }), { sticky: true });
    } finally {
      this.lostButton.disabled = false;
    }
  }

  private refreshGhost(): void {
    this.refreshLostPanel();
    this.renderer.setGhost(this.ghostForState());
    // The new-exit highlight reads the same position + cached zone rooms.
    this.refreshNewExit();
    // The record button reads the same three inputs (position, live room, the
    // zone's rooms), so it is refreshed from the same place — otherwise it would
    // need its own call at every one of these sites and would drift stale.
    this.updateRecordButton();
  }

  // A newly opened exit: the player's mapped cell prints a direction it does not
  // store. Canvas stub (in the player's zone only) plus one short hint, both
  // display-only — nothing here writes to the map; the cell menu's "update cell
  // from live state" remains the way to record it. Read from the player's own
  // zone cache, so the hint still tells a player browsing another zone.
  private currentNewExit(): { x: number; y: number; l: number; dirs: string[] } | null {
    const pos = this.lastPosition;
    const rooms = pos?.valid ? this.zoneCache.get(pos.zone) : undefined;
    return pos && rooms ? newExitCandidate(pos, pos.zone, rooms) : null;
  }

  private refreshNewExit(): void {
    const pos = this.lastPosition;
    const cand = this.currentNewExit();
    this.renderer.setNewExits(cand && pos ? { zone: pos.zone, ...cand } : null);
    const text = cand ? newExitHintText(cand.dirs, this.i18n) : "";
    if (this.newExitText.textContent !== text) this.newExitText.textContent = text;
    const title = cand ? this.i18n.t('newExitTitle') : "";
    if (this.newExitIcon.title !== title) this.newExitIcon.title = title;
    this.newExitHint.hidden = !cand;
  }

  private ghostForState(): {
    x: number;
    y: number;
    l: number;
    color: string;
    label?: string;
  } | null {
    // Before the zone's rooms are loaded EVERY coord looks unoccupied, which
    // would flash a candidate outline over a real room. Only decide once we
    // actually have the zone's data.
    const rooms = this.zoneCache.get(this.currentZone);
    if (!rooms) return null;
    const cand = ghostCandidate(this.lastPosition, this.currentZone, rooms);
    if (!cand) return null;
    const pos = this.lastPosition!;
    return {
      x: cand.x,
      y: cand.y,
      l: cand.l,
      color: CONF_COLOR[pos.confidence] ?? CONF_COLOR.red,
      label: this.liveRoom?.hint || undefined,
    };
  }

  // Whether a room already occupies the cell the player stands in. Tri-state:
  // null when we cannot know yet (no position, or that zone is not fetched — the
  // player may well be in a zone other than the one on screen). Only the button's
  // wording depends on it, never on whether the write is allowed.
  private currentCellExists(): boolean | null {
    const pos = this.lastPosition;
    if (!pos?.valid) return null;
    const rooms = this.zoneCache.get(pos.zone);
    if (!rooms) return null;
    return rooms.some((r) => r.x === pos.x && r.y === pos.y && r.l === pos.l);
  }

  // Re-derive the top-bar record button from the current tracker/live state. The
  // button stays VISIBLE at all times and goes disabled with the reason in its
  // tooltip: in a new location the operator needs to see that recording exists
  // and why it is not available right now, not to find out by clicking.
  private updateRecordButton(): void {
    const st = recordButtonState(
      this.lastPosition,
      this.liveRoom,
      this.currentCellExists(),
      this.i18n,
    );
    this.recordButton.textContent = st.label;
    this.recordButton.disabled = !st.enabled;
    this.recordButton.title = st.title;
  }

  private async onRecordClick(): Promise<void> {
    // Re-derive at click time rather than trusting the last paint: a room_position
    // could have landed between the repaint and the click.
    const st = recordButtonState(
      this.lastPosition,
      this.liveRoom,
      this.currentCellExists(),
      this.i18n,
    );
    if (!st.enabled || !st.cell) {
      this.setStatus(st.title, { sticky: true });
      this.updateRecordButton();
      return;
    }
    await this.recordRoom(st.cell);
  }

  private updateConfidence(pos: PlayerPosition): void {
    const glyph = CONF_GLYPH[pos.confidence] ?? "⚪";
    const pending = pos.pendingMoves > 0 ? ` +${pos.pendingMoves}` : "";
    this.confidenceBadge.textContent = glyph + pending;
    const confidence = {
      green: this.i18n.t('confidenceGreen'),
      yellow: this.i18n.t('confidenceYellow'),
      red: this.i18n.t('confidenceRed'),
    }[pos.confidence] ?? pos.confidence;
    let title = this.i18n.t('confidence', { confidence });
    if (pos.pendingMoves > 0)
      title += ` · ${this.i18n.plural('unconfirmedMove', pos.pendingMoves)}`;
    if (pos.reason) title += ` · ${pos.reason}`;
    if (pos.isDT) title += ` · ${this.i18n.t('tipDeathTrap')}`;
    if (pos.pipe) title += ` · ${this.i18n.t('corridor')}`;
    this.confidenceBadge.title = title;
  }

  private async applyPosition(
    pos: PlayerPosition,
    follow: boolean,
    signal?: AbortSignal,
  ): Promise<void> {
    if (!pos.valid) return;
    // Switch zone if the player left the currently displayed one and we're
    // following (or no zone is shown yet).
    if (this.zoneNames.includes(pos.zone)) this.pendingFollowZone = null;
    if (
      pos.zone &&
      pos.zone !== this.currentZone &&
      (follow || !this.currentZone)
    ) {
      if (this.zoneNames.includes(pos.zone)) {
        await this.showZone(pos.zone, { resetView: false }, this.nextLoadGeneration(), signal);
      } else if (follow && this.mapSetID != null && this.zoneListSetID === this.mapSetID && this.zoneNames.length > 0) {
        // A zone the list does not know yet: just created («New zone here»,
        // a kxwt area). The rooms_changed of its first room refreshes the list;
        // loadMapSet then shows it.
        this.pendingFollowZone = pos.zone;
      } else if (this.mapSetID != null && this.zoneListSetID === this.mapSetID && this.zoneNames.length === 0) {
        // An empty set: the anchored zone has no rooms yet, but the player's
        // cell must still be shown so Record room can be reached from it.
        // While the set's zone list is still loading nothing is known yet;
        // loadMapSet applies this position once the list lands.
        this.startState.hidden = true;
        await this.showZone(pos.zone, { resetView: true }, this.nextLoadGeneration(), signal);
      }
    }
    if (pos.zone === this.currentZone) {
      this.placeMarker(pos);
      if (follow) this.renderer.centerOn(pos.x, pos.y, pos.l);
    }
  }

  private placeMarker(pos: PlayerPosition): void {
    const color = CONF_COLOR[pos.confidence] ?? CONF_COLOR.red;
    this.renderer.setMarker({ x: pos.x, y: pos.y, l: pos.l, color });
    // Reflect the floor in the stack highlight if the marker floor is active.
    [...this.floorStack.children].forEach((b) =>
      (b as HTMLElement).classList.toggle(
        "on",
        (b as HTMLElement).textContent === String(this.renderer.level),
      ),
    );
  }

  // --- seam jumps --------------------------------------------------------

  private async jumpSeam(
    seam: SeamTarget,
    _room: SlimRoom,
  ): Promise<void> {
    if (!seam.passable || seam.to == null) {
      this.setStatus(!seam.passable ? this.i18n.t('seamBlocked') : this.i18n.t('seamUnresolved'));
      return;
    }
    const target = findZoneName(seam.to.zone, this.zoneNames);
    if (!target) {
      this.setStatus(this.i18n.t('seamZoneMissing', { zone: seam.to.zone }));
      return;
    }
    const generation = this.nextLoadGeneration();
    const mapSetID = this.mapSetID;
    const rooms = await this.showZone(target, { resetView: true }, generation);
    if (
      rooms === null ||
      !this.isCurrentLoad(generation, mapSetID) ||
      this.currentZone !== target
    ) return;
    const hit = resolveSeamTarget(seam, rooms);
    if (hit) {
      this.renderer.centerOn(hit.x, hit.y, hit.l);
    }
    this.setStatus(this.i18n.t('seamJumped', { zone: target }));
  }

  // Cross-zone grid contacts stay grid edges in the map model. They get their
  // own navigation action here instead of being normalized into a seam/portal:
  // the endpoint is an exact zone + coordinate carried by SlimRoom.xz, and the
  // edge remains directed (the reverse direction is a separate contact).
  private async jumpGrid(
    contact: SlimCrossZoneGrid,
    _room: SlimRoom,
  ): Promise<void> {
    if (!contact.p) {
      this.setStatus(this.i18n.t('gridBlocked'));
      return;
    }
    const target = this.exactGridTargetZone(contact.z);
    if (!target) {
      this.setStatus(this.i18n.t('gridZoneMissing', { zone: contact.z }));
      return;
    }
    const generation = this.nextLoadGeneration();
    const mapSetID = this.mapSetID;
    const rooms = await this.showZone(target, { resetView: true }, generation);
    if (
      rooms === null ||
      !this.isCurrentLoad(generation, mapSetID) ||
      this.currentZone !== target
    ) return;
    // Do not infer a destination from the direction or from a same-coordinate
    // room in another zone. The cross-zone edge carries the exact endpoint, so
    // navigation succeeds only when that exact room is present in the fetched
    // target zone.
    const hit = rooms.find((candidate) =>
      candidate.z === target &&
      candidate.x === contact.x &&
      candidate.y === contact.y &&
      candidate.l === contact.l,
    );
    if (!hit) {
      this.setStatus(
        this.i18n.t('gridRoomMissing', { zone: `${contact.z} (${contact.x},${contact.y},${contact.l})` }),
      );
      return;
    }
    this.renderer.centerOn(hit.x, hit.y, hit.l);
    this.setStatus(this.i18n.t('gridJumped', { zone: target }));
  }

  // Unlike a legacy seam selector, XZ already carries the authoritative target
  // namespace. Only Unicode composition may differ; partial-name fallback would
  // allow a corrupt "Тал" endpoint to open an unrelated "Тальмур" zone.
  private exactGridTargetZone(zone: string): string | null {
    if (zone === "") return null;
    const normalized = zone.normalize("NFC");
    return this.zoneNames.find((candidate) =>
      candidate.normalize("NFC") === normalized
    ) ?? null;
  }

  // --- cell context menu -------------------------------------------------

  // Open the per-cell context menu at the click position. The menu is built from
  // the live tracker position (confidence header + yellow exit-diff) plus the
  // clicked cell (route / anchor). Only one menu is open at a time.
  // `room` is null for the CANDIDATE (ghost) cell — a coord with no room in the
  // map yet — in which case only the record + undo actions make sense.
  private openCellMenu(
    cell: { z: string; x: number; y: number; l: number },
    room: SlimRoom | null,
    clientX: number,
    clientY: number,
    opts: { empty?: boolean; lostOnly?: boolean } = {},
  ): void {
    this.closeCellMenu();
    const pos = this.lastPosition;
    const emptyCell = opts.empty === true && room === null;
    if (emptyCell && opts.lostOnly) {
      this.openLostCellMenu(cell, clientX, clientY);
      return;
    }
    const dtMarked = this.renderer.isDeathTrapMarked(cell);

    const menu = document.createElement("div");
    menu.className = "map-cell-menu";
    menu.setAttribute("role", "menu");

    // 1) Status header: confidence + reason, plus a yellow exit-diff + update.
    const header = document.createElement("div");
    header.className = "map-cell-menu__header";
    header.textContent = statusHeaderText(pos, this.i18n);
    menu.appendChild(header);

    if (hasExitDiff(pos)) {
      const diff = document.createElement("div");
      diff.className = "map-cell-menu__diff";
      diff.textContent = formatExitDiff(pos, this.i18n);
      menu.appendChild(diff);
      const updateBtn = this.menuButton(
        this.i18n.t('updateCellLive'),
        () => void this.patchCellFromLive(pos!),
      );
      updateBtn.classList.add("map-cell-menu__update");
      menu.appendChild(updateBtn);
    }

    // A newly opened exit on the player's own cell, on any confidence: write just
    // those directions into the cell's exits (the same patch endpoint, add only).
    const newExit = pos && isCurrentCell(pos, cell) ? this.currentNewExit() : null;
    if (newExit && pos) {
      const addBtn = this.menuButton(
        newExitAddLabel(newExit.dirs, this.i18n),
        () => void this.addNewExitIfStillCurrent(cell, newExit.dirs),
      );
      addBtn.classList.add("map-cell-menu__update");
      menu.appendChild(addBtn);
    }

    if (room) {
      this.appendSeamItems(menu, room);
      this.appendGridItems(menu, room);
      const portal = this.menuButton(this.i18n.t('addPortal'), () =>
        this.openPortalMenu(room, null, clientX, clientY),
      );
      portal.classList.add("map-cell-menu__portal-add");
      portal.title = this.i18n.t('addPortalTitle');
      menu.appendChild(portal);
      if (!room.p) {
        const addRoom = this.menuButton(this.i18n.t('addRoom'), () => this.openAddRoomDialog(room));
        addRoom.classList.add("map-cell-menu__add-room");
        addRoom.title = this.i18n.t('addRoomTitle');
        menu.appendChild(addRoom);
        menu.appendChild(this.stretchMenuItem(room));
      }
      const knowledge = this.menuButton(this.i18n.t('knowledge'), () => this.openKnowledge(cell, room));
      knowledge.classList.add("map-cell-menu__knowledge");
      menu.appendChild(knowledge);
      this.appendBookmarkItems(menu, cell, room);
      this.appendRoomProperties(menu, room);
    }

    // 2) «Записать комнату» — the human autorecord. One action, two labels:
    // create the cell (ghost) or refresh an existing one from the live text.
    const rec = recordAction(pos, this.liveRoom, cell, room !== null, this.i18n);
    // HARD INVARIANT: never offer a clickable write we cannot show the operator
    // first. recordAction already refuses a missing/blank live room, but tying
    // the button to the PREVIEW itself makes "no preview => no record" structural
    // rather than two conditions that could drift apart.
    const preview = recordPreview(this.liveRoom, room);
    const recEnabled = rec.enabled && preview !== null;
    const recReason =
      rec.reason ||
      (preview === null
        ? this.i18n.t('noPreview')
        : "");
    // Confirm-before-you-write: show the live name + the exits that will be
    // recorded, and for an update the diff against what the cell holds now.
    // Surplus exits are what can fabricate edges into unrelated neighbours, so
    // they must be visible BEFORE the click, not discovered via a bad route.
    if (recEnabled) {
      const pv = preview;
      if (pv) {
        const box = document.createElement("div");
        box.className = "map-cell-menu__preview";
        const lines = [this.i18n.t('previewRoom', { room: pv.hint })];
        lines.push(this.i18n.t('previewExits', { exits: pv.exits.join(' ') || this.i18n.t('none') }));
        const diff: string[] = [];
        if (pv.added.length > 0) diff.push(`+${pv.added.join("+")}`);
        if (pv.removed.length > 0) diff.push(`−${pv.removed.join("−")}`);
        if (diff.length > 0) lines.push(this.i18n.t('previewChanges', { changes: diff.join(' / ') }));
        box.textContent = lines.join("\n");
        menu.appendChild(box);
      }
    }
    // Lost (a portal into an unmapped area): an empty cell of a zone may be
    // where the live room belongs. Anchor there and record it in one action.
    if (emptyCell && this.lostOffersShown()) menu.appendChild(this.recordLiveHereButton(cell));
    // An empty neighbour is not where the player stands: nothing to record.
    if (!emptyCell) {
      const recordBtn = this.menuButton(
        rec.label,
        () => void this.recordRoom(cell),
      );
      recordBtn.classList.add("map-cell-menu__record");
      if (!recEnabled) {
        recordBtn.disabled = true;
        recordBtn.title = recReason;
      }
      menu.appendChild(recordBtn);
    }

    // Death-trap mark: on a room, on the candidate cell and on an empty cell.
    this.appendDeathTrapItem(menu, cell, room, dtMarked);
    this.appendDeathTrapConditionEditor(menu, cell, room, dtMarked);
    // Room knowledge on an empty coordinate, where the death-trap mark is:
    // the notes tab only (and a bookmark left by a deleted room, to remove).
    if (emptyCell) {
      const knowledge = this.menuButton(this.i18n.t('knowledge'), () => this.openKnowledge(cell, null));
      knowledge.classList.add("map-cell-menu__knowledge");
      menu.appendChild(knowledge);
      this.appendBookmarkItems(menu, cell, null);
    }

    // 3) "Идти сюда" — insert into chat OR send to server. A candidate cell has
    // no room in the map, so there is nothing to route to yet. A marked empty
    // cell keeps the route items: the server refuses a death-trap target and
    // the pane shows why, instead of the action silently missing.
    if (room) {
      this.appendRouteItems(menu, cell, room, pos);
    } else if (emptyCell && dtMarked) {
      this.appendRouteItems(menu, cell, { h: this.i18n.t('deathTrapCell') }, pos);
    }

    // 4) Hand-drawn VERTICAL marks (U/D). The boundary popup cannot reach these:
    // a floor plan has no boundary between a cell and the cell above it, so a U/D
    // mark is drawn only as a corner badge. It still has to be REMOVABLE — a mark
    // that cannot be taken back from the UI is a trap — so the cell menu lists
    // whatever is on those two faces and offers to clear it. Making U/D marks with
    // the mouse is a separate surface and is NOT here (MCP does it today).
    if (room) {
      this.appendVerticalMarkItems(menu, cell, room);
    }

    // 5) «Я здесь» + undo. Anchoring needs a real room; undo is always offered
    // (this surface is experimental — every write must be reversible from here).
    if (room) {
      const anchorBtn = this.menuButton(
        this.i18n.t('anchorHere'),
        () => void this.anchorHere(room),
      );
      anchorBtn.classList.add("map-cell-menu__anchor");
      menu.appendChild(anchorBtn);
    }
    const undoBtn = this.menuButton(
      this.i18n.t('undo'),
      () => void this.undoMapWrite(),
    );
    undoBtn.classList.add("map-cell-menu__undo");
    menu.appendChild(undoBtn);

    this.placeCellMenu(menu, clientX, clientY);
    this.armMenuDismissal(menu);
  }

  // The add-room and shift dialogs belong to the zone, floor, map set and
  // language they were opened in: any of them changing closes them (like the
  // zone dialogs), without taking the focus back to a menu that is gone.
  private closeMapEditDialogs(): void {
    this.addRoomDialog?.close(false);
    this.shiftDialog?.close(false);
  }

  // «Добавить комнату…»: the dialog (addRoom.ts) previews the cells on the
  // canvas; the write's rooms_changed broadcast redraws every open pane.
  private openAddRoomDialog(room: SlimRoom): void {
    if (this.config.sessionID == null) {
      this.setStatus(this.i18n.t('addRoomNoSession'));
      return;
    }
    this.closeMapEditDialogs();
    const zone = room.z;
    const dialog = new AddRoomDialog({
      host: this.root,
      i18n: this.i18n,
      sessionID: this.config.sessionID,
      source: room,
      roomAt: (cell) => (this.currentZone === zone ? this.renderer.findRoom(cell.x, cell.y, cell.l) : undefined),
      onPreview: (line, dir, blocked) =>
        this.renderer.setAddRoomPreview(line ? { zone, dir, pipes: line.pipes, target: line.target, blocked } : null),
      onAdded: (_result, line) => this.setStatus(addRoomDoneText(line, this.i18n), { sticky: true }),
      onClose: () => {
        if (this.addRoomDialog === dialog) this.addRoomDialog = null;
      },
    });
    this.addRoomDialog = dialog;
    void dialog.open();
  }

  // «Удлинить проход…»: offered for the room's N/S/E/W passages into a
  // neighbouring room; disabled, with the reason, when it has none.
  private stretchMenuItem(room: SlimRoom): HTMLButtonElement {
    const zone = room.z;
    const dirs = passageDirections(room, (c) => (this.currentZone === zone ? this.renderer.findRoom(c.x, c.y, c.l) : undefined));
    const item = this.menuButton(this.i18n.t('stretchPassage'), () => this.openShiftDialog(zone, { kind: "passage", from: room }, dirs));
    item.classList.add("map-cell-menu__stretch");
    item.title = dirs.length > 0 ? this.i18n.t('stretchPassageTitle') : this.i18n.t('stretchNoPassage');
    item.disabled = dirs.length === 0 || this.config.sessionID == null;
    return item;
  }

  // «Сдвинуть…» in the zone manager: the selected rooms of the current zone.
  private openShiftSelection(): void {
    if (!this.currentZone || this.selectedCoords.length === 0) return;
    this.closeManagerPopover(false);
    this.openShiftDialog(this.currentZone, { kind: "selection", rooms: [...this.selectedCoords] }, SHIFT_DIRS);
  }

  // The shift dialog (stretch.ts) previews on the canvas; the write's
  // rooms_changed broadcast redraws every open pane, this one included.
  private openShiftDialog(zone: string, target: ShiftTarget, directions: readonly string[]): void {
    if (this.config.sessionID == null) return;
    this.closeMapEditDialogs();
    const dialog = new ShiftDialog({
      host: this.root,
      i18n: this.i18n,
      sessionID: this.config.sessionID,
      zone,
      target,
      directions,
      level: this.renderer.level,
      onPreview: (cells) => this.renderer.setShiftPreview(cells),
      onShifted: (plan) => {
        if (target.kind === "selection") this.exitSelectionMode();
        this.setStatus(shiftDoneText(plan, this.i18n), { sticky: true });
      },
      onClose: () => {
        if (this.shiftDialog === dialog) this.shiftDialog = null;
      },
    });
    this.shiftDialog = dialog;
    void dialog.open();
  }

  // «Record the live room here»: anchor on the empty cell and record the live
  // room there, for a position the tracker lost.
  private recordLiveHereButton(cell: { z: string; x: number; y: number; l: number }): HTMLButtonElement {
    const here = this.menuButton(this.i18n.t('recordLiveHere'), () => {
      this.closeCellMenu();
      void this.anchorAndRecord(cell).catch((err) =>
        this.setStatus(this.i18n.t('recordError', { error: err instanceof Error ? err.message : String(err) }), { sticky: true }));
    });
    here.classList.add("map-cell-menu__record-here");
    here.title = this.i18n.t('recordLiveHereTitle', { room: this.liveRoom?.hint ?? "" });
    return here;
  }

  // The menu of a far empty cell that only the lost offer opens: the status
  // header, «Record the live room here» and Undo.
  private openLostCellMenu(cell: { z: string; x: number; y: number; l: number }, clientX: number, clientY: number): void {
    const menu = document.createElement("div");
    menu.className = "map-cell-menu";
    menu.setAttribute("role", "menu");
    const header = document.createElement("div");
    header.className = "map-cell-menu__header";
    header.textContent = statusHeaderText(this.lastPosition, this.i18n);
    menu.appendChild(header);
    menu.appendChild(this.recordLiveHereButton(cell));
    const undoBtn = this.menuButton(this.i18n.t('undo'), () => void this.undoMapWrite());
    undoBtn.classList.add("map-cell-menu__undo");
    menu.appendChild(undoBtn);
    this.placeCellMenu(menu, clientX, clientY);
    this.armMenuDismissal(menu);
    this.lostCellMenu = menu;
  }

  // Cross-zone transitions are direct room-menu actions. The menu already has a
  // pane-relative max height, so every valid seam remains reachable by keyboard.
  private appendRoomProperties(menu: HTMLElement, room: SlimRoom): void {
    const details = document.createElement("details");
    details.className = "map-cell-menu__room-properties";
    const summary = document.createElement("summary");
    summary.textContent = this.i18n.t('roomProperties');
    details.appendChild(summary);
    this.appendMutableExitEditor(details, room);

    const help = document.createElement("p");
    help.className = "map-cell-menu__delete-help";
    help.textContent = this.i18n.t('deleteRoomHelp');
    details.appendChild(help);
    const deleteButton = this.menuButton(this.i18n.t('deleteRoom'), () => void this.deleteRoom(room));
    deleteButton.classList.add("map-cell-menu__delete-room");
    const pos = this.lastPosition;
    if (pos?.valid && pos.zone === room.z && pos.x === room.x && pos.y === room.y && pos.l === room.l) {
      deleteButton.disabled = true;
      deleteButton.title = this.i18n.t('deleteCurrentRoom');
    }
    details.appendChild(deleteButton);
    menu.appendChild(details);
  }

  private appendMutableExitEditor(menu: HTMLElement, room: SlimRoom): void {
    const details = document.createElement("details");
    details.className = "map-cell-menu__mutable-exits";
    const summary = document.createElement("summary");
    summary.textContent = this.i18n.t('mutableExits');
    details.appendChild(summary);
    const help = document.createElement("p");
    help.textContent = this.i18n.t('mutableExitsHelp');
    details.appendChild(help);
    const selected = new Set(room.me ?? []);
    const inputs: HTMLInputElement[] = [];
    const choices = document.createElement("div");
    choices.className = "map-cell-menu__mutable-choices";
    // Diagonals are offered only on a room that has one (a mud with diagonal
    // steps): a six-direction map keeps its six choices.
    const diagonals = ["NE", "NW", "SE", "SW"];
    const hasDiagonal = diagonals.some((d) => room.e.includes(d) || selected.has(d) || room.g.includes(d) || (room.co ?? []).some((c) => c.dir === d));
    for (const dir of hasDiagonal ? ["N", "S", "E", "W", "U", "D", ...diagonals] : ["N", "S", "E", "W", "U", "D"]) {
      const label = document.createElement("label");
      const input = document.createElement("input");
      input.type = "checkbox";
      input.value = dir;
      input.checked = selected.has(dir);
      label.append(input, ` ${dir} · ${dirName(dir, this.i18n)}`);
      choices.appendChild(label);
      inputs.push(input);
    }
    details.appendChild(choices);
    const save = document.createElement("button");
    save.type = "button";
    save.className = "map-cell-menu__item map-cell-menu__mutable-save";
    save.textContent = this.i18n.t('saveMutableExits');
    save.addEventListener("click", () => {
      save.disabled = true;
      void this.saveMutableExits(room, inputs.filter((input) => input.checked).map((input) => input.value));
    });
    details.appendChild(save);
    menu.appendChild(details);
  }

  // «Пометить смертельной ловушкой» / «Снять пометку ловушки». A native is_dt
  // room comes from the map data and has no annotation to take back.
  private appendDeathTrapItem(
    menu: HTMLElement,
    cell: { z: string; x: number; y: number; l: number },
    room: SlimRoom | null,
    marked: boolean,
  ): void {
    if (!marked && room?.s) return;
    const btn = this.menuButton(
      this.i18n.t(marked ? 'unmarkDeathTrap' : 'markDeathTrap'),
      () => void this.writeDeathTrapMark(cell, !marked),
    );
    btn.classList.add(marked ? "map-cell-menu__dt-unmark" : "map-cell-menu__dt-mark");
    btn.title = this.i18n.t('markDeathTrapTitle');
    if (this.config.sessionID == null) btn.disabled = true;
    menu.appendChild(btn);
  }

  private async writeDeathTrapMark(cell: { z: string; x: number; y: number; l: number }, dt: boolean): Promise<void> {
    await this.postDeathTrapCell(cell, { dt }, 'deathTrapMarkFailed');
  }

  // The safety-condition editor: "safe while <variable> = <value>" for a marked
  // cell, a native is_dt room, or a cell that can still be marked (saving marks
  // it with the condition). Plain DOM, textContent only.
  private appendDeathTrapConditionEditor(
    menu: HTMLElement,
    cell: { z: string; x: number; y: number; l: number },
    room: SlimRoom | null,
    marked: boolean,
  ): void {
    const native = room?.s === true;
    if (!marked && !native && room === null && !isNeighbourOfPlayer(this.lastPosition, cell)) return;
    const cond = this.renderer.deathTrapCondition(cell, native);
    const details = document.createElement("details");
    details.className = "map-cell-menu__dt-cond";
    const summary = document.createElement("summary");
    summary.textContent = cond ? this.i18n.t('dtCondSummarySet', { condition: dtConditionText(cond) }) : this.i18n.t('dtCondSummary');
    details.appendChild(summary);
    const help = document.createElement("p");
    help.textContent = this.i18n.t('dtCondHelp');
    details.appendChild(help);
    const field = (labelKey: 'dtCondVar' | 'dtCondValue', value: string, cls: string): HTMLInputElement => {
      const label = document.createElement("label");
      label.className = "map-cell-menu__dt-cond-field";
      const input = document.createElement("input");
      input.type = "text";
      input.className = cls;
      input.value = value;
      input.autocomplete = "off";
      input.spellcheck = false;
      label.append(this.i18n.t(labelKey), input);
      details.appendChild(label);
      return input;
    };
    const varInput = field('dtCondVar', cond?.var ?? "", "map-cell-menu__dt-cond-var");
    const valueInput = field('dtCondValue', cond?.value ?? "", "map-cell-menu__dt-cond-value");
    const error = document.createElement("p");
    error.className = "map-cell-menu__dt-cond-error";
    error.setAttribute("role", "alert");
    details.appendChild(error);
    const save = document.createElement("button");
    save.type = "button";
    save.className = "map-cell-menu__item map-cell-menu__dt-cond-save";
    save.textContent = this.i18n.t(marked || native ? 'dtCondSave' : 'dtCondMark');
    save.disabled = this.config.sessionID == null;
    save.addEventListener("click", () => {
      const name = varInput.value.trim();
      if (name === "") {
        error.textContent = this.i18n.t('dtCondVarRequired');
        varInput.focus();
        return;
      }
      this.closeCellMenu();
      const body: { dt?: boolean; condition: DTCondition } = { condition: { var: name, value: valueInput.value } };
      if (!marked && !native) body.dt = true;
      void this.postDeathTrapCell(cell, body, 'dtCondFailed');
    });
    details.appendChild(save);
    if (cond) {
      const clear = document.createElement("button");
      clear.type = "button";
      clear.className = "map-cell-menu__item map-cell-menu__dt-cond-clear";
      clear.textContent = this.i18n.t('dtCondClear');
      clear.disabled = this.config.sessionID == null;
      clear.addEventListener("click", () => {
        this.closeCellMenu();
        void this.postDeathTrapCell(cell, { condition: null }, 'dtCondFailed');
      });
      details.appendChild(clear);
    }
    menu.appendChild(details);
  }

  // POST map-cell-dt (the mark, its condition, or both) and apply the stored
  // answer to this pane at once; annotations_changed refreshes every other
  // pane and tab.
  private async postDeathTrapCell(
    cell: { z: string; x: number; y: number; l: number },
    body: { dt?: boolean; condition?: DTCondition | null },
    failKey: 'deathTrapMarkFailed' | 'dtCondFailed',
  ): Promise<void> {
    if (this.config.sessionID == null) {
      this.setStatus(this.i18n.t('noSessionUpdate'));
      return;
    }
    try {
      const res = await fetchWithToken(`/api/sessions/${this.config.sessionID}/map-cell-dt`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ zone: cell.z, x: cell.x, y: cell.y, l: cell.l, ...body }),
      });
      if (!res.ok) throw new Error(await failedResponseMessage(res));
      const data: { ok?: boolean; dt?: boolean; map_set_id?: number; reason?: string; condition?: DTCondition | null } = await res.json();
      if (!data.ok) throw new Error(data.reason ?? "?");
      if (data.map_set_id === this.mapSetID) {
        const list = (this.deathTrapCache.get(cell.z) ?? []).filter((c) => !(c.x === cell.x && c.y === cell.y && c.l === cell.l));
        const entry: DeathTrapEntry = { x: cell.x, y: cell.y, l: cell.l, dt: data.dt === true };
        if (data.condition && typeof data.condition.var === "string") entry.condition = { var: data.condition.var, value: String(data.condition.value ?? "") };
        if (entry.dt || entry.condition) list.push(entry);
        this.deathTrapCache.set(cell.z, list);
        if (cell.z === this.currentZone) this.showDeathTraps(list);
      }
      if (data.reason) this.setStatus(data.reason, { autoHide: true });
    } catch (err) {
      this.setStatus(this.i18n.t(failKey, { error: err instanceof Error ? err.message : String(err) }), { sticky: true });
    }
  }

  // Hand one zone's death-trap entries to the renderer: the marks, and the
  // conditions (orange; "safe now" with the current variables).
  private showDeathTraps(entries: DeathTrapEntry[]): void {
    this.renderer.setDeathTraps(
      entries.filter((e) => e.dt),
      entries.flatMap((e) => (e.condition ? [{ x: e.x, y: e.y, l: e.l, ...e.condition }] : [])),
    );
  }

  // The session's variables changed (the main page refetched them): a
  // conditional death trap may turn safe or deadly. Only session values count
  // — a profile default the session never set is not a value the server sees.
  setTrapVariables(vars: ReadonlyMap<string, string>): void {
    this.trapVariables = vars;
    this.renderer.setTrapVariables(vars);
  }

  // Is the condition true with the variables the pane last heard?
  private dtConditionHoldsNow(cond: DTCondition): boolean {
    return dtConditionHolds(cond, this.trapVariables);
  }

  // Fetch one zone's death-trap marks. Best-effort: without them the map still
  // draws native is_dt rooms, and the server guard does not depend on them.
  private async loadDeathTraps(zone: string, mapSetID: number | null): Promise<void> {
    if (mapSetID == null || zone === "") return;
    const request = this.deathTrapRequest.begin();
    try {
      const res = await fetchWithToken(`/api/map-sets/${mapSetID}/death-traps?zone=${encodeURIComponent(zone)}`);
      if (!res.ok || !this.deathTrapRequest.isCurrent(request)) return;
      const data: unknown = await res.json();
      if (!this.deathTrapRequest.isCurrent(request)) return;
      if (!Array.isArray(data) || this.disposed || mapSetID !== this.mapSetID) return;
      const cells: DeathTrapEntry[] = [];
      for (const item of data) {
        if (!item || typeof item !== "object") continue;
        const { x, y, l, dt, condition } = item as { x?: unknown; y?: unknown; l?: unknown; dt?: unknown; condition?: unknown };
        if (typeof x !== "number" || typeof y !== "number" || typeof l !== "number") continue;
        // An entry without dt is a mark (the shape before conditions existed).
        const entry: DeathTrapEntry = { x, y, l, dt: dt !== false };
        if (condition && typeof condition === "object") {
          const c = condition as { var?: unknown; value?: unknown };
          if (typeof c.var === "string" && c.var !== "") entry.condition = { var: c.var, value: typeof c.value === "string" ? c.value : "" };
        }
        cells.push(entry);
      }
      this.deathTrapCache.set(zone, cells);
      if (zone === this.currentZone) {
        this.showDeathTraps(cells);
        this.reconcileCellMenu();
      }
    } catch {
      // keep the last known marks
    }
  }

  // annotations_changed: a mark or room knowledge changed somewhere in this
  // set (this tab, another tab, or the agent through MCP). The zone's marks
  // and knowledge refetch; an open notes tab of that cell, the bookmark list
  // and the route card refresh in place.
  // annotations_changed arrives once per written cell, so an agent annotating a
  // zone sends dozens in a burst. Caches drop at once (a zone shown meanwhile
  // fetches fresh); the refetches — the shown zone's marks, the open notes,
  // the bookmark list, the route card — run once, ANNOTATIONS_DEBOUNCE_MS
  // after the burst (at most ANNOTATIONS_MAX_WAIT_MS after its first event).
  static readonly ANNOTATIONS_DEBOUNCE_MS = 200;
  static readonly ANNOTATIONS_MAX_WAIT_MS = 1000;

  onAnnotationsChanged(mapSetID: number, zone: string, cell?: { x: number; y: number; l: number }): void {
    if (mapSetID !== this.mapSetID) return;
    if (zone) {
      this.deathTrapCache.delete(zone);
      this.knowledgeCache.delete(zone);
    } else {
      this.deathTrapCache.clear();
      this.knowledgeCache.clear();
    }
    let pending = this.annotationsPending;
    if (!pending || pending.mapSetID !== mapSetID) {
      pending = { mapSetID, all: false, zones: new Set(), cells: new Map(), since: Date.now() };
      this.annotationsPending = pending;
    }
    if (zone) pending.zones.add(zone);
    else pending.all = true;
    if (zone && cell) pending.cells.set(`${zone}\0${cellKey(cell)}`, { zone, ...cell });
    if (this.annotationsTimer != null) window.clearTimeout(this.annotationsTimer);
    const waited = Date.now() - pending.since;
    const delay = Math.max(0, Math.min(MapPaneController.ANNOTATIONS_DEBOUNCE_MS, MapPaneController.ANNOTATIONS_MAX_WAIT_MS - waited));
    this.annotationsTimer = window.setTimeout(() => this.flushAnnotations(), delay);
  }

  private flushAnnotations(): void {
    this.annotationsTimer = null;
    const pending = this.annotationsPending;
    this.annotationsPending = null;
    if (!pending || this.disposed || pending.mapSetID !== this.mapSetID) return;
    if (pending.all || pending.zones.has(this.currentZone)) {
      void this.loadDeathTraps(this.currentZone, this.mapSetID);
      void this.loadKnowledge(this.currentZone, this.mapSetID);
    }
    for (const c of pending.cells.values()) this.knowledgeDialog.notesChanged(pending.mapSetID, c.zone, c.x, c.y, c.l);
    void this.bookmarkList?.refresh();
    if (this.routeCard) void this.loadRouteCard(this.routeCard);
  }

  // --- room knowledge on the map -----------------------------------------

  private showKnowledge(entries: ZoneKnowledgeEntry[]): void {
    this.zoneKnowledge = new Map(entries.map((e) => [cellKey(e), e]));
    this.renderer.setKnowledge(entries.map((e) => ({
      x: e.x, y: e.y, l: e.l, hazard: e.hazard !== "", info: hasNotes(e) && e.hazard === "", favorite: e.favorite,
    })));
  }

  private knowledgeAt(cell: { x: number; y: number; l: number }): ZoneKnowledgeEntry | undefined {
    return this.zoneKnowledge.get(cellKey(cell));
  }

  // Fetch one zone's knowledge. Best-effort like the death-trap marks: the
  // map works without it, it only loses the markers.
  private async loadKnowledge(zone: string, mapSetID: number | null): Promise<void> {
    if (mapSetID == null || zone === "") return;
    const request = this.knowledgeRequest.begin();
    try {
      const res = await fetchWithToken(`/api/map-sets/${mapSetID}/knowledge?zone=${encodeURIComponent(zone)}`);
      if (!res?.ok || !this.knowledgeRequest.isCurrent(request)) return;
      const entries = parseZoneKnowledge(await res.json());
      if (!this.knowledgeRequest.isCurrent(request) || this.disposed || mapSetID !== this.mapSetID) return;
      this.knowledgeCache.set(zone, entries);
      if (zone === this.currentZone) this.showKnowledge(entries);
    } catch {
      // keep the last known knowledge
    }
  }

  // A knowledge or bookmark write this pane made: apply the stored cell at
  // once (annotations_changed brings it to every other pane and tab).
  private applyCellKnowledge(mapSetID: number, zone: string, data: CellKnowledge): void {
    if (mapSetID !== this.mapSetID) return;
    const list = (this.knowledgeCache.get(zone) ?? (zone === this.currentZone ? [...this.zoneKnowledge.values()] : []))
      .filter((e) => !(e.x === data.x && e.y === data.y && e.l === data.l));
    const entry: ZoneKnowledgeEntry = {
      x: data.x, y: data.y, l: data.l,
      hazard: data.hazard ?? "", strategy: data.strategy ?? "",
      note: !!data.note, battle_log: !!data.battle_log,
      favorite: data.favorite === true, label: data.favorite_label ?? "",
    };
    if (hasNotes(entry) || entry.favorite) list.push(entry);
    this.knowledgeCache.set(zone, list);
    if (zone === this.currentZone) this.showKnowledge(list);
  }

  // The active set changes to `id` while the Knowledge dialog may be open on a
  // cell of another set. Unsaved text must neither vanish nor land in the
  // wrong set: the notes hold still while the pane asks the server whether
  // `id` is a copy-on-write fork of the dialog's set — then the dialog
  // follows its cell there; otherwise unsaved text stays, marked unsaveable,
  // and a clean dialog closes. (The server also refuses, 409, a save whose
  // map_set_id is not the session's active set.)
  private followKnowledgeDialog(id: number | null): void {
    const open = this.knowledgeDialog.openRoom();
    if (!open) return;
    const from = open.mapSetID;
    if (id === from) {
      this.knowledgeDialog.rebindMapSet(id);
      return;
    }
    if (id == null) {
      this.knowledgeDialog.mapSetReplaced();
      return;
    }
    this.knowledgeDialog.suspendForMapSet();
    void (async () => {
      let fork = false;
      try {
        const res = await fetchWithToken("/api/map-sets");
        if (res.ok) {
          const sets: unknown = await res.json();
          fork = Array.isArray(sets) && sets.some((set) =>
            !!set && typeof set === "object" &&
            (set as { id?: unknown }).id === id && (set as { forked_from_id?: unknown }).forked_from_id === from);
        }
      } catch {
        // Unknown: treat as a switch; the text stays on screen either way.
      }
      const still = this.knowledgeDialog.openRoom();
      if (this.disposed || !still || still.mapSetID !== from || this.mapSetID !== id) return;
      if (fork) this.knowledgeDialog.rebindMapSet(id);
      else this.knowledgeDialog.mapSetReplaced();
    })();
  }

  // «Знания…»: the Knowledge dialog of a cell; an empty coordinate gets the
  // notes tab only.
  private openKnowledge(cell: { z: string; x: number; y: number; l: number }, room: SlimRoom | null): void {
    if (this.mapSetID == null) return;
    this.knowledgeDialog.open({
      mapSetID: this.mapSetID, zone: cell.z, x: cell.x, y: cell.y, l: cell.l, name: room?.h ?? "",
      ...(room?.id !== undefined ? { roomID: room.id } : {}),
    }, this.managerButton, { notesOnly: room === null });
  }

  // --- bookmarks ---------------------------------------------------------

  // The cell menu's star: add (the room's name is the bookmark's name until
  // renamed), or, on a bookmark, rename and remove.
  private appendBookmarkItems(menu: HTMLElement, cell: { z: string; x: number; y: number; l: number }, room: SlimRoom | null): void {
    const entry = this.knowledgeAt(cell);
    const roomName = room?.h || this.i18n.t('cell');
    if (!entry?.favorite) {
      if (!room) return;
      const add = this.menuButton(this.i18n.t('bookmarkAdd'), () => void this.writeBookmark(cell, { favorite: true }, 'bookmarkAdded', roomName));
      add.classList.add("map-cell-menu__bookmark-add");
      add.title = this.i18n.t('bookmarkAddTitle');
      if (this.config.sessionID == null) add.disabled = true;
      menu.appendChild(add);
      return;
    }
    const name = entry.label || roomName;
    const details = document.createElement("details");
    details.className = "map-cell-menu__bookmark";
    const summary = document.createElement("summary");
    summary.textContent = this.i18n.t('bookmarkSummary', { name });
    details.appendChild(summary);
    const label = document.createElement("label");
    label.className = "map-cell-menu__bookmark-field";
    const input = document.createElement("input");
    input.type = "text";
    input.className = "map-cell-menu__bookmark-label";
    input.value = entry.label;
    input.placeholder = roomName;
    input.maxLength = 200;
    input.autocomplete = "off";
    label.append(this.i18n.t('bookmarkLabel'), input);
    details.appendChild(label);
    const rename = document.createElement("button");
    rename.type = "button";
    rename.className = "map-cell-menu__item map-cell-menu__bookmark-rename";
    rename.textContent = this.i18n.t('bookmarkRename');
    rename.disabled = this.config.sessionID == null;
    const doRename = () => {
      const next = input.value.trim();
      this.closeCellMenu();
      void this.writeBookmark(cell, { favorite: true, label: next }, 'bookmarkRenamed', next || roomName);
    };
    rename.addEventListener("click", doRename);
    input.addEventListener("keydown", (event) => {
      if (event.key === "Enter") { event.preventDefault(); doRename(); }
    });
    details.appendChild(rename);
    const remove = document.createElement("button");
    remove.type = "button";
    remove.className = "map-cell-menu__item map-cell-menu__bookmark-remove";
    remove.textContent = this.i18n.t('bookmarkRemove');
    remove.disabled = this.config.sessionID == null;
    remove.addEventListener("click", () => {
      this.closeCellMenu();
      void this.writeBookmark(cell, { favorite: false }, 'bookmarkRemoved', name);
    });
    details.appendChild(remove);
    menu.appendChild(details);
  }

  private async writeBookmark(
    cell: { z: string; x: number; y: number; l: number },
    body: { favorite: boolean; label?: string },
    doneKey: 'bookmarkAdded' | 'bookmarkRemoved' | 'bookmarkRenamed',
    name: string,
  ): Promise<void> {
    if (this.config.sessionID == null) return;
    const mapSetID = this.mapSetID;
    try {
      const res = await fetchWithToken(`/api/sessions/${this.config.sessionID}/map-bookmark`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        // The server refuses (409) when its active set is no longer the one shown.
        body: JSON.stringify({ zone: cell.z, x: cell.x, y: cell.y, l: cell.l, ...body, ...(mapSetID != null ? { map_set_id: mapSetID } : {}) }),
      });
      if (!res.ok) throw new Error(await failedResponseMessage(res));
      const data = await res.json() as CellKnowledge & { ok?: boolean; map_set_id?: number };
      if (mapSetID != null && data.map_set_id === mapSetID) this.applyCellKnowledge(mapSetID, cell.z, data);
      this.setStatus(this.i18n.t(doneKey, { name }), { autoHide: true });
      void this.bookmarkList?.refresh();
    } catch (err) {
      this.setStatus(this.i18n.t('bookmarkFailed', { error: err instanceof Error ? err.message : String(err) }), { sticky: true });
    }
  }

  private toggleBookmarksPopover(): void {
    if (this.bookmarksPopover) { this.closeBookmarksPopover(); return; }
    this.closeSearchPopover(false);
    this.closeManagerPopover(false);
    this.bookmarksListeners.abort();
    this.bookmarksListeners = new AbortController();
    const popover = document.createElement("div");
    popover.className = "map-pane__popover map-pane__bookmarks-popover";
    popover.setAttribute("role", "dialog");
    popover.setAttribute("aria-label", this.i18n.t('bookmarks'));
    const list = new BookmarkList(this.i18n, {
      load: () => this.fetchBookmarks(),
      onPick: (entry) => void this.openBookmark(entry),
    });
    popover.appendChild(list.element);
    this.root.appendChild(popover);
    this.bookmarksPopover = popover;
    this.bookmarkList = list;
    this.bookmarksButton.setAttribute("aria-expanded", "true");
    this.placePopover(popover, this.bookmarksButton);
    queueMicrotask(() => { if (this.bookmarksPopover === popover) list.input.focus(); });
    document.addEventListener("mousedown", (event) => {
      if (!popover.contains(event.target as Node) && !this.bookmarksButton.contains(event.target as Node)) this.closeBookmarksPopover(false);
    }, { signal: this.bookmarksListeners.signal });
    void list.refresh();
  }

  private closeBookmarksPopover(returnFocus = true): void {
    if (!this.bookmarksPopover) return;
    this.bookmarkList?.dispose();
    this.bookmarkList = null;
    this.bookmarksPopover.remove();
    this.bookmarksPopover = null;
    this.bookmarksListeners.abort();
    this.bookmarksButton.setAttribute("aria-expanded", "false");
    if (returnFocus) this.bookmarksButton.focus();
  }

  private async fetchBookmarks(): Promise<BookmarkEntry[]> {
    if (this.config.sessionID == null) return [];
    const res = await fetchWithToken(`/api/sessions/${this.config.sessionID}/map-bookmarks`);
    if (!res.ok) throw new Error(await failedResponseMessage(res));
    return parseBookmarks(await res.json());
  }

  // A bookmark was picked: show its room (zone, floor, centred) and open its
  // route card. Nothing is sent to the game.
  private async openBookmark(entry: BookmarkEntry): Promise<void> {
    this.closeBookmarksPopover(false);
    await this.showCell({ zone: entry.zone, x: entry.x, y: entry.y, l: entry.l });
    this.openRouteCard({ zone: entry.zone, x: entry.x, y: entry.y, l: entry.l, name: entry.name || entry.room_name || this.i18n.t('cell') }, this.bookmarksButton);
  }

  // Show a cell: its zone, its floor, centred on it, with a ring round it.
  private async showCell(cell: { zone: string; x: number; y: number; l: number }): Promise<void> {
    if (cell.zone !== this.currentZone) {
      // Looking somewhere else: the followed player no longer takes the view.
      this.pendingFollowZone = null;
      const rooms = await this.showZone(cell.zone, { resetView: true }, this.nextLoadGeneration());
      if (!rooms) return;
    }
    // centerOn switches to the cell's (display) floor.
    this.renderer.centerOn(cell.x, cell.y, cell.l);
    this.buildFloorStack();
    this.renderer.setFocusCell({ zone: cell.zone, x: cell.x, y: cell.y, l: cell.l });
  }

  // --- route card --------------------------------------------------------

  // opener takes the focus back when the card closes (the canvas cannot hold
  // it: a card from the cell menu returns it to the map's manager button, as
  // the Knowledge dialog does).
  private openRouteCard(target: RouteTarget, opener: HTMLElement = this.managerButton): void {
    this.closeRouteCard(false);
    this.routeCardOpener = opener;
    const there = this.zoneCache.get(target.zone)?.find((r) => r.x === target.x && r.y === target.y && r.l === target.l);
    this.routeCardRoom = there?.id !== undefined ? { id: there.id } : null;
    const card = new RouteCard(this.i18n, target, {
      onGo: (stop) => void this.goFromRouteCard(card, stop),
      onRefresh: () => void this.loadRouteCard(card),
      onClose: () => this.closeRouteCard(),
      onShowCell: (cell) => void this.showCell(cell),
    });
    this.routeCard = card;
    this.stage.appendChild(card.element);
    this.renderer.setFocusCell({ zone: target.zone, x: target.x, y: target.y, l: target.l });
    queueMicrotask(() => card.element.querySelector<HTMLButtonElement>(".map-route-card__close")?.focus());
    void this.loadRouteCard(card);
  }

  private closeRouteCard(returnFocus = true): void {
    if (!this.routeCard) return;
    this.routeCardRequest.begin();
    // Give the focus back only when it was in the card (×, Esc, «Go»): a
    // card that closes while the player works elsewhere leaves the focus
    // there. Closes the player did not ask for (a language switch, a map-set
    // change, the map view cleared, dispose) pass returnFocus=false.
    const active = document.activeElement;
    const hadFocus = active === null || active === document.body || this.routeCard.element.contains(active);
    this.routeCard.element.remove();
    const opener = this.routeCardOpener;
    this.routeCardOpener = null;
    if (returnFocus && hadFocus && opener?.isConnected) opener.focus();
    this.routeCard = null;
    this.routeCardPositionKey = "";
    this.renderer.setFocusCell(null);
  }

  private async loadRouteCard(card: RouteCard): Promise<void> {
    if (this.config.sessionID == null) {
      card.showError(this.i18n.t('noSessionRoute'));
      return;
    }
    const request = this.routeCardRequest.begin();
    const pos = this.lastPosition;
    this.routeCardPositionKey = pos?.valid ? `${pos.zone}\0${cellKey(pos)}\0${pos.confidence}` : "";
    if (!card.isReady()) card.showLoading();
    try {
      const t = card.target;
      const res = await fetchWithToken(`/api/sessions/${this.config.sessionID}/map-path`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ to: { zone: t.zone, x: t.x, y: t.y, l: t.l } }),
      });
      if (!res.ok) throw new Error(await failedResponseMessage(res));
      const data = await res.json() as RouteCardResponse;
      if (!this.routeCardRequest.isCurrent(request) || this.routeCard !== card) return;
      card.showModel(routeCardModel(data));
    } catch (err) {
      if (!this.routeCardRequest.isCurrent(request) || this.routeCard !== card) return;
      card.showError(this.i18n.t('routeFailed', { error: err instanceof Error ? err.message : String(err) }));
    }
  }

  // The player moved (or the tracker's confidence changed) while a route card
  // is open: the route from here is a different one.
  private refreshRouteCardForPosition(pos: PlayerPosition): void {
    if (!this.routeCard) return;
    const key = pos.valid ? `${pos.zone}\0${cellKey(pos)}\0${pos.confidence}` : "";
    if (key === this.routeCardPositionKey) return;
    void this.loadRouteCard(this.routeCard);
  }

  private async goFromRouteCard(card: RouteCard, stopBeforeHazard: boolean): Promise<void> {
    // One start at a time: a second click while the first is in flight would
    // start the walk twice.
    if (card.isStarting()) return;
    card.setStarting(true);
    const t = card.target;
    let started = false;
    try {
      started = await this.routeToCell({ z: t.zone, x: t.x, y: t.y, l: t.l }, { h: t.name }, "send", { stopBeforeHazard });
    } finally {
      card.setStarting(false);
    }
    if (started && this.routeCard === card) this.closeRouteCard();
  }

  // map_dt_allow from the server (any tab, the console, a reconnect).
  // A change older than the last one applied (seq) arrived late and is dropped;
  // one without a sequence (a local reset) always applies.
  onDeathTrapAllow(armed: boolean, opts: { seq?: number; epoch?: number; leftMS?: number } = {}): void {
    if (opts.seq != null && opts.seq > 0) {
      if (!dtAllowNewer(opts, { seq: this.dtAllowSeq, epoch: this.dtAllowEpoch })) return;
      this.dtAllowSeq = opts.seq;
      this.dtAllowEpoch = opts.epoch ?? 0;
    }
    this.dtAllowArmed = armed;
    this.dtAllowDeadline = armed && opts.leftMS ? Date.now() + opts.leftMS : 0;
    if (this.dtAllowArmed && this.dtAllowDeadline > 0) {
      if (this.dtAllowTicker == null) this.dtAllowTicker = window.setInterval(() => this.renderDeathTrapAllow(), 1000);
    } else if (this.dtAllowTicker != null) {
      window.clearInterval(this.dtAllowTicker);
      this.dtAllowTicker = null;
    }
    this.renderDeathTrapAllow();
  }

  private renderDeathTrapAllow(): void {
    const armed = this.dtAllowArmed;
    const left = armed && this.dtAllowDeadline > 0 ? Math.max(0, Math.ceil((this.dtAllowDeadline - Date.now()) / 1000)) : null;
    this.dtAllowButton.textContent = armed
      ? (left != null ? this.i18n.t('dtAllowArmedLeft', { seconds: left }) : this.i18n.t('dtAllowArmed'))
      : this.i18n.t('dtAllow');
    if (left != null) this.dtAllowButton.dataset.left = String(left);
    else delete this.dtAllowButton.dataset.left;
    this.dtAllowButton.title = this.i18n.t(armed ? 'dtAllowArmedTitle' : 'dtAllowTitle');
    this.dtAllowButton.setAttribute("aria-pressed", armed ? "true" : "false");
    this.dtAllowButton.classList.toggle("on", armed);
    this.dtAllowButton.disabled = this.config.sessionID == null;
  }

  private async toggleDeathTrapAllow(): Promise<void> {
    if (this.config.sessionID == null) return;
    try {
      const res = await fetchWithToken(`/api/sessions/${this.config.sessionID}/map-dt-allow`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ armed: !this.dtAllowArmed }),
      });
      if (!res.ok) throw new Error(await failedResponseMessage(res));
      const data: { armed?: boolean; seq?: number; epoch?: number; left_ms?: number } = await res.json();
      this.onDeathTrapAllow(data.armed === true, { seq: data.seq, epoch: data.epoch, leftMS: data.left_ms });
    } catch (err) {
      this.setStatus(this.i18n.t('dtAllowFailed', { error: err instanceof Error ? err.message : String(err) }), { sticky: true });
    }
  }

  // Delete a room whatever its neighbours, with every passage leaving or
  // arriving at it. A dry run first tells the confirm dialog how many passages
  // go; Undo restores the room and all of them.
  private async deleteRoom(room: SlimRoom): Promise<void> {
    if (this.config.sessionID == null) {
      this.closeCellMenu();
      this.setStatus(this.i18n.t('noSessionUpdate'));
      return;
    }
    const url = `/api/sessions/${this.config.sessionID}/map-room-delete`;
    const cell = { zone: room.z, x: room.x, y: room.y, l: room.l };
    const post = async (body: object) => {
      const res = await fetchWithToken(url, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
      if (!res.ok) throw new Error((await res.text()).trim() || `HTTP ${res.status}`);
      return res.json() as Promise<{ exists?: boolean; passages?: number; deleted?: boolean }>;
    };
    try {
      const preview = await post({ ...cell, dry_run: true });
      if (!preview.exists) throw new Error(this.i18n.t('deleteRoomGone'));
      const label = room.h || this.i18n.t('unnamed');
      const coords = `${room.z} (${room.x},${room.y},${room.l})`;
      const passages = preview.passages ?? 0;
      const question = passages > 0
        ? this.i18n.t('deleteRoomConfirmPassages', { room: label, coords, passages })
        : this.i18n.t('deleteRoomConfirm', { room: label, coords });
      if (!window.confirm(question)) return;
      await post(cell);
      this.closeCellMenu();
      this.setStatus(this.i18n.t('deleteRoomSuccess', { passages }), { sticky: true });
    } catch (err) {
      this.closeCellMenu();
      this.setStatus(this.i18n.t('deleteLeafFailed', { error: err instanceof Error ? err.message : String(err) }), { sticky: true });
    }
  }

  private async saveMutableExits(room: SlimRoom, directions: string[]): Promise<void> {
    if (this.config.sessionID == null) {
      this.closeCellMenu();
      this.setStatus(this.i18n.t('noSessionUpdate'));
      return;
    }
    try {
      const res = await fetchWithToken(`/api/sessions/${this.config.sessionID}/map-cell-patch`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ zone: room.z, x: room.x, y: room.y, l: room.l, mutable_exits: directions }),
      });
      if (!res.ok) throw new Error(await res.text());
      const data: { ok?: boolean; reason?: string } = await res.json();
      if (!data.ok) throw new Error(data.reason ?? "?");
      this.closeCellMenu();
      this.setStatus(this.i18n.t('mutableExitsSaved'), { sticky: true });
    } catch (err) {
      this.closeCellMenu();
      this.setStatus(this.i18n.t('mutableExitsSaveFailed', { error: err instanceof Error ? err.message : String(err) }), { sticky: true });
    }
  }

  private appendSeamItems(menu: HTMLElement, room: SlimRoom): void {
    const seams = seamsOf(room);
    if (seams.length === 0) return;

    const section = document.createElement("div");
    section.className = "map-cell-menu__seams";
    for (const seam of seams) {
      const row = document.createElement("div");
      row.className = "map-cell-menu__seam-row";
      const button = this.menuButton(
        `${seam.command || this.i18n.t('transition')} → ${seam.zone}`,
        () => void this.jumpSeam(seam, room),
      );
      button.classList.add("map-cell-menu__seam-item");
      button.disabled = !seam.passable || seam.to == null;
      // An exact portal has no tag: name its target cell, as grid contacts do.
      button.title = !seam.passable
        ? this.i18n.t('transitionBlocked')
        : seam.to == null
          ? this.i18n.t('targetUnresolved')
          : seam.tag == null
            ? this.i18n.t('target', { target: `${seam.to.zone} (${seam.to.x},${seam.to.y},${seam.to.l})` })
            : this.i18n.t('targetTag', { tag: seam.tag });
      row.appendChild(button);
      const props = document.createElement("button");
      props.type = "button";
      props.className = "map-cell-menu__seam-props";
      props.textContent = "⚙";
      props.setAttribute("aria-label", this.i18n.t('transitionPropsAria', { command: seam.command || this.i18n.t('transition'), zone: seam.zone }));
      props.title = this.i18n.t('transitionProps');
      props.disabled = seamNeedsTargetRepair(seam);
      if (props.disabled) props.title = this.i18n.t('legacyIncomplete');
      props.addEventListener("click", (event) => {
        const rect = (event.currentTarget as HTMLElement).getBoundingClientRect();
        this.openSeamMenu(room, seam, rect.left, rect.bottom);
      });
      row.appendChild(props);
      if (props.disabled) {
        const repair = document.createElement("button");
        repair.type = "button";
        repair.className = "map-cell-menu__portal-repair";
        repair.textContent = this.i18n.t('repairTarget');
        repair.title = this.i18n.t('repairTargetTitle');
        repair.addEventListener("click", (event) => {
          const rect = (event.currentTarget as HTMLElement).getBoundingClientRect();
          this.openPortalMenu(room, seam, rect.left, rect.bottom);
        });
        row.appendChild(repair);
      }
      // Deleting needs no detour through the editor: a portal recorded by
      // itself (kxwt) or by hand is removed from its row, with Undo.
      const remove = document.createElement("button");
      remove.type = "button";
      remove.className = "map-cell-menu__seam-delete";
      remove.textContent = "✕";
      remove.setAttribute("aria-label", this.i18n.t('deleteTransitionAria', { command: seam.command || this.i18n.t('transition'), zone: seam.zone }));
      remove.title = this.i18n.t('deletePortal');
      remove.addEventListener("click", () => {
        if (!window.confirm(this.i18n.t('deleteTransitionConfirm', { command: seam.command || this.i18n.t('transition'), zone: seam.zone }))) return;
        this.closeCellMenu();
        void this.deletePortal(room, seam);
      });
      row.appendChild(remove);
      section.appendChild(row);
    }
    menu.appendChild(section);
  }

  // Cross-zone grid contacts are direct navigation actions, but intentionally
  // use a separate control/class from seams: these are directed grid edges,
  // not portals with editable seam properties. The exact endpoint is shown in
  // the label and passed unchanged to jumpGrid.
  private appendGridItems(menu: HTMLElement, room: SlimRoom): void {
    const contacts = room.xz ?? [];
    if (contacts.length === 0) return;

    const section = document.createElement("div");
    section.className = "map-cell-menu__grid";
    for (const contact of contacts) {
      const targetKnown = this.exactGridTargetZone(contact.z) !== null;
      const button = this.menuButton(
        `${contact.dir || this.i18n.t('grid')} → ${contact.z} (${contact.x},${contact.y},${contact.l})`,
        () => void this.jumpGrid(contact, room),
      );
      button.classList.add("map-cell-menu__grid-item");
      button.disabled = !contact.p || !targetKnown;
      button.title = button.disabled
        ? (!contact.p ? this.i18n.t('gridBlocked') : this.i18n.t('gridZoneMissingShort'))
        : this.i18n.t('target', { target: `${contact.z} (${contact.x},${contact.y},${contact.l})` });
      section.appendChild(button);
    }
    menu.appendChild(section);
  }

  // A seam's amber button stays an immediate cross-zone navigation action. Its
  // properties are deliberately a separate compact control: these attributes
  // describe the directed transition, not the zone the operator wants to view.
  private openSeamMenu(room: SlimRoom, seam: SeamTarget, clientX: number, clientY: number): void {
    this.openPortalMenu(room, seam, clientX, clientY);
  }

  // The normalized seam list carries the source occurrence order and resolved
  // exact endpoint. That lets a dead imported seam be repaired without relying
  // on its legacy zone/tag selector, and keeps duplicate commands independent.
  private openPortalMenu(room: SlimRoom, seam: SeamTarget | null, clientX: number, clientY: number): void {
    this.closeCellMenu();
    const menu = document.createElement("div");
    menu.className = "map-cell-menu map-edge-menu";
    menu.setAttribute("role", "menu");
    const header = document.createElement("div");
    header.className = "map-cell-menu__header";
    header.textContent = seam ? this.i18n.t('transitionAction', { command: seam.command || this.i18n.t('transition'), zone: seam.zone }) : this.i18n.t('newPortal');
    menu.appendChild(header);

    const box = document.createElement("div");
    box.className = "map-edge-menu__side";
    const title = document.createElement("div");
    title.className = "map-cell-menu__section";
    title.textContent = this.i18n.t('portalFrom', { room: room.h || this.i18n.t('cell'), coord: `${room.z} ${room.x},${room.y},${room.l}` });
    box.appendChild(title);
    // A new portal, and a transition whose target is being repaired, have no
    // selector an attribute write could use yet. Their attributes stay in the
    // editor and go out with the create / retarget request.
    const attrsWithSave = seam == null || seamNeedsTargetRepair(seam);
    let savedAttrs: AttrPatch = {};
    const attrs = this.appendDirectedAttrControls(box, seam ? seamAttrs(room, seam) : { weight: 1, phrase: "", door: false, locked: false, openCmd: "", openDelayMS: 0, noRoute: false }, seamDirection(seam?.command ?? ""), (patch) => {
      if (attrsWithSave) {
        savedAttrs = { ...savedAttrs, ...patch };
        return Promise.resolve(true);
      }
      return seam!.tag == null ? this.writePortalAttrs(room, seam!, patch) : this.writeSeamAttrs(room, seam!, patch);
    });
    if (attrsWithSave) {
      const hint = document.createElement("div");
      hint.className = "map-edge-menu__prov map-edge-menu__attrs-hint";
      hint.textContent = this.i18n.t(seam ? 'attrsSavedWithTarget' : 'attrsSavedWithPortal');
      box.appendChild(hint);
    }
    const details = document.createElement("div");
    details.className = "map-edge-menu__portal-details";
    // Every field of the command and target part carries its own caption, in
    // the attribute controls' style above.
    const labelled = (caption: string, control: HTMLElement): HTMLLabelElement => {
      const wrap = document.createElement("label");
      wrap.className = "map-edge-menu__attr";
      const cap = document.createElement("span");
      cap.textContent = caption;
      // The caption alone names the control: a wrapped select would otherwise
      // be named by its caption followed by its chosen option.
      control.setAttribute("aria-label", caption);
      wrap.append(cap, control);
      return wrap;
    };
    const command = document.createElement("input");
    command.type = "text";
    command.value = seam?.command ?? "";
    command.className = "map-edge-menu__input";
    details.appendChild(labelled(this.i18n.t('transitionCommand'), command));

    const zone = document.createElement("select");
    zone.className = "map-edge-menu__input";
    for (const name of this.zoneNames) {
      const option = document.createElement("option");
      option.value = name;
      option.textContent = name;
      zone.appendChild(option);
    }
    // A transition without a known target cell starts in its recorded target
    // zone when that zone exists, and on no room: starting on the source cell
    // would make one click on Save a self-portal.
    zone.value = seam == null
      ? room.z
      : seam.to?.zone ?? (seam.zone !== "" && this.zoneNames.includes(seam.zone) ? seam.zone : room.z);
    details.appendChild(labelled(this.i18n.t('portalTargetZone'), zone));

    const targetSearch = document.createElement("input");
    targetSearch.type = "search";
    targetSearch.className = "map-edge-menu__input";
    targetSearch.placeholder = this.i18n.t('searchTarget');
    details.appendChild(labelled(this.i18n.t('portalTargetSearch'), targetSearch));
    const targetRoom = document.createElement("select");
    targetRoom.className = "map-edge-menu__input";
    const x = document.createElement("input"), y = document.createElement("input"), l = document.createElement("input");
    for (const input of [x, y, l]) { input.type = "number"; input.className = "map-edge-menu__input"; }
    // The target cell: x, y and level side by side under one caption.
    const cell = document.createElement("fieldset");
    cell.className = "map-edge-menu__cell";
    const legend = document.createElement("legend");
    legend.textContent = this.i18n.t('portalTargetCell');
    cell.append(legend,
      labelled(this.i18n.t('cellX'), x), labelled(this.i18n.t('cellY'), y), labelled(this.i18n.t('cellLevel'), l));
    // The zone the x/y/l inputs refer to: the zone shown when they were set.
    // After a zone switch they name a room only once the user picks or types
    // one there, so a room at the same coordinates elsewhere is never chosen
    // by the switch itself.
    let targetZone: string | null = null;
    if (seam == null) {
      x.value = String(room.x); y.value = String(room.y); l.value = String(room.l);
      targetZone = room.z;
    } else if (seam.to) {
      x.value = String(seam.to.x); y.value = String(seam.to.y); l.value = String(seam.to.l);
      targetZone = seam.to.zone;
    }
    let targetRequest = 0;
    let targetAbort: AbortController | null = null;
    let targetCandidates: SlimRoom[] = [];
    // Whether the list holds the rooms of the selected zone. A load can be
    // dropped (a map refresh superseded its generation, so its possibly stale
    // reply must not be used) or fail; the editor must never be left without a
    // way to show, and so save, its target. A dropped load is repeated when the
    // refresh reconciles the editor; both offer the retry button meanwhile.
    let targetsLoaded = false;
    let targetsInFlight = false;
    let targetGeneration = this.loadGeneration;
    const retryTargets = document.createElement("button");
    retryTargets.type = "button";
    retryTargets.className = "map-cell-menu__item map-edge-menu__targets-retry";
    retryTargets.textContent = this.i18n.t('retryTargetRooms');
    retryTargets.hidden = true;
    // The saved target is always the room the picker shows. The x/y/l inputs
    // name it; the list shows it selected only while it is one of the listed
    // rooms of the zone they were set in. A search that hides it, a zone
    // switch, or coordinates that name no room leave the list on a disabled
    // placeholder instead of letting the browser fall back to the first
    // option, and Save refuses until a room is chosen. Searching and switching
    // zones therefore never change the target by themselves; choosing a room
    // or typing its coordinates does.
    const noTarget = document.createElement("option");
    noTarget.value = "";
    noTarget.disabled = true;
    noTarget.textContent = this.i18n.t('targetRoomPlaceholder');
    const coordOf = (input: HTMLInputElement): number => {
      const text = input.value.trim();
      return text === "" ? Number.NaN : Number(text);
    };
    const coordKey = (): string | null => {
      const values = [coordOf(x), coordOf(y), coordOf(l)];
      return values.every(Number.isSafeInteger) ? values.join(",") : null;
    };
    const syncTargetSelection = (): void => {
      const key = targetZone === zone.value ? coordKey() : null;
      const match = key == null ? undefined : [...targetRoom.options].find((option) => option !== noTarget && option.value === key);
      if (match) {
        noTarget.remove();
        match.selected = true;
        return;
      }
      if (noTarget.parentNode !== targetRoom) targetRoom.prepend(noTarget);
      noTarget.selected = true;
    };
    const renderTargets = (): void => {
      const needle = targetSearch.value.trim().toLocaleLowerCase();
      targetRoom.replaceChildren();
      for (const candidate of targetCandidates) {
        const searchable = `${candidate.h} ${candidate.x},${candidate.y},${candidate.l}`.toLocaleLowerCase();
        if (needle && !searchable.includes(needle)) continue;
        const option = document.createElement("option");
        option.value = `${candidate.x},${candidate.y},${candidate.l}`;
        option.textContent = `${candidate.h || this.i18n.t('cell')} (${candidate.x},${candidate.y},${candidate.l})`;
        targetRoom.appendChild(option);
      }
      syncTargetSelection();
    };
    const populateTargets = async (): Promise<void> => {
      const request = ++targetRequest;
      const requestedZone = zone.value;
      targetAbort?.abort();
      const controller = new AbortController();
      targetAbort = controller;
      targetCandidates = [];
      targetsLoaded = false;
      targetsInFlight = true;
      targetGeneration = this.loadGeneration;
      retryTargets.hidden = true;
      renderTargets();
      try {
        const rooms = await this.fetchZone(requestedZone, targetGeneration, this.mapSetID, controller.signal);
        if (request !== targetRequest || zone.value !== requestedZone || this.cellMenu !== menu) return;
        targetsInFlight = false;
        if (rooms == null) {
          if (!controller.signal.aborted) retryTargets.hidden = false;
          return;
        }
        targetCandidates = rooms;
        targetsLoaded = true;
        renderTargets();
      } catch (err) {
        if (controller.signal.aborted || request !== targetRequest || this.cellMenu !== menu) return;
        targetsInFlight = false;
        retryTargets.hidden = false;
        this.setStatus(this.i18n.t('failedLoadTarget', { error: err instanceof Error ? err.message : String(err) }), { sticky: true });
      }
    };
    retryTargets.addEventListener("click", () => void populateTargets());
    targetSearch.addEventListener("input", renderTargets);
    targetRoom.addEventListener("change", () => {
      if (targetRoom.value === "") return;
      const [tx, ty, tl] = targetRoom.value.split(",");
      x.value = tx!; y.value = ty!; l.value = tl!;
      targetZone = zone.value;
      syncTargetSelection();
    });
    for (const input of [x, y, l]) input.addEventListener("input", () => { targetZone = zone.value; syncTargetSelection(); });
    zone.addEventListener("change", () => void populateTargets());
    details.append(labelled(this.i18n.t('portalTargetRoom'), targetRoom), retryTargets, cell);
    void populateTargets();

    // Validated here rather than by the server so the refusal is localized and
    // the editor stays open with what the user typed.
    const readPortal = (): { command: string; target: { zone: string; x: number; y: number; l: number }; attrs: AttrPatch } | null => {
      const refuse = (key: MapperMessageKey): null => {
        this.setStatus(this.i18n.t(key), { sticky: true });
        return null;
      };
      if (command.value.trim() === "") return refuse('portalCommandRequired');
      const key = coordKey();
      if ([x, y, l].every((input) => input.value.trim() === "")) return refuse('portalTargetRequired');
      if (key == null) return refuse('portalCoordsInteger');
      if (targetRoom.value !== key) return refuse('portalTargetRequired');
      return { command: command.value, target: { zone: zone.value, x: coordOf(x), y: coordOf(y), l: coordOf(l) }, attrs: savedAttrs };
    };
    const save = document.createElement("button");
    save.type = "button";
    save.className = "map-cell-menu__item";
    save.textContent = seam ? this.i18n.t('savePortal') : this.i18n.t('createPortal');
    save.addEventListener("click", () => {
      const value = readPortal();
      if (value == null) return;
      this.closeCellMenu();
      void this.writePortal(room, seam, value);
    });
    const actions = document.createElement("div");
    actions.className = "map-edge-menu__portal-actions";
    actions.appendChild(save);
    if (seam) {
      const remove = this.menuButton(this.i18n.t('deletePortal'), () => {
        if (window.confirm(this.i18n.t('deleteTransitionConfirm', { command: seam.command || this.i18n.t('transition'), zone: seam.zone }))) void this.deletePortal(room, seam);
      });
      remove.classList.add("map-edge-menu__delete");
      actions.appendChild(remove);
    }
    details.appendChild(actions);
    box.appendChild(details);
    menu.appendChild(box);

    this.placeCellMenu(menu, clientX, clientY);
    // The editor writes through the seam it was opened for. Once the seam at its
    // order is another transition (another command or target, a portal that
    // reused the order of a deleted one, or a legacy seam converted into an exact
    // portal, whose zone/tag selector no longer exists) the editor closes rather
    // than write to the wrong portal or fail on every write.
    this.cellMenuValid = () => {
      if (seam != null) {
        const current = this.zoneCache.get(room.z)?.find(
          (candidate) => candidate.x === room.x && candidate.y === room.y && candidate.l === room.l,
        );
        const now = current && seamsOf(current).find((candidate) => candidate.order === seam.order);
        if (!current || !now || !sameSeamIdentity(now, seam)) return false;
        if (!attrsWithSave) attrs.sync(seamAttrs(current, seam));
      }
      // Repeat a dropped load, or one whose reply the refresh has made stale.
      if (!targetsLoaded && (!targetsInFlight || targetGeneration !== this.loadGeneration)) void populateTargets();
      return true;
    };
    this.armMenuDismissal(menu);
  }

  // The hand-drawn U/D block of the cell menu. Only rendered when the cell
  // actually carries a vertical mark, so the menu does not grow for the 99.9% of
  // cells that have none.
  private appendVerticalMarkItems(
    menu: HTMLElement,
    cell: Cell,
    room: SlimRoom,
  ): void {
    const marks = verticalMarks(room);
    if (marks.length === 0) return;
    const header = document.createElement("div");
    header.className = "map-cell-menu__section";
    header.textContent = this.i18n.t('verticalMarks');
    menu.appendChild(header);
    for (const mk of marks) {
      const label = document.createElement("div");
      label.className = "map-edge-menu__prov";
      label.textContent = `${dirName(mk.dir, this.i18n)}: ${provenanceLabel(mk.state, this.i18n)}`;
      menu.appendChild(label);
      const btn = this.menuButton(this.i18n.t('clearMark', { direction: dirName(mk.dir, this.i18n) }), () =>
        void this.writeEdgeMark(
          {
            from: cell,
            to: { z: cell.z, x: cell.x, y: cell.y, l: cell.l + (mk.dir === "U" ? 1 : -1) },
            dir: mk.dir,
            fromLabel: room.h || this.i18n.t('cell'),
            toLabel: mk.dir === "U" ? this.i18n.t('floorAbove') : this.i18n.t('floorBelow'),
            state: mk.state,
            passable: mk.state === "open",
            provenance: provenanceLabel(mk.state, this.i18n),
          },
          "auto",
        ),
      );
      btn.classList.add("map-edge-menu__clear");
      menu.appendChild(btn);
    }
  }

  // The route ("Идти сюда") block of the cell menu — only for real rooms.
  private appendRouteItems(
    menu: HTMLElement,
    cell: { z: string; x: number; y: number; l: number },
    room: { h: string },
    pos: PlayerPosition | null,
  ): void {
    const goHeader = document.createElement("div");
    goHeader.className = "map-cell-menu__section";
    goHeader.textContent = this.i18n.t('goHere', { room: room.h || this.i18n.t('cell') });
    menu.appendChild(goHeader);

    const routable = canRoute(pos) && !isCurrentCell(pos, cell);
    const insertBtn = this.menuButton(
      this.i18n.t('insertPath'),
      () => void this.routeToCell(cell, room, "insert"),
    );
    const sendBtn = this.menuButton(
      this.i18n.t('startRoute'),
      () => void this.routeToCell(cell, room, "send"),
    );
    if (!routable) {
      insertBtn.disabled = true;
      sendBtn.disabled = true;
      const why = isCurrentCell(pos, cell)
        ? this.i18n.t('alreadyHere')
        : this.i18n.t('routeNoPosition');
      insertBtn.title = why;
      sendBtn.title = why;
    }
    menu.appendChild(insertBtn);
    menu.appendChild(sendBtn);
    // The route card explains a refusal itself, so it is always offered.
    const cardBtn = this.menuButton(this.i18n.t('routeCardItem'), () =>
      this.openRouteCard({ zone: cell.z, x: cell.x, y: cell.y, l: cell.l, name: room.h || this.i18n.t('cell') }),
    );
    cardBtn.classList.add("map-cell-menu__route-card");
    cardBtn.title = this.i18n.t('routeCardItemTitle');
    menu.appendChild(cardBtn);
  }

  // --- edge editor (the popup on a cell boundary) ------------------------

  // Open the edge editor for the boundary between `cell` and its grid neighbour
  // in `dir`. It reuses the cell menu's container, placement, dismissal and
  // lifetime (`this.cellMenu`) on purpose: only one popup may be open at a time,
  // and the cell menu already solves clamping inside the pane, Esc and
  // outside-click. It is a DIFFERENT surface, not a section of that menu — see
  // edgeEditor.ts for why.
  //
  // Layout, one block per DIRECTION:
  //
  //   [заголовок: К1 ↔ К2]
  //   ┌ из «К1» в «К2» ────────────────┐
  //   │ [x] есть проход                │
  //   │ проход разобран из текста      │   <- provenance, never guessed
  //   │ (future controls: trigger words, door/lock land HERE)
  //   └────────────────────────────────┘
  //   ┌ из «К2» в «К1» ────────────────┐ ... same
  //
  // The two blocks are independent writes. A trigger phrase and door/lock flags
  // are per-direction too (a passage can need "двигать ящик" going down and
  // "лезть ковёр" going up), so they slot in as further controls inside the SAME
  // block, under the checkbox, with no change to this structure or to the popup's
  // two-block shape.
  private openEdgeMenu(
    cell: Cell,
    dir: string,
    clientX: number,
    clientY: number,
  ): void {
    this.closeCellMenu();
    const model = this.edgeModel(cell, dir);
    if (!model) return;

    const menu = document.createElement("div");
    menu.className = "map-cell-menu map-edge-menu";
    menu.setAttribute("role", "menu");

    const header = document.createElement("div");
    header.className = "map-cell-menu__header";
    header.textContent = this.i18n.t('edgeHeading', { from: model.sides[0].fromLabel, to: model.sides[0].toLabel });
    menu.appendChild(header);

    const blocks: EdgeSideBlock[] = [];
    for (const side of model.sides) {
      const block = this.edgeSideBlock(side);
      blocks.push(block);
      menu.appendChild(block.element);
    }

    const hint = document.createElement("div");
    hint.className = "map-edge-menu__hint";
    hint.textContent = this.i18n.t('edgeHint');
    menu.appendChild(hint);

    this.placeCellMenu(menu, clientX, clientY);
    this.cellMenuValid = () => {
      if (this.currentZone !== cell.z) return false;
      const current = this.edgeModel(cell, dir);
      if (!current) return false;
      if (current.sides.some(
        (side, index) => side.attrsEditable !== (blocks[index]?.attrs != null),
      )) return false;
      current.sides.forEach((side, index) => blocks[index]?.attrs?.sync(side.attrs));
      return true;
    };
    this.armMenuDismissal(menu);
  }

  // Build the popup model from the rooms the pane already has for this zone.
  private edgeModel(cell: Cell, dir: string): EdgeModel | null {
    const rooms = this.zoneCache.get(this.currentZone);
    if (!rooms) return null;
    const at = (c: Cell | null): SlimRoom | null =>
      c
        ? (rooms.find((r) => r.x === c.x && r.y === c.y && r.l === c.l) ?? null)
        : null;
    const model = buildEdgeModel(cell, dir, at(cell), null, this.i18n);
    if (!model) return null;
    // Re-resolve with the neighbour now that buildEdgeModel computed its coord.
    return buildEdgeModel(cell, dir, at(model.a), at(model.b), this.i18n);
  }

  // One directed half of the boundary.
  private edgeSideBlock(side: EdgeSide): EdgeSideBlock {
    const box = document.createElement("div");
    box.className = "map-edge-menu__side";

    const title = document.createElement("div");
    title.className = "map-cell-menu__section";
    title.textContent = this.i18n.t('edgeSide', { from: side.fromLabel, to: side.toLabel, direction: dirName(side.dir, this.i18n) });
    box.appendChild(title);

    const label = document.createElement("label");
    label.className = "map-edge-menu__toggle";
    const box_ = document.createElement("input");
    box_.type = "checkbox";
    box_.checked = side.passable;
    box_.addEventListener("change", () => {
      const mark = markFor(side.state, box_.checked, side.corridor);
      if (mark === null) return;
      void this.writeEdgeMark(side, mark);
    });
    label.appendChild(box_);
    const text = document.createElement("span");
    text.textContent = this.i18n.t('passageExists');
    label.appendChild(text);
    box.appendChild(label);

    const prov = document.createElement("div");
    prov.className = "map-edge-menu__prov";
    prov.textContent = side.provenance;
    box.appendChild(prov);

    // The ATTRIBUTE controls, under the "есть проход" checkbox and inside this
    // direction's block, because every one of them is one-sided.
    const attrs = this.appendEdgeAttrControls(box, side);

    // Only offered when a hand-drawn row is what decides the face: "let the room's
    // own exits decide again" is meaningless where nothing was drawn by hand.
    if (canClear(side.state, side.corridor)) {
      const clearBtn = this.menuButton(this.i18n.t('clearMark', { direction: dirName(side.dir, this.i18n) }), () =>
        void this.writeEdgeMark(side, "auto"),
      );
      clearBtn.classList.add("map-edge-menu__clear");
      box.appendChild(clearBtn);
    }
    return { element: box, attrs };
  }

  // The three attributes of ONE directed face: the traversal phrase, the door
  // (+ lock + opening command) and the routing veto. Rendered inside the direction
  // block rather than once per boundary, because a phrase, a lock and a veto are
  // all statements about the side you approach from — the same reason the rows are
  // directed in the first place.
  //
  // A face with no passage gets no controls at all: attributes describe HOW a
  // passage is taken, so there is nothing to describe, and the backend refuses the
  // write. Saying that once beats offering inputs that error on blur.
  private appendEdgeAttrControls(box: HTMLElement, side: EdgeSide): AttrControlBinding | null {
    if (!side.attrsEditable) return null;
    return this.appendDirectedAttrControls(box, side.attrs, side.dir, (patch) =>
      this.writeEdgeAttrs(side, patch),
    );
  }

  private appendDirectedAttrControls(
    box: HTMLElement,
    a: EdgeAttrs,
    dir: string,
    write: (patch: AttrPatch) => Promise<boolean>,
  ): AttrControlBinding {
    const i18n = this.i18n ?? createMapperI18n('en');
    const controls = document.createElement("div");
    controls.className = "map-edge-menu__attrs";
    box.appendChild(controls);
    const state: {
      base: EdgeAttrs;
      attrs: EdgeAttrs;
      pending: boolean;
      pendingPatch: AttrPatch | null;
      writeID: number;
      focusKey: string | null;
    } = {
      base: { ...a }, attrs: { ...a }, pending: false, pendingPatch: null,
      writeID: 0, focusKey: null,
    };

    const submit = (patch: AttrPatch): void => {
      if (state.pending) return;
      state.pendingPatch = patch;
      state.attrs = applyAttrPatch(state.base, patch);
      state.pending = true;
      const writeID = ++state.writeID;
      render();
      void write(patch).then(
        (ok) => {
          if (writeID !== state.writeID) return;
          state.pending = false;
          if (ok) state.base = applyAttrPatch(state.base, patch);
          state.pendingPatch = null;
          state.attrs = state.base;
          render();
        },
        () => {
          if (writeID !== state.writeID) return;
          state.pending = false;
          state.pendingPatch = null;
          state.attrs = state.base;
          render();
        },
      );
    };

    const render = (): void => {
      const active = document.activeElement as HTMLElement | null;
      if (active && controls.contains(active) && active.dataset.mapEdgeAttr) {
        state.focusKey = active.dataset.mapEdgeAttr;
      }
      controls.replaceChildren();
      const attrs = state.attrs;
      controls.appendChild(this.attrNumber(i18n.t('routeWeight'), attrs.weight, (v) => submit({ weight: v }), "weight"));
      controls.appendChild(this.attrText(
        i18n.t('traversalPhrase'), attrs.phrase, i18n.t('phraseExample'), (v) => submit({ phrase: v }), "phrase",
      ));
      controls.appendChild(this.attrCheck(i18n.t('door'), attrs.door, (v) => submit(v ? { door: true } : { door: false, open_delay_ms: 0 }), "door"));
      // The lock and opening command are meaningful only with a door, so an
      // optimistic door toggle reveals them in the same popup before its write settles.
      if (attrs.door) {
        controls.appendChild(this.attrCheck(
          i18n.t('lockedDefault'), attrs.locked, (v) => submit({ locked: v }), "locked",
        ));
        controls.appendChild(this.attrText(
          i18n.t('openingCommand'), attrs.openCmd, this.openCmdPlaceholder(dir), (v) => submit(v ? { open_cmd: v } : { open_cmd: "", open_delay_ms: 0 }), "open_cmd",
        ));
        controls.appendChild(this.attrDelayNumber(
          i18n.t('openingDelay'), attrs.openDelayMS, (v) => submit({ open_delay_ms: v }), "open_delay_ms",
        ));
      }
      controls.appendChild(this.attrCheck(
        i18n.t('noRoute'), attrs.noRoute, (v) => submit({ no_route: v }), "no_route",
      ));

      const summary = attrsSummary(attrs, dir, this.doorOpen, i18n);
      if (summary) {
        const line = document.createElement("div");
        line.className = "map-edge-menu__prov";
        line.textContent = summary;
        controls.appendChild(line);
      }
      controls.setAttribute("aria-busy", String(state.pending));
      this.updateAttrMenuPending(box);
      const menu = box.closest<HTMLElement>(".map-edge-menu");
      if (menu && menu === this.cellMenu && this.cellMenuAnchor) {
        this.placeCellMenu(menu, this.cellMenuAnchor.clientX, this.cellMenuAnchor.clientY);
      }
      if (!state.pending && state.focusKey) {
        controls.querySelector<HTMLElement>(`[data-map-edge-attr="${state.focusKey}"]`)?.focus();
        state.focusKey = null;
      }
    };
    render();
    return {
      sync(attrs: EdgeAttrs): void {
        state.base = { ...attrs };
        state.attrs = state.pendingPatch
          ? applyAttrPatch(state.base, state.pendingPatch)
          : state.base;
        render();
      },
    };
  }

  private updateAttrMenuPending(box: HTMLElement): void {
    const scope = box.closest<HTMLElement>(".map-edge-menu") ?? box;
    const busy = scope.querySelector('.map-edge-menu__attrs[aria-busy="true"]') !== null;
    scope.setAttribute("aria-busy", String(busy));
    const controls = scope.querySelectorAll<
      HTMLInputElement | HTMLButtonElement | HTMLSelectElement | HTMLTextAreaElement
    >("input, button, select, textarea");
    if (busy) {
      for (const control of controls) {
        if (!control.disabled) {
          control.disabled = true;
          control.dataset.mapAttrsPendingDisabled = "true";
        }
      }
      return;
    }
    for (const control of controls) {
      if (control.dataset.mapAttrsPendingDisabled === "true") {
        control.disabled = false;
        delete control.dataset.mapAttrsPendingDisabled;
      }
    }
  }

  // A labelled free-text attribute. It commits on blur / Enter and only when the
  // value actually changed, so opening the popup and closing it writes nothing and
  // pushes nothing onto the undo stack.
  private attrText(
    label: string,
    value: string,
    placeholder: string,
    commit: (v: string) => void,
    field?: string,
  ): HTMLElement {
    const wrap = document.createElement("label");
    wrap.className = "map-edge-menu__attr";
    const cap = document.createElement("span");
    cap.textContent = label;
    wrap.appendChild(cap);
    const input = document.createElement("input");
    input.type = "text";
    if (field) input.dataset.mapEdgeAttr = field;
    input.value = value;
    input.placeholder = placeholder;
    let committed = false;
    const fire = (): void => {
      if (committed) return;
      const v = input.value.trim();
      if (v === value) return;
      committed = true;
      commit(v);
    };
    input.addEventListener("blur", fire);
    input.addEventListener("keydown", (e) => {
      if (e.key === "Enter") {
        e.preventDefault();
        fire();
      }
    });
    wrap.appendChild(input);
    return wrap;
  }

  // Routing weight accepts fractional costs, but a malformed/zero value must
  // remain local: the server has the same validation at its write boundary.
  private attrNumber(label: string, value: number, commit: (v: number) => void, field?: string): HTMLElement {
    const i18n = this.i18n ?? createMapperI18n('en');
    const wrap = document.createElement("label");
    wrap.className = "map-edge-menu__attr";
    const cap = document.createElement("span");
    cap.textContent = label;
    wrap.appendChild(cap);
    const input = document.createElement("input");
    input.type = "number";
    if (field) input.dataset.mapEdgeAttr = field;
    input.min = "0";
    input.step = "any";
    input.value = String(value);
    let committedValue = value;
    const fire = (): void => {
      const next = Number(input.value);
      if (!Number.isFinite(next) || next <= 0) {
        input.setCustomValidity(i18n.t('weightPositive'));
        input.reportValidity();
        return;
      }
      input.setCustomValidity("");
      if (next !== committedValue) {
        committedValue = next;
        commit(next);
      }
    };
    input.addEventListener("blur", fire);
    input.addEventListener("keydown", (e) => {
      if (e.key === "Enter") {
        e.preventDefault();
        fire();
      }
    });
    wrap.appendChild(input);
    return wrap;
  }

  private attrDelayNumber(label: string, value: number, commit: (v: number) => void, field?: string): HTMLElement {
    const i18n = this.i18n ?? createMapperI18n('en');
    const wrap = document.createElement("label");
    wrap.className = "map-edge-menu__attr";
    const cap = document.createElement("span");
    cap.textContent = label;
    wrap.appendChild(cap);
    const input = document.createElement("input");
    input.type = "number";
    input.min = "0";
    input.max = "30000";
    input.step = "100";
    input.value = String(value);
    if (field) input.dataset.mapEdgeAttr = field;
    let committedValue = value;
    const fire = (): void => {
      const next = Number(input.value);
      if (!Number.isInteger(next) || next < 0 || next > 30000) {
        input.setCustomValidity(i18n.t('openingDelayRange'));
        input.reportValidity();
        return;
      }
      input.setCustomValidity("");
      if (next !== committedValue) {
        committedValue = next;
        commit(next);
      }
    };
    input.addEventListener("blur", fire);
    input.addEventListener("keydown", (e) => {
      if (e.key === "Enter") {
        e.preventDefault();
        fire();
      }
    });
    wrap.appendChild(input);
    return wrap;
  }

  // The placeholder of "команда открытия": what a route WOULD send if the operator
  // leaves the field empty. When the room format describes no door verb there is no
  // such command, and the placeholder says that rather than inviting the operator to
  // expect one.
  private openCmdPlaceholder(dir: string): string {
    const i18n = this.i18n ?? createMapperI18n('en');
    if (!dir) return i18n.t('enterOpening');
    return this.doorOpen
      ? renderDefaultOpen(this.doorOpen, dir)
      : i18n.t('openingRequired');
  }

  private attrCheck(
    label: string,
    value: boolean,
    commit: (v: boolean) => void,
    field?: string,
  ): HTMLElement {
    const wrap = document.createElement("label");
    wrap.className = "map-edge-menu__toggle";
    const cb = document.createElement("input");
    cb.type = "checkbox";
    if (field) cb.dataset.mapEdgeAttr = field;
    cb.checked = value;
    cb.addEventListener("change", () => commit(cb.checked));
    wrap.appendChild(cb);
    const text = document.createElement("span");
    text.textContent = label;
    wrap.appendChild(text);
    return wrap;
  }

  // POST one face's attribute patch. Only the control that moved is sent, so the two
  // halves of a door — or two people editing them — cannot clobber each other's
  // fields (the backend treats an omitted attribute as "leave it alone").
  private async writeEdgeAttrs(
    side: EdgeSide,
    patch: AttrPatch,
  ): Promise<boolean> {
    if (this.config.sessionID == null) {
      this.setStatus(this.i18n.t('noSessionEdge'));
      return false;
    }
    const key = JSON.stringify(["grid", side.from.z, side.from.x, side.from.y, side.from.l, side.dir]);
    return this.enqueueAttrWrite(key, async (isLatest) => {
      try {
        const res = await fetchWithToken(
          `/api/sessions/${this.config.sessionID}/map-edge-attrs`,
          {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({
              zone: side.from.z,
              x: side.from.x,
              y: side.from.y,
              l: side.from.l,
              dir: side.dir,
              ...patch,
            }),
          },
        );
        if (!res.ok) throw new Error(await res.text());
        const data: { ok?: boolean; reason?: string; forked_to?: number } =
          await res.json();
        if (!data.ok) {
          if (isLatest()) this.setStatus(this.i18n.t('attrSaveFailed', { reason: data.reason ?? '?' }), {
            sticky: true,
          });
          return false;
        }
        let status = `${side.fromLabel} → ${side.toLabel}: ${describeAttrPatch(patch, side.dir, this.doorOpen, this.i18n)}`;
        if (data.forked_to != null) status += ` ${this.i18n.t('mapForked')}`;
        if (isLatest()) this.setStatus(`${status} · ${this.i18n.t('undoHint')}`, {
          sticky: true,
        });
        return true;
      } catch (err) {
        if (isLatest()) this.setStatus(
          this.i18n.t('attrFailed', { error: err instanceof Error ? err.message : String(err) }),
        );
        return false;
      }
    });
  }

  private async writePortal(
    room: SlimRoom,
    seam: SeamTarget | null,
    value: { command: string; target: { zone: string; x: number; y: number; l: number }; attrs?: AttrPatch },
  ): Promise<void> {
    if (this.config.sessionID == null) { this.setStatus(this.i18n.t('noSessionPortal')); return; }
    const generation = ++this.portalWriteGeneration;
    const isLatest = (): boolean => !this.disposed && generation === this.portalWriteGeneration;
    try {
      const res = await fetchWithToken(`/api/sessions/${this.config.sessionID}/map-portals`, {
        method: seam ? "PATCH" : "POST", headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ zone: room.z, x: room.x, y: room.y, l: room.l, ...(seam ? { order: seam.order, ...portalExpectation(seam) } : {}), command: value.command, target: value.target, ...value.attrs }),
      });
      if (!res.ok) throw new Error(await res.text());
      const data: { ok?: boolean; reason?: string; forked_to?: number } = await res.json();
      if (!data.ok) {
        if (isLatest()) this.setStatus(this.i18n.t('portalNotSaved', { reason: data.reason ?? '?' }), { sticky: true });
        return;
      }
      if (isLatest()) this.setStatus(`${seam ? this.i18n.t('portalUpdated') : this.i18n.t('portalCreated')}${data.forked_to != null ? ` ${this.i18n.t('mapForked')}` : ''}`, { sticky: true });
    } catch (err) {
      if (isLatest()) this.setStatus(this.i18n.t('portalWriteFailed', { error: err instanceof Error ? err.message : String(err) }), { sticky: true });
    }
  }

  private async deletePortal(room: SlimRoom, seam: SeamTarget): Promise<void> {
    if (this.config.sessionID == null) { this.setStatus(this.i18n.t('noSessionPortal')); return; }
    const generation = ++this.portalWriteGeneration;
    const isLatest = (): boolean => !this.disposed && generation === this.portalWriteGeneration;
    try {
      const res = await fetchWithToken(`/api/sessions/${this.config.sessionID}/map-portals`, {
        method: "DELETE", headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ zone: room.z, x: room.x, y: room.y, l: room.l, order: seam.order, ...portalExpectation(seam) }),
      });
      if (!res.ok) throw new Error(await res.text());
      const data: { ok?: boolean; reason?: string } = await res.json();
      if (!data.ok) {
        if (isLatest()) this.setStatus(this.i18n.t('portalNotDeleted', { reason: data.reason ?? '?' }), { sticky: true });
        return;
      }
      if (isLatest()) this.setStatus(this.i18n.t('portalDeleted'), { sticky: true });
    } catch (err) {
      if (isLatest()) this.setStatus(this.i18n.t('portalDeleteFailed', { error: err instanceof Error ? err.message : String(err) }));
    }
  }

  private async writePortalAttrs(room: SlimRoom, seam: SeamTarget, patch: AttrPatch): Promise<boolean> {
    if (this.config.sessionID == null) {
      this.setStatus(this.i18n.t('noSessionPortal'));
      return false;
    }
    const key = JSON.stringify(["portal", room.z, room.x, room.y, room.l, seam.order]);
    return this.enqueueAttrWrite(key, async (isLatest) => {
      try {
        const res = await fetchWithToken(`/api/sessions/${this.config.sessionID}/map-portals`, {
          method: "PATCH",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({
            zone: room.z, x: room.x, y: room.y, l: room.l, order: seam.order, ...portalExpectation(seam), ...patch,
          }),
        });
        if (!res.ok) throw new Error(await res.text());
        const data: { ok?: boolean; reason?: string; forked_to?: number } = await res.json();
        if (!data.ok) {
          if (isLatest()) this.setStatus(this.i18n.t('portalAttrSaveFailed', { reason: data.reason ?? '?' }), { sticky: true });
          return false;
        }
        let status = `${room.h || this.i18n.t('cell')} → ${seam.zone}: ${describeAttrPatch(patch, seamDirection(seam.command), this.doorOpen, this.i18n)}`;
        if (data.forked_to != null) status += ` ${this.i18n.t('mapForked')}`;
        if (isLatest()) this.setStatus(`${status} · ${this.i18n.t('undoHint')}`, { sticky: true });
        return true;
      } catch (err) {
        if (isLatest()) this.setStatus(this.i18n.t('portalAttrFailed', { error: err instanceof Error ? err.message : String(err) }));
        return false;
      }
    });
  }

  private async writeSeamAttrs(room: SlimRoom, seam: SeamTarget, patch: AttrPatch): Promise<boolean> {
    if (this.config.sessionID == null) {
      this.setStatus(this.i18n.t('noSessionSeam'));
      return false;
    }
    const key = JSON.stringify([
      "seam", room.z, room.x, room.y, room.l, seam.order,
    ]);
    return this.enqueueAttrWrite(key, async (isLatest) => {
      try {
        const res = await fetchWithToken(
          `/api/sessions/${this.config.sessionID}/map-edge-attrs`,
          {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({
              zone: room.z,
              x: room.x,
              y: room.y,
              l: room.l,
              seam: { target_zone: seam.zone, target_tag: seam.tag, command: seam.command, order: seam.order },
              ...patch,
            }),
          },
        );
        if (!res.ok) throw new Error(await res.text());
        const data: { ok?: boolean; reason?: string; forked_to?: number } = await res.json();
        if (!data.ok) {
          if (isLatest()) this.setStatus(this.i18n.t('seamAttrSaveFailed', { reason: data.reason ?? '?' }), { sticky: true });
          return false;
        }
        let status = `${room.h || this.i18n.t('cell')} → ${seam.zone}: ${describeAttrPatch(patch, seamDirection(seam.command), this.doorOpen, this.i18n)}`;
        if (data.forked_to != null) status += ` ${this.i18n.t('mapForked')}`;
        if (isLatest()) this.setStatus(`${status} · ${this.i18n.t('undoHint')}`, { sticky: true });
        return true;
      } catch (err) {
        if (isLatest()) this.setStatus(this.i18n.t('seamAttrFailed', { error: err instanceof Error ? err.message : String(err) }));
        return false;
      }
    });
  }

  private enqueueAttrWrite(
    key: string,
    write: (isLatest: () => boolean) => Promise<boolean>,
  ): Promise<boolean> {
    const generation = (this.attrWriteGeneration.get(key) ?? 0) + 1;
    this.attrWriteGeneration.set(key, generation);
    const previous = this.attrWriteTail.get(key) ?? Promise.resolve();
    const request = previous.then(() => write(
      () => !this.disposed && this.attrWriteGeneration.get(key) === generation,
    ));
    const tail = request.then(() => undefined, () => undefined);
    this.attrWriteTail.set(key, tail);
    void tail.then(() => {
      if (this.attrWriteTail.get(key) === tail) {
        this.attrWriteTail.delete(key);
        if (this.attrWriteGeneration.get(key) === generation) {
          this.attrWriteGeneration.delete(key);
        }
      }
    });
    return request;
  }

  // POST one directed mark. The endpoint is always one-way: the popup shows both
  // halves, so writing both at once would silently move a checkbox the operator
  // did not touch.
  private async writeEdgeMark(side: EdgeSide, mark: EdgeMark): Promise<void> {
    this.closeCellMenu();
    if (this.config.sessionID == null) {
      this.setStatus(this.i18n.t('noSessionMark'));
      return;
    }
    try {
      const res = await fetchWithToken(
        `/api/sessions/${this.config.sessionID}/map-mark-edge`,
        {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({
            zone: side.from.z,
            x: side.from.x,
            y: side.from.y,
            l: side.from.l,
            dir: side.dir,
            mark,
          }),
        },
      );
      if (!res.ok) throw new Error(await res.text());
      const data: { ok?: boolean; reason?: string; forked_to?: number } =
        await res.json();
      if (!data.ok) {
        this.setStatus(this.i18n.t('edgeMarkFailed', { reason: data.reason ?? '?' }), {
          sticky: true,
        });
        return;
      }
      const what =
        mark === "open"
          ? this.i18n.t('markHidden')
          : mark === "blocked"
            ? this.i18n.t('markBlocked')
            : this.i18n.t('markAuto');
      let status = `${side.fromLabel} → ${side.toLabel}: ${what}`;
      if (data.forked_to != null) status += ` ${this.i18n.t('mapForked')}`;
      this.setStatus(`${status} · ${this.i18n.t('undoHint')}`, {
        sticky: true,
      });
    } catch (err) {
      this.setStatus(
        this.i18n.t('edgeMarkError', { error: err instanceof Error ? err.message : String(err) }),
      );
    }
  }

  // Insert the menu into the pane and place it so the WHOLE menu stays visible.
  // The menu MUST be in the DOM before measuring — its size depends on which
  // items were built (the record/undo items make it taller than before). We
  // clamp against the PANE ROOT's box, not the viewport: .map-pane is the menu's
  // containing block (CSS gives it position:relative) and the surrounding
  // .column/.panes-container use overflow:hidden, so anything outside the pane
  // would be clipped away rather than merely overlapping.
  private placeCellMenu(
    menu: HTMLElement,
    clientX: number,
    clientY: number,
  ): void {
    this.cellMenuAnchor = { clientX, clientY };
    const alreadyMounted = menu.parentElement === this.root;
    // Park it off-screen for the measuring pass so a mis-placed frame is never
    // painted at the raw click point. An existing disclosure menu stays visible:
    // visibility:hidden would blur its focused toggle during remeasurement.
    if (!alreadyMounted) menu.style.visibility = "hidden";
    menu.style.left = "0px";
    menu.style.top = "0px";
    // A disclosure may have been measured while collapsed. Remove its old cap
    // before remeasuring so expansion can claim the full pane height and scroll.
    menu.style.maxHeight = "";
    // Re-appending an already-mounted disclosure resets focus in its subtree.
    if (!alreadyMounted) this.root.appendChild(menu);
    this.cellMenu = menu;

    const bounds = this.root.getBoundingClientRect();
    const size = menu.getBoundingClientRect();
    const { left, top, maxHeight } = clampMenuPosition(
      { x: clientX - bounds.left, y: clientY - bounds.top },
      { width: size.width, height: size.height },
      { width: bounds.width, height: bounds.height },
    );
    menu.style.left = `${left}px`;
    menu.style.top = `${top}px`;
    // A menu taller than the pane scrolls instead of losing items off the edge.
    menu.style.maxHeight = `${maxHeight}px`;
    menu.style.visibility = "";
  }

  // Dismiss the open menu on Esc or an outside click. Esc works at once: the menu
  // is already on screen, and a timer can run tens of milliseconds late on a busy
  // page (the browser runs input before timers), so a deferred key listener let
  // an early Esc pass and left the menu open. Only the outside-click listener
  // waits a tick, so the click that opened the menu does not close it again.
  private armMenuDismissal(menu: HTMLElement): void {
    document.addEventListener("keydown", this.onMenuKeydown, true);
    setTimeout(() => {
      if (this.disposed || this.cellMenu !== menu) return;
      document.addEventListener("mousedown", this.onOutsideMenuClick, true);
    }, 0);
  }

  private onOutsideMenuClick = (e: MouseEvent): void => {
    if (this.cellMenu && !this.cellMenu.contains(e.target as Node)) {
      this.closeCellMenu();
    }
  };

  private onMenuKeydown = (e: KeyboardEvent): void => {
    if (e.key === "Escape") this.closeCellMenu();
  };

  private reconcileCellMenu(): void {
    if (this.cellMenu && this.cellMenuValid && !this.cellMenuValid()) {
      this.closeCellMenu();
    }
  }

  private closeCellMenu(): void {
    document.removeEventListener("mousedown", this.onOutsideMenuClick, true);
    document.removeEventListener("keydown", this.onMenuKeydown, true);
    this.cellMenuValid = null;
    this.cellMenuAnchor = null;
    this.lostCellMenu = null;
    if (this.cellMenu) {
      this.cellMenu.remove();
      this.cellMenu = null;
    }
  }

  private menuButton(label: string, onClick: () => void): HTMLButtonElement {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "map-cell-menu__item";
    btn.textContent = label;
    btn.addEventListener("click", () => {
      this.closeCellMenu();
      onClick();
    });
    return btn;
  }

  // Compute a client-side route for insertion, or start the server-owned paced
  // walk to `cell`. Soft edge cases are handled inline.
  // Returns whether a walk started ("send").
  private async routeToCell(
    cell: { z: string; x: number; y: number; l: number },
    target: { h: string },
    action: "insert" | "send",
    opts: { stopBeforeHazard?: boolean } = {},
  ): Promise<boolean> {
    // An unnamed room (a placeholder) is "cell" here, as in its menu's
    // «Go here: cell» — never an empty «».
    const room = { h: target.h || this.i18n.t('cell') };
    if (this.config.sessionID == null) {
      this.setStatus(this.i18n.t('noSessionRoute'));
      return false;
    }
    try {
      if (action === "send") {
        const res = await fetchWithToken(
          `/api/sessions/${this.config.sessionID}/map-walk`,
          {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({
              to: { zone: cell.z, x: cell.x, y: cell.y, l: cell.l },
              ...(opts.stopBeforeHazard ? { stop_before_hazard: true } : {}),
            }),
          },
        );
        if (!res.ok) throw new Error(await res.text());
        const state = normalizeWalkState(await res.json());
        this.onMapWalk(state);
        if (!state.active) {
          if (!state.reason) this.setStatus(this.i18n.t('routeStartFailed'));
          return false;
        }
        const note = state.conditions && state.conditions.length > 0
          ? this.i18n.t('routeThroughConditional', { conditions: state.conditions.join(", ") })
          : "";
        // A walk that already ended (its terminal state can overtake this
        // reply) leaves no progress line behind.
        if (!this.walk.active) {
          // A completed walk leaves the note; a failed one has already shown
          // its reason, which the note joins rather than replaces.
          if (note) {
            const ended = this.walk;
            const failed = !!ended.reason && ended.reason_code !== WALK_COMPLETED_CODE && ended.reason !== "completed";
            this.setStatus(failed ? `${ended.reason} · ${note}` : note);
          }
          return true;
        }
        // From here on map_walk messages of this job move the line on.
        this.walkStatusRoom = room.h;
        this.walkStatusJob = state.job_id ?? 0;
        this.walkStatusNote = note;
        const latest = this.walk.job_id === state.job_id ? this.walk : state;
        this.setStatus(this.walkStatusLine(latest));
        this.walkStatus = this.statusText.textContent ?? "";
        return true;
      }
      const res = await fetchWithToken(
        `/api/sessions/${this.config.sessionID}/map-path`,
        {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({
            to: { zone: cell.z, x: cell.x, y: cell.y, l: cell.l },
          }),
        },
      );
      if (!res.ok) throw new Error(await res.text());
      const data: MapPathResponse = await res.json();
      if (!data.reachable) {
        const reason = data.dt
          ? this.i18n.t('targetDeathTrap')
          : data.reason || this.i18n.t('routeMissing');
        // A route blocked ONLY by the player's own "не водить сюда" marks is not a
        // hole in the map, and must not read like one — otherwise they go looking
        // for a passage that is right there and that they closed themselves.
        if (data.vetoed_only) {
          this.setStatus(this.i18n.t('noRouteColon', { room: room.h, reason }), {
            sticky: true,
          });
          return false;
        }
        if (data.trap_only) {
          this.setStatus(reason, { sticky: true });
          return false;
        }
        this.setStatus(this.i18n.t('noRouteDash', { room: room.h, reason }));
        return false;
      }
      const dirs = data.directions ?? [];
      if (data.here || dirs.length === 0) {
        this.setStatus(this.i18n.t('alreadyAt', { room: room.h }));
        return false;
      }
      const through = data.conditional_traps ?? [];
      const throughNote = through.length > 0
        ? ` · ${this.i18n.t('routeThroughConditional', { conditions: [...new Set(through.map((c) => dtConditionText(c)))].join(", ") })}`
        : "";
      if (action === "insert") {
        if ((data.delayed_openings ?? 0) > 0) {
          this.setStatus(this.i18n.t('routeDelayNeedsWalker', { milliseconds: data.open_delay_ms ?? 0 }), { sticky: true });
          return false;
        }
        const walk = dirs.join(";");
        if (this.config.setInputText) {
          this.config.setInputText(walk);
          const fallbackSummary = `${dirs.length} ${this.i18n.plural('step', dirs.length)}`;
          let status = this.i18n.t('routeInput', { room: room.h, summary: data.summary ?? fallbackSummary });
          if (data.locked)
            status += ` · ${this.i18n.plural('lockedWarning', data.locked)}`;
          if (data.dt) status += ` ${this.i18n.t('deathTrapPath')}`;
          status += throughNote;
          this.setStatus(status, { autoHide: !data.locked && !data.dt && throughNote === "" });
        } else {
          let status = this.i18n.t('routePath', { room: room.h, path: walk });
          if (data.locked)
            status += ` · ${this.i18n.plural('lockedWarning', data.locked)}`;
          if (data.dt) status += ` ${this.i18n.t('deathTrapPath')}`;
          status += throughNote;
          this.setStatus(status, { autoHide: !data.locked && !data.dt && throughNote === "" });
        }
        return false;
      }
    } catch (err) {
      this.setStatus(
        this.i18n.t('routeFailed', { error: err instanceof Error ? err.message : String(err) }),
      );
    }
    return false;
  }

  // POST the yellow exit-diff to the map-cell-patch endpoint so the live-observed
  // exits are written into the tracker's current map cell. On success the server
  // reloads the tracker index and broadcasts rooms_changed, which triggers our
  // reload() — so the edge becomes known (next visit → green).
  private async patchCellFromLive(pos: PlayerPosition): Promise<void> {
    if (this.config.sessionID == null) {
      this.setStatus(this.i18n.t('noSessionUpdate'));
      return;
    }
    const { add_exits, remove_exits } = cellPatchPayload(pos);
    await this.postCellPatch(pos, add_exits, remove_exits);
  }

  // The menu was built from an older position. Re-derive at click time and write
  // only directions that are STILL new on the cell the player still stands in
  // (with a block that describes it, so never on 🔴 or an ambiguous hold). A stale
  // offer does nothing: the menu has already closed, as every item click does.
  private async addNewExitIfStillCurrent(
    cell: { z: string; x: number; y: number; l: number },
    offered: string[],
  ): Promise<void> {
    const pos = this.lastPosition;
    if (!pos || !isCurrentCell(pos, cell) || pos.confidence === 'red') return;
    const now = this.currentNewExit();
    const dirs = now ? offered.filter((d) => now.dirs.includes(d)) : [];
    if (dirs.length === 0) return;
    await this.postCellPatch(pos, dirs, []);
  }

  private async postCellPatch(pos: PlayerPosition, add_exits: string[], remove_exits: string[]): Promise<void> {
    if (this.config.sessionID == null) {
      this.setStatus(this.i18n.t('noSessionUpdate'));
      return;
    }
    if (add_exits.length === 0 && remove_exits.length === 0) {
      this.setStatus(this.i18n.t('noChanges'));
      return;
    }
    try {
      const res = await fetchWithToken(
        `/api/sessions/${this.config.sessionID}/map-cell-patch`,
        {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({
            zone: pos.zone,
            x: pos.x,
            y: pos.y,
            l: pos.l,
            add_exits,
            remove_exits,
          }),
        },
      );
      if (!res.ok) throw new Error(await res.text());
      const data: { ok?: boolean; reason?: string } = await res.json();
      if (!data.ok) {
        this.setStatus(this.i18n.t('updateFailedReason', { reason: data.reason ?? '?' }));
        return;
      }
      this.setStatus(this.i18n.t('cellUpdated'), { sticky: true });
    } catch (err) {
      this.setStatus(
        this.i18n.t('updateFailed', { error: err instanceof Error ? err.message : String(err) }),
      );
    }
  }

  // POST the «Записать комнату» autorecord: write the room the player is
  // standing in into the map from the live room text. The backend takes the
  // coord from its own tracker (we send ours only so it can refuse a mismatch),
  // re-anchors onto the cell, and broadcasts rooms_changed — which drives our
  // reload(), turning a candidate cell into a real room. Soft failures come back
  // as 200 + {applied:false, reason}.
  private async recordRoom(cell: {
    z: string;
    x: number;
    y: number;
    l: number;
  }): Promise<void> {
    if (this.config.sessionID == null) {
      this.setStatus(this.i18n.t('noSessionRecord'));
      return;
    }
    try {
      const res = await fetchWithToken(
        `/api/sessions/${this.config.sessionID}/map-record-room`,
        {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({
            zone: cell.z,
            x: cell.x,
            y: cell.y,
            l: cell.l,
          }),
        },
      );
      if (!res.ok) throw new Error(await res.text());
      const data: {
        applied?: boolean;
        created?: boolean;
        reason?: string;
        forked_to?: number;
        touches?: Array<{
          dir: string;
          hint: string;
          back_link: boolean;
        }>;
      } = await res.json();
      if (!data.applied) {
        this.setStatus(this.i18n.t('recordFailed', { reason: data.reason ?? '?' }), {
          sticky: true,
        });
        return;
      }
      let status = data.created ? this.i18n.t('roomRecorded') : this.i18n.t('roomUpdated');
      if (data.forked_to != null) status += ` ${this.i18n.t('mapForked')}`;
      // Report which neighbours the written exits now connect to. A one-sided
      // edge (back_link=false) exists ONLY because this record asserted it, so
      // it is the one worth eyeballing — flag those explicitly.
      const touches = data.touches ?? [];
      if (touches.length > 0) {
        const parts = touches.map(
          (t) =>
            `${t.dir}→${t.hint || '?'}${t.back_link ? '' : ` ${this.i18n.t('oneWay')}`}`,
        );
        status += ` · ${this.i18n.t('links', { links: parts.join(', ') })}`;
      }
      this.setStatus(`${status} · ${this.i18n.t('undoHint')}`, {
        sticky: true,
      });
    } catch (err) {
      this.setStatus(
        this.i18n.t('recordError', { error: err instanceof Error ? err.message : String(err) }),
      );
    }
  }

  // POST the undo of the last topology write on the session's active map set.
  // The journal is per-map-set (not per-pane), so this reverses whatever landed
  // last — including a write an agent made over MCP.
  private async undoMapWrite(): Promise<void> {
    if (this.config.sessionID == null) {
      this.setStatus(this.i18n.t('noSessionUndo'));
      return;
    }
    try {
      const res = await fetchWithToken(
        `/api/sessions/${this.config.sessionID}/map-undo`,
        {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: "{}",
        },
      );
      if (!res.ok) throw new Error(await res.text());
      const data: {
        applied?: boolean;
        nothing_to_undo?: boolean;
        label?: string;
        reason?: string;
        zone?: string;
        x?: number;
        y?: number;
        l?: number;
        reanchored?: boolean;
      } = await res.json();
      if (data.nothing_to_undo) {
        this.setStatus(this.i18n.t('nothingUndo'), { sticky: true });
        return;
      }
      if (!data.applied) {
        this.setStatus(this.i18n.t('undoNotApplied', { reason: data.reason ?? '?' }), {
          sticky: true,
        });
        return;
      }
      // Undo reverses whatever landed LAST on the map set — possibly an MCP
      // agent's write, not the user's — so always show which cell it touched.
      const at =
        data.zone != null
          ? ` @ ${data.zone} ${data.x},${data.y},${data.l}`
          : "";
      const re = data.reanchored ? ` · ${this.i18n.t('positionRestored')}` : '';
      this.setStatus(
        this.i18n.t('undone', { change: data.label ?? this.i18n.t('lastChange'), at, position: re }),
        {
          sticky: true,
        },
      );
    } catch (err) {
      this.setStatus(
        this.i18n.t('undoFailed', { error: err instanceof Error ? err.message : String(err) }),
      );
    }
  }

  // --- search ------------------------------------------------------------

  private onSearch(): void {
    this.cancelMapSearch();
    const query = this.searchInput.value.trim();
    const folded = query.toLocaleLowerCase();
    const localRooms = this.zoneCache.get(this.currentZone) || [];
    this.renderSearchResults(localRooms
      .filter((room) => folded && room.h.toLocaleLowerCase().includes(folded))
      .slice(0, 8));
    if (!query) return;

    const generation = ++this.searchGeneration;
    this.searchTimer = window.setTimeout(() => {
      this.searchTimer = null;
      void this.fetchMapSearch(query, generation);
    }, 150);
  }

  private cancelMapSearch(): void {
    if (this.searchTimer !== null) {
      window.clearTimeout(this.searchTimer);
      this.searchTimer = null;
    }
    this.searchRequest?.abort();
    this.searchRequest = null;
    this.searchGeneration++;
  }

  private async fetchMapSearch(query: string, generation: number): Promise<void> {
    const mapSetID = this.mapSetID;
    if (mapSetID == null || !this.searchPopover) return;
    const controller = new AbortController();
    this.searchRequest = controller;
    try {
      const params = new URLSearchParams({
        q: query,
        limit: "20",
        prefer_zone: this.currentZone,
      });
      const res = await fetchWithToken(
        `/api/map-sets/${mapSetID}/rooms/search?${params}`,
        { signal: controller.signal },
      );
      if (!res.ok) throw new Error(await res.text());
      const hits: MapRoomSearchResult[] = await res.json();
      if (
        this.disposed || generation !== this.searchGeneration ||
        mapSetID !== this.mapSetID || !this.searchPopover
      ) return;
      this.renderSearchResults(hits);
      if (hits.length === 0) this.setStatus(this.i18n.t('noRoomMatch', { query }));
    } catch (err) {
      if (controller.signal.aborted) return;
      this.setStatus(this.i18n.t('searchFailed', { error: err instanceof Error ? err.message : String(err) }));
    } finally {
      if (this.searchRequest === controller) this.searchRequest = null;
    }
  }

  private renderSearchResults(candidates: MapRoomSearchResult[]): void {
    if (!this.searchResults) return;
    this.searchResults.innerHTML = "";
    for (const candidate of candidates) {
      const button = document.createElement("button");
      button.type = "button";
      const name = candidate.h || this.i18n.t('unnamed');
      const summary = document.createElement("span");
      summary.textContent = `${name} — ${candidate.z} (${candidate.x},${candidate.y},${candidate.l})`;
      button.appendChild(summary);
      const description = candidate.desc?.trim();
      if (description) {
        const excerpt = document.createElement("small");
        excerpt.textContent = description.length > 140 ? `${description.slice(0, 139)}…` : description;
        excerpt.title = description;
        button.appendChild(excerpt);
      }
      button.addEventListener("click", () => void this.openSearchResult(candidate));
      this.searchResults.appendChild(button);
    }
  }

  private async openSearchResult(candidate: MapRoomSearchResult): Promise<void> {
    this.closeSearchPopover();
    const rooms = await this.showZone(
      candidate.z,
      { resetView: true },
      this.nextLoadGeneration(),
    );
    if (!rooms) return;
    this.renderer.setLevel(candidate.l);
    this.buildFloorStack();
    this.renderer.centerOn(candidate.x, candidate.y, candidate.l);
    this.setStatus(this.i18n.t('foundRoom', { room: candidate.h, zone: candidate.z }));
  }

  // --- first anchor in an empty map set ---------------------------------

  private async startMappingHere(): Promise<void> {
    if (this.config.sessionID == null) return;
    const { value: zone, error } = canonicalZoneName(this.startZoneInput.value, this.i18n);
    if (error) {
      this.setStatus(this.i18n.t('startMappingFailed', { error }));
      return;
    }
    this.startButton.disabled = true;
    try {
      const res = await fetchWithToken(
        `/api/sessions/${this.config.sessionID}/map-anchor`,
        {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ zone, x: 0, y: 0, l: 0 }),
        },
      );
      if (!res.ok) throw new Error(await res.text());
      const data: { ok?: boolean; reason?: string } = await res.json();
      if (!data.ok) throw new Error(data.reason ?? "?");
      // The room_position broadcast shows the zone (applyPosition); say what
      // to do next until it does.
      this.startState.hidden = true;
      this.setStatus(this.i18n.t('startMappingDone', { zone }));
    } catch (err) {
      this.setStatus(
        this.i18n.t('startMappingFailed', { error: err instanceof Error ? err.message : String(err) }),
      );
    } finally {
      this.startButton.disabled = false;
    }
  }

  // --- "Я здесь" re-anchor (invoked from the cell menu) ------------------

  private async anchorHere(room: SlimRoom): Promise<void> {
    if (this.config.sessionID == null) {
      this.setStatus(this.i18n.t('noSessionAnchor'));
      return;
    }
    try {
      const res = await fetchWithToken(
        `/api/sessions/${this.config.sessionID}/map-anchor`,
        {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({
            zone: room.z,
            x: room.x,
            y: room.y,
            l: room.l,
          }),
        },
      );
      if (!res.ok) throw new Error(await res.text());
      // map-anchor answers 200 {ok:false, reason} when the session is not
      // connected or has no active map set: that is a refusal, not an anchor.
      const data: { ok?: boolean; reason?: string } = await res.json();
      if (!data.ok) throw new Error(data.reason ?? "?");
      this.setStatus(this.i18n.t('anchored', { room: room.h }));
    } catch (err) {
      this.setStatus(
        this.i18n.t('anchorFailed', { error: err instanceof Error ? err.message : String(err) }),
      );
    }
  }

  // --- tooltip -----------------------------------------------------------

  private showTip(
    room: SlimRoom | null,
    clientX: number,
    clientY: number,
  ): void {
    if (!room) {
      this.tip.style.opacity = "0";
      return;
    }
    const rect = this.root.getBoundingClientRect();
    this.tip.style.left = `${clientX - rect.left}px`;
    this.tip.style.top = `${clientY - rect.top}px`;
    this.tip.style.opacity = "1";
    const dirs = room.e.join(" ") || "—";
    const name = room.p ? room.h || this.i18n.t('corridor') : room.h || (room.ph ? this.i18n.t('unnamed') : room.h);
    const parts = [`<div class="map-tip__name">${esc(name)}</div>`];
    parts.push(
      `<div class="map-tip__row">${esc(this.i18n.t('tipDetails', { tag: room.t ?? '—', level: room.l, exits: dirs }))}</div>`,
    );
    const trap = this.renderer.trapState(room, room.s);
    if (trap === "deadly")
      parts.push(`<div class="map-tip__row map-tip__dt">${esc(this.i18n.t('tipDeathTrap'))}</div>`);
    else if (trap !== "none") {
      const cond = this.renderer.deathTrapCondition(room, room.s);
      const text = this.i18n.t('tipDeathTrapCond', {
        condition: cond ? dtConditionText(cond) : "?",
        state: this.i18n.t(trap === "safe" ? 'tipDeathTrapSafeNow' : 'tipDeathTrapDeadlyNow'),
      });
      parts.push(`<div class="map-tip__row map-tip__dt map-tip__dt-cond${trap === "safe" ? " map-tip__dt-safe" : ""}">${esc(text)}</div>`);
    }
    if (room.ph)
      parts.push(`<div class="map-tip__row map-tip__placeholder">${esc(this.i18n.t('tipPlaceholder'))}</div>`);
    const known = this.knowledgeAt(room);
    if (known) {
      for (const row of tipKnowledgeRows(known, room.h, this.i18n)) {
        parts.push(`<div class="map-tip__row ${row.cls}">${esc(row.text)}</div>`);
      }
    }
    if (room.se.length > 0)
      parts.push(
        `<div class="map-tip__row map-tip__seam">${esc(this.i18n.t('tipSeams', {
          count: room.se.length,
          seams: this.i18n.plural('seam', room.se.length),
          action: this.i18n.plural('seamAction', room.se.length),
        }))}</div>`,
      );
    this.tip.innerHTML = parts.join("");
  }

  // The tip of an empty coordinate with knowledge: its place and the short
  // knowledge rows (the same as a room's).
  private showCellTip(cell: { x: number; y: number; l: number }, clientX: number, clientY: number): void {
    const known = this.knowledgeAt(cell);
    if (!known) {
      this.tip.style.opacity = "0";
      return;
    }
    const rect = this.root.getBoundingClientRect();
    this.tip.style.left = `${clientX - rect.left}px`;
    this.tip.style.top = `${clientY - rect.top}px`;
    this.tip.style.opacity = "1";
    const parts = [`<div class="map-tip__name">${esc(this.i18n.t('tipEmptyCell', { x: cell.x, y: cell.y, l: cell.l }))}</div>`];
    for (const row of tipKnowledgeRows(known, this.i18n.t('cell'), this.i18n)) {
      parts.push(`<div class="map-tip__row ${row.cls}">${esc(row.text)}</div>`);
    }
    this.tip.innerHTML = parts.join("");
  }

  // `sticky` marks a message that must survive the reload the action itself
  // causes: a record/undo triggers rooms_changed -> reload() -> setStatus(""),
  // which would otherwise wipe the outcome the user needs to read. See
  // nextStatusState for the exact rules.
  private setStatus(
    text: string,
    opts?: { sticky?: boolean; autoHide?: boolean },
  ): void {
    const { apply, stickyAt } = nextStatusState(
      text,
      opts?.sticky === true,
      this.stickyStatusAt,
      Date.now(),
    );
    this.stickyStatusAt = stickyAt;
    if (!apply) return;
    this.clearStatusTimer();
    this.statusText.textContent = text;
    // A new status starts at its first line, not where a long old one was scrolled.
    this.statusText.scrollTop = 0;
    this.statusLine.style.display = text ? "" : "none";
    if (text && opts?.autoHide) this.scheduleStatusDismissal(text);
  }

  private scheduleStatusDismissal(text: string): void {
    const timer = window.setTimeout(() => {
      // A newer status clears and replaces this handle. The identity check
      // makes an already-queued callback harmless if it arrives late.
      if (this.disposed || this.statusTimer !== timer) return;
      this.statusTimer = null;
      if (this.statusText.textContent === text) this.dismissStatus();
    }, statusAutoHideDelay(text));
    this.statusTimer = timer;
  }

  private clearStatusTimer(): void {
    if (this.statusTimer === null) return;
    window.clearTimeout(this.statusTimer);
    this.statusTimer = null;
  }

  private dismissStatus(): void {
    this.clearStatusTimer();
    // Manual dismissal is authoritative, even for a sticky write outcome.
    this.stickyStatusAt = 0;
    this.statusText.textContent = "";
    this.statusLine.style.display = "none";
  }
}

function esc(s: string): string {
  return String(s).replace(
    /[&<>"]/g,
    (c) =>
      ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c] as string,
  );
}
