import { describe, expect, it } from "vitest";
import { isInvocationLive } from "./liveness";

describe("isInvocationLive", () => {
  it("is live while running and connected", () => {
    expect(isInvocationLive({ bepCompleted: false })).toBe(true);
    expect(
      isInvocationLive({
        bepCompleted: false,
        connectionMetadata: { timeSinceLastConnectionMillis: 5_000 },
      }),
    ).toBe(true);
  });
  it("is not live once completed", () => {
    expect(isInvocationLive({ bepCompleted: true })).toBe(false);
    expect(isInvocationLive({ exitCodeName: "SUCCESS" })).toBe(false);
  });
  it("is not live once abandoned by its build tool", () => {
    expect(
      isInvocationLive({
        bepCompleted: false,
        connectionMetadata: { timeSinceLastConnectionMillis: 61_000 },
      }),
    ).toBe(false);
  });
  it("is not live when unknown", () => {
    expect(isInvocationLive(null)).toBe(false);
    expect(isInvocationLive(undefined)).toBe(false);
  });
});
