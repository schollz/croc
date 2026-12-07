import "@testing-library/jest-dom/vitest";
import { beforeEach } from "vitest";

beforeEach(() => {
  if (typeof document === "undefined") return;
  document.cookie = "croc-web-transfer-preferences=; Path=/; Max-Age=0";
});

// Unit fixtures provide a server directory; production has no browser-side list.
if (typeof window !== "undefined") window.__CROC_RUNTIME_CONFIG__ = {
  relayAddresses: ["relay-one.example:9009", "relay-two.example:9009"],
};
