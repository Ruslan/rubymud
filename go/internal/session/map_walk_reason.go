package session

import appi18n "rubymud/go/internal/i18n"

// MapWalkReasonKey maps a walk reason (English, as the walk produces it) to
// its catalog key, the key's arguments and, for a reason without its own key,
// the raw detail. "" means no reason. The web layer localizes walk states with
// it, and #goto its refusals.
func MapWalkReasonKey(reason string) (appi18n.Key, map[string]any, string) {
	switch reason {
	case "session not connected — no live tracker":
		return appi18n.MapperSessionNotConnected, nil, ""
	case "session not connected":
		return appi18n.MapperWalkSessionNotConnected, nil, ""
	case "session not connected — no game transport":
		return appi18n.MapperWalkNoGameTransport, nil, ""
	case "no active map set for this session":
		return appi18n.MapperNoActiveMapSet, nil, ""
	case "movement confirmation already pending":
		return appi18n.MapperWalkPendingConfirmation, nil, ""
	case "position lost — use \"I'm here\" to re-anchor":
		return appi18n.MapperPositionLost, nil, ""
	case "already here":
		return appi18n.MapperAlreadyHere, nil, ""
	case "target is a death trap":
		return appi18n.MapperTargetDeathTrap, nil, ""
	case "the only known route to the target goes through a death trap":
		return appi18n.MapperRouteOnlyThroughDeathTrap, nil, ""
	case "cancelled by user":
		return appi18n.MapperWalkCancelled, nil, ""
	case "no paused route to continue":
		return appi18n.MapperWalkNoPausedRoute, nil, ""
	case "route contains an empty traversal command":
		return appi18n.MapperWalkEmptyTraversal, nil, ""
	case "route crosses a door marked locked; unlock it before auto-walk":
		return appi18n.MapperWalkLockedDoor, nil, ""
	case "door-opening command is a bare movement direction":
		return appi18n.MapperWalkBareOpeningCommand, nil, ""
	case "stopped":
		return appi18n.MapperWalkStopped, nil, ""
	case "completed":
		return appi18n.MapperWalkCompleted, nil, ""
	case "replaced":
		return appi18n.MapperWalkReplaced, nil, ""
	case mapWalkHazardClearedReason:
		return appi18n.MapperWalkHazardCleared, nil, ""
	default:
		if reason == "" {
			return "", nil, ""
		}
		if place, ok := MapWalkHazardFromReason(reason); ok {
			return appi18n.MapperWalkHazardPaused, map[string]any{"place": place}, ""
		}
		if cond, ok := MapWalkDTConditionFromReason(reason); ok {
			return appi18n.MapperWalkDTConditionFailed, map[string]any{"condition": cond}, ""
		}
		return appi18n.MapperWalkFailed, map[string]any{"detail": reason}, reason
	}
}
