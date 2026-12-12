import { describe, expect, it } from "vitest";

import { parseRoomPosition } from "./wsPosition";

describe("parseRoomPosition", () => {
  it("maps a valid green position with all fields", () => {
    const pos = parseRoomPosition({
      type: "room_position",
      confidence: "green",
      pending_moves: 2,
      position_valid: true,
      zone: "Мирвола",
      room_x: 3,
      room_y: -4,
      room_l: 1,
      is_dt: true,
      pipe: false,
      room_hint: "Банк Мирволы",
    });
    expect(pos).toEqual({
      valid: true,
      zone: "Мирвола",
      x: 3,
      y: -4,
      l: 1,
      confidence: "green",
      pendingMoves: 2,
      reason: undefined,
      hint: "Банк Мирволы",
      isDT: true,
      pipe: false,
      exitsAddedLive: [],
      exitsRemovedMap: [],
      exitsNewLive: [],
      // Go's omitempty drops a false flag, so an absent field parses as false —
      // the safe default (the record action stays disabled until the server
      // affirms the event describes this cell).
      eventDescribesCell: false,
    });
  });

  it("defaults event_describes_cell to false and carries a true through", () => {
    expect(parseRoomPosition({ position_valid: true }).eventDescribesCell).toBe(
      false,
    );
    expect(
      parseRoomPosition({ position_valid: true, event_describes_cell: true })
        .eventDescribesCell,
    ).toBe(true);
  });

  it("carries the yellow exit-diff arrays through", () => {
    const pos = parseRoomPosition({
      type: "room_position",
      confidence: "yellow",
      position_valid: true,
      zone: "Z",
      exits_added_live: ["U"],
      exits_removed_map: ["N"],
    });
    expect(pos.exitsAddedLive).toEqual(["U"]);
    expect(pos.exitsRemovedMap).toEqual(["N"]);
  });

  it("applies omitempty defaults (missing coords/flags → 0/false)", () => {
    // A "lost" red broadcast typically omits zero coords and false flags.
    const pos = parseRoomPosition({
      type: "room_position",
      confidence: "red",
      position_reason: "lost — mismatch",
    });
    expect(pos.valid).toBe(false);
    expect(pos.x).toBe(0);
    expect(pos.y).toBe(0);
    expect(pos.l).toBe(0);
    expect(pos.confidence).toBe("red");
    expect(pos.pendingMoves).toBe(0);
    expect(pos.reason).toBe("lost — mismatch");
    expect(pos.isDT).toBe(false);
    expect(pos.pipe).toBe(false);
  });

  it("normalizes an unknown/empty confidence to red", () => {
    expect(parseRoomPosition({}).confidence).toBe("red");
    expect(parseRoomPosition({ confidence: "bogus" }).confidence).toBe("red");
    expect(parseRoomPosition({ confidence: "yellow" }).confidence).toBe(
      "yellow",
    );
  });
});
