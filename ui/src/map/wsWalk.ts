import type { MapWalkState } from "./pane";
import { parseWalkAhead } from "./knowledge";

// Shape of the map_walk fields carried on a ServerMsg (see go/internal/session/
// types.go ServerMsg). All optional/omitempty on the wire.
export interface MapWalkMessage {
  walk_active?: boolean;
  walk_epoch?: number;
  walk_job_id?: number;
  walk_current?: number;
  walk_total?: number;
  walk_reason?: string;
  walk_reason_code?: string;
  walk_state?: string;
  walk_can_resume?: boolean;
  walk_revision?: number;
  // The hazard cell a walk paused before (stop_before_hazard).
  walk_ahead?: unknown;
}

// Pure mapper from a raw map_walk ServerMsg to the pane's MapWalkState. The
// reason is localized server-side, so the stable reason_code must travel with
// it for the pane to recognise outcomes such as completion.
export function parseMapWalk(message: MapWalkMessage): MapWalkState {
  const state: MapWalkState = {
    active: message.walk_active ?? false,
    current: message.walk_current ?? 0,
    total: message.walk_total ?? 0,
    state: message.walk_state ?? "stopped",
    can_resume: message.walk_can_resume ?? false,
    revision: message.walk_revision ?? 0,
  };
  if (message.walk_epoch !== undefined) state.epoch = message.walk_epoch;
  if (message.walk_job_id !== undefined) state.job_id = message.walk_job_id;
  if (message.walk_reason !== undefined) state.reason = message.walk_reason;
  if (message.walk_reason_code !== undefined) state.reason_code = message.walk_reason_code;
  const ahead = parseWalkAhead(message.walk_ahead);
  if (ahead) state.ahead = ahead;
  return state;
}
