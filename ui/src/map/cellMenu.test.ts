import { describe, expect, it } from "vitest";

import {
  canRoute,
  cellPatchPayload,
  formatExitDiff,
  hasExitDiff,
  isCurrentCell,
  statusAutoHideDelay,
  statusHeaderText,
} from "./cellMenu";
import type { PlayerPosition } from "./types";

function pos(over: Partial<PlayerPosition> = {}): PlayerPosition {
  return {
    valid: true,
    zone: "Z",
    x: 0,
    y: 0,
    l: 0,
    confidence: "green",
    pendingMoves: 0,
    exitsAddedLive: [],
    exitsRemovedMap: [],
    ...over,
  };
}

describe("statusHeaderText", () => {
  it("shows the glyph + confidence, with reason when present", () => {
    expect(statusHeaderText(pos({ confidence: "green" }))).toBe("🟢 green");
    expect(
      statusHeaderText(pos({ confidence: "yellow", reason: "assumed cell" })),
    ).toBe("🟡 yellow · assumed cell");
    expect(statusHeaderText(pos({ confidence: "red", reason: "lost" }))).toBe(
      "🔴 red · lost",
    );
  });

  it("handles a null position", () => {
    expect(statusHeaderText(null)).toBe("⚪ no position");
  });
});

describe("hasExitDiff", () => {
  it("is true only when yellow AND a diff side is non-empty", () => {
    expect(
      hasExitDiff(pos({ confidence: "yellow", exitsAddedLive: ["U"] })),
    ).toBe(true);
    expect(
      hasExitDiff(pos({ confidence: "yellow", exitsRemovedMap: ["N"] })),
    ).toBe(true);
    // Yellow but no diff.
    expect(hasExitDiff(pos({ confidence: "yellow" }))).toBe(false);
    // Green with a diff (shouldn't happen, but gate on yellow).
    expect(
      hasExitDiff(pos({ confidence: "green", exitsAddedLive: ["U"] })),
    ).toBe(false);
    expect(hasExitDiff(null)).toBe(false);
  });
});

describe("formatExitDiff", () => {
  it("formats added + removed", () => {
    expect(
      formatExitDiff(pos({ exitsAddedLive: ["U"], exitsRemovedMap: ["N"] })),
    ).toBe("exits: +U live / −N map");
  });
  it("formats added only", () => {
    expect(formatExitDiff(pos({ exitsAddedLive: ["U", "D"] }))).toBe(
      "exits: +U+D live",
    );
  });
  it("formats removed only", () => {
    expect(formatExitDiff(pos({ exitsRemovedMap: ["N", "S"] }))).toBe(
      "exits: −N−S map",
    );
  });
  it("is empty with no diff", () => {
    expect(formatExitDiff(pos())).toBe("");
    expect(formatExitDiff(null)).toBe("");
  });
});

describe("canRoute", () => {
  it("requires a valid, non-red position", () => {
    expect(canRoute(pos({ confidence: "green" }))).toBe(true);
    expect(canRoute(pos({ confidence: "yellow" }))).toBe(true);
    expect(canRoute(pos({ confidence: "red" }))).toBe(false);
    expect(canRoute(pos({ valid: false }))).toBe(false);
    expect(canRoute(null)).toBe(false);
  });
});

describe("isCurrentCell", () => {
  it("matches the player's exact cell", () => {
    const p = pos({ zone: "Z", x: 2, y: 3, l: 1 });
    expect(isCurrentCell(p, { z: "Z", x: 2, y: 3, l: 1 })).toBe(true);
    expect(isCurrentCell(p, { z: "Z", x: 2, y: 3, l: 0 })).toBe(false);
    expect(isCurrentCell(p, { z: "Other", x: 2, y: 3, l: 1 })).toBe(false);
    expect(isCurrentCell(null, { z: "Z", x: 2, y: 3, l: 1 })).toBe(false);
  });
});

describe("statusAutoHideDelay", () => {
  it("keeps short statuses readable for the minimum duration", () => {
    expect(statusAutoHideDelay("Route to \"A\": N -> input")).toBe(5_000);
  });

  it("scales by Unicode code points rather than UTF-16 code units", () => {
    const text = "🙂".repeat(100);
    expect(statusAutoHideDelay(text)).toBe(8_000);
  });

  it("caps very long statuses at the maximum duration", () => {
    expect(statusAutoHideDelay("x".repeat(1_000))).toBe(20_000);
  });
});

describe("cellPatchPayload", () => {
  it("maps the tracker diff into add/remove exits", () => {
    expect(
      cellPatchPayload(pos({ exitsAddedLive: ["U"], exitsRemovedMap: ["N"] })),
    ).toEqual({ add_exits: ["U"], remove_exits: ["N"] });
    expect(cellPatchPayload(null)).toEqual({ add_exits: [], remove_exits: [] });
  });
});

describe("diagonal exits in the live exits parser", () => {
  it("reads full-word and two-letter diagonals", async () => {
    const { parseLiveExits } = await import("./cellMenu");
    expect(parseLiveExits("east west northeast")).toEqual(["E", "W", "NE"]);
    expect(parseLiveExits("N (NE) SW")).toEqual(["N", "NE", "SW"]);
    expect(parseLiveExits("(N) E S W")).toEqual(["N", "E", "S", "W"]);
  });
});
