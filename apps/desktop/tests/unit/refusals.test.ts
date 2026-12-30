import { readFileSync } from "node:fs";
import { AgentError, type ApiError, type Command } from "@cavevpn/contracts";
import { describe, expect, it } from "vitest";
import { DemoAgent } from "../../src/demo/agent";
import { DemoClock } from "../../src/demo/clock";
import { SCENES } from "../../src/demo/data";
import { readOptions } from "../../src/demo/start";

interface Request {
  command: Command;
  payload: unknown;
}
interface Case extends Request {
  name: string;
  after: Request[];
  /** The exit stops answering before the last request. */
  exitGone?: boolean;
  refusal: Pick<ApiError, "reasonCode" | "safeParams">;
}
/** The tests of the engine play the same file against the real service. */
const { cases } = JSON.parse(readFileSync(new URL("../../../../packages/contracts/v1/flows/refusals.json", import.meta.url), "utf8")) as { cases: Case[] };

describe("the demo refuses what the service refuses", () => {
  for (const { name, after, exitGone, refusal, ...last } of cases) {
    it(name, async () => {
      const demo = new DemoAgent(new DemoClock(true), readOptions(new URLSearchParams("fresh&gateway=active")));
      const known: Record<string, string> = { $provider: "quad9", $gateway: "gw-1", $handle: "draft-demo" };
      const ask = async ({ command, payload }: Request): Promise<unknown> => {
        const filled = Object.entries(known).reduce((text, [from, to]) => text.replaceAll(`"${from}"`, `"${to}"`), JSON.stringify(payload));
        const answer = await demo.call(command, JSON.parse(filled) as never);
        if (command === "exits.save") known["$exit"] = (answer as { exitId: string }).exitId;
        return answer;
      };
      for (const request of after) await ask(request);
      if (exitGone) demo.push({ ...SCENES.gone(), activeProfileId: "p", requestedProfileId: "p", activeExitId: known["$exit"]!, requestedExitId: known["$exit"]! });
      const outcome = await ask(last).then(
        () => "accepted",
        (cause: unknown) => (cause instanceof AgentError ? { reasonCode: cause.detail.reasonCode, ...(cause.detail.safeParams ? { safeParams: cause.detail.safeParams } : {}) } : cause),
      );
      expect(outcome).toEqual(refusal);
    });
  }
});
