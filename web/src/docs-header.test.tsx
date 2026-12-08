import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { Blog } from "./Blog";

const mocks = vi.hoisted(() => {
  window.__CROC_RUNTIME_CONFIG__ = {
    ...window.__CROC_RUNTIME_CONFIG__,
    store: { enabled: true },
  };
  return { preload: vi.fn().mockResolvedValue(0) };
});

vi.mock("./public-relay", async (original) => ({
  ...await original<typeof import("./public-relay")>(),
  RelayPreloader: class {
    preload = mocks.preload;
    clear() {}
  },
}));

// Keep the real SSH panel while replacing its browser-only terminal renderer.
vi.mock("@xterm/xterm", () => ({
  Terminal: class {
    options = {};
    cols = 80;
    rows = 24;
    loadAddon() {}
    open() {}
    dispose() {}
    onData() { return { dispose() {} }; }
    attachCustomKeyEventHandler() {}
  },
}));
vi.mock("@xterm/addon-fit", () => ({ FitAddon: class { fit() {} } }));

beforeEach(() => {
  window.history.replaceState({}, "", "/blog");
  localStorage.clear();
  sessionStorage.clear();
  vi.clearAllMocks();
  vi.stubGlobal("ResizeObserver", class {
    observe() {}
    disconnect() {}
  });
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("docs transfer header", () => {
  it("shares the landing header and starts with all transfer controls collapsed", () => {
    render(<Blog />);

    expect(screen.getByRole("complementary", { name: "Support croc" })).toHaveTextContent(
      "I personally pay $320/month to keep croc free.",
    );
    expect(screen.getByRole("link", { name: "Donate $1" })).toHaveAttribute(
      "href", "https://github.com/sponsors/schollz",
    );
    expect(screen.getByRole("link", { name: "Go to croc home" })).toHaveAttribute("href", "/");
    expect(screen.getByRole("heading", { name: "croc: end-to-end encrypted transfers." })).toBeVisible();
    for (const button of within(screen.getByRole("navigation", { name: "Choose a task" })).getAllByRole("button")) {
      expect(button).toHaveAttribute("aria-pressed", "false");
    }
    expect(screen.queryByRole("region", { name: "File transfer controls" })).not.toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "SSH terminal" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Hide controls" })).not.toBeInTheDocument();
    expect(mocks.preload).not.toHaveBeenCalled();
    expect(screen.getAllByRole("main")).toHaveLength(1);
  });

  it.each([
    ["Send files", "Send file", "#send-panel"],
    ["Store files", "Store file", "#store"],
    ["Receive files", "Receive", "#receive"],
  ])("opens and closes %s above the docs without leaving the page", (label, action, hash) => {
    render(<Blog />);
    const task = screen.getByRole("button", { name: label, exact: true });

    fireEvent.click(task);
    const controls = screen.getByRole("region", { name: "File transfer controls" });
    expect(within(controls).getByRole("button", { name: action, exact: true })).toBeVisible();
    expect(task).toHaveAttribute("aria-pressed", "true");
    expect(window.location.pathname).toBe("/blog");
    expect(window.location.hash).toBe(hash);
    const docs = screen.getByRole("main");
    expect(controls.compareDocumentPosition(docs) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(within(docs).getByRole("heading", { name: "croc docs", level: 1 })).toBeVisible();

    fireEvent.click(task);
    expect(screen.queryByRole("region", { name: "File transfer controls" })).not.toBeInTheDocument();
    expect(task).toHaveAttribute("aria-pressed", "false");
    expect(window.location.hash).toBe("");
  });

  it("opens the real SSH join panel and hides it with Hide controls", async () => {
    render(<Blog />);

    fireEvent.click(screen.getByRole("button", { name: "Join SSH" }));
    expect(await screen.findByRole("region", { name: "SSH terminal" })).toBeVisible();
    expect(screen.getByLabelText("SSH invitation")).toBeVisible();
    expect(window.location.pathname).toBe("/blog");
    expect(window.location.hash).toBe("#ssh");
    fireEvent.click(screen.getByRole("button", { name: "Hide controls" }));
    expect(screen.queryByRole("region", { name: "SSH terminal" })).not.toBeInTheDocument();
    expect(window.location.hash).toBe("");
  });

  it("switches tasks and follows hash navigation on an article page", () => {
    const path = "/blog/pake-step-by-step";
    window.history.replaceState({}, "", `${path}#a-section`);
    render(<Blog slug="pake-step-by-step" />);
    expect(screen.queryByRole("region", { name: "File transfer controls" })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Send files", exact: true }));
    fireEvent.click(screen.getByRole("button", { name: "Receive files" }));
    expect(screen.queryByRole("button", { name: "Send file", exact: true })).not.toBeInTheDocument();
    expect(screen.getByLabelText("Croc code or stored link")).toBeVisible();
    expect(window.location.pathname).toBe(path);

    act(() => {
      window.history.replaceState({}, "", path);
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    });
    expect(screen.queryByRole("region", { name: "File transfer controls" })).not.toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "PAKE, step by step", level: 1 })).toBeVisible();
  });
});
