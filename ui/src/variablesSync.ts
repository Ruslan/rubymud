import { LatestRequest } from "./map/latestRequest";
import type { ResolvedVariable } from "./types";

// Refetches the session's resolved variables whenever they change. Changes can
// come in quick bursts (a trigger's #var, then another), and the responses can
// arrive out of order: only the answer to the latest request is rendered, so
// the variables panel — and the map's "safe now" look of a conditional death
// trap — never falls back to an older value.
export function createVariablesSync(
  fetchResolved: () => Promise<Response>,
  render: (items: ResolvedVariable[]) => void,
): () => Promise<void> {
  const latest = new LatestRequest();
  return async () => {
    const generation = latest.begin();
    try {
      const res = await fetchResolved();
      const data = (await res.json()) as ResolvedVariable[];
      if (latest.isCurrent(generation)) render(data);
    } catch (err) {
      console.error("Failed to sync variables:", err);
    }
  };
}
