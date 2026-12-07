import { describe, expect, it } from "vitest";
import { gatewayForPort } from "./transport";

describe("WebSocket gateway routing", () => {
  it("pins an address so a directory refresh cannot reinterpret its index", () => {
    expect(new URL(gatewayForPort("https://example.test/ws", 0, "9010", "second.example:9009")).searchParams.get("address")).toBe("second.example:9009");
  });
  it("includes the selected relay index and port", () => {
    expect(gatewayForPort("https://example.test/ws", 2, "9009")).toBe(
      "wss://example.test/ws?relay=2&port=9009",
    );
  });

  it("rejects invalid relay indexes", () => {
    expect(() => gatewayForPort("/ws", -1, "9009")).toThrow(
      "Relay index must be a non-negative integer",
    );
  });
});
