import { describe, expect, it } from "vitest";

import { createVariablesSync } from "./variablesSync";
import type { ResolvedVariable } from "./types";

function fly(value: string): ResolvedVariable[] {
  return [{ name: "fly", value, default_value: "", declared: false, has_value: true, uses_default: false }];
}

describe("variables sync", () => {
  it("renders only the answer to the latest request when answers arrive out of order", async () => {
    const pending: Array<(r: Response) => void> = [];
    const rendered: string[] = [];
    const sync = createVariablesSync(
      () => new Promise<Response>((resolve) => pending.push(resolve)),
      (items) => rendered.push(items[0]!.value),
    );
    const first = sync(); // fly was 1 when this was asked
    const second = sync(); // a trigger set fly to 0 since
    pending[1]!({ json: async () => fly("0") } as Response);
    await second;
    pending[0]!({ json: async () => fly("1") } as Response);
    await first;
    expect(rendered).toEqual(["0"]);
  });
});
