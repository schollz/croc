import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { TransferCallbacks } from "./protocol/types";

const mocks = vi.hoisted(() => ({
  sendFiles: vi.fn(),
  prepareFiles: vi.fn(),
  prepareText: vi.fn(),
  generateCodeForRelay: vi.fn(),
  clearRelay: vi.fn(),
}));

vi.mock("./protocol/client", () => ({
  sendFiles: mocks.sendFiles,
  prepareFiles: mocks.prepareFiles,
  prepareText: mocks.prepareText,
  receiveFiles: vi.fn(),
}));
vi.mock("./protocol/hash", () => ({
  FileHashCache: class {
    prime() {}
    retain() {}
    clear() {}
    hash() { return Promise.resolve(new Uint8Array(8)); }
  },
}));
vi.mock("./public-relay", () => ({
  RelayPreloader: class {
    preload() { return Promise.resolve(0); }
    select() { return Promise.resolve(0); }
    clear = mocks.clearRelay;
  },
  generateCodeForRelay: mocks.generateCodeForRelay,
  clearBestRelayOnConnectionError: () => false,
}));
vi.mock("./share-qr", async (original) => ({
  ...await original<typeof import("./share-qr")>(),
  ShareQRCode: ({ value }: { value: string }) => <output aria-label="QR value">{value}</output>,
}));

import { App } from "./App";

type Session = {
  secret: string;
  relay: string;
  signal: AbortSignal;
  callbacks: TransferCallbacks;
  resolve(): void;
  reject(error: Error): void;
};
const sessions: Session[] = [];

beforeEach(() => {
  window.history.replaceState({}, "", "/#send-panel");
  localStorage.clear();
  sessionStorage.clear();
  vi.clearAllMocks();
  sessions.length = 0;
  vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new Error("offline test")));
  mocks.prepareFiles.mockImplementation(async (files) => files);
  mocks.prepareText.mockImplementation(async (text) => [text]);
  mocks.generateCodeForRelay.mockImplementation(async (_index, _count, generate) => generate());
  mocks.sendFiles.mockImplementation((options) => new Promise<void>((resolve, reject) => {
    sessions.push({ ...options, resolve, reject });
    options.callbacks.onStatus("Waiting for recipient…");
    options.callbacks.onConnectionPhase("waiting");
  }));
});

afterEach(async () => {
  cleanup();
  delete window.__CROC_RUNTIME_CONFIG__!.publicRelay;
  await act(async () => {
    for (const session of sessions) session.resolve();
  });
  vi.unstubAllGlobals();
});

async function start() {
  const view = render(<App />);
  fireEvent.change(view.container.querySelector('input[type="file"]')!, {
    target: { files: [new File(["hello"], "hello.txt")] },
  });
  fireEvent.click(screen.getByRole("button", { name: "Send file" }));
  await waitFor(() => expect(sessions).toHaveLength(1));
  return screen.getByLabelText("Scrambled code");
}

describe("live send code format", () => {
  it.each([true, false, undefined])("shares the selected relay only for custom configurations (publicRelay=%s)", async (publicRelay) => {
    window.__CROC_RUNTIME_CONFIG__!.publicRelay = publicRelay;
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText },
    });
    await start();
    const link = (screen.getByLabelText("Share link") as HTMLInputElement).value;
    const query = new URL(link).searchParams;
    expect(query.get("code")).toBe(sessions[0].secret);
    expect(query.get("relay")).toBe(publicRelay ? null : sessions[0].relay);
    expect(screen.getByLabelText("QR value").textContent).toBe(link);
    fireEvent.click(screen.getByRole("button", { name: "Copy link" }));
    await waitFor(() => expect(writeText).toHaveBeenCalledWith(link));
  });

  it("remembers send options across page loads, including turning them off", () => {
    const labels = ["Require confirmation", "Require post-quantum key exchange (experimental)"];
    let view = render(<App />);
    for (const name of labels) {
      expect(screen.getByRole("checkbox", { name })).not.toBeChecked();
      fireEvent.click(screen.getByRole("checkbox", { name }));
    }
    expect(document.cookie).toContain("croc-web-transfer-preferences=");
    expect(screen.getByLabelText("Scrambled code")).not.toBeVisible();
    view.unmount();
    view = render(<App />);
    for (const name of labels) {
      expect(screen.getByRole("checkbox", { name })).toBeChecked();
      fireEvent.click(screen.getByRole("checkbox", { name }));
    }
    view.unmount();
    render(<App />);
    for (const name of labels) expect(screen.getByRole("checkbox", { name })).not.toBeChecked();
  });

  it("honors a link's key exchange policy without replacing the saved preference", () => {
    const name = "Require post-quantum key exchange (experimental)";
    let view = render(<App />);
    fireEvent.click(screen.getByRole("checkbox", { name }));
    view.unmount();
    const savedCookie = document.cookie;
    window.history.replaceState({}, "", "/?pake=spake2#send-panel");
    view = render(<App />);
    expect(screen.getByRole("checkbox", { name })).not.toBeChecked();
    expect(document.cookie).toBe(savedCookie);
    view.unmount();
    window.history.replaceState({}, "", "/#send-panel");
    render(<App />);
    expect(screen.getByRole("checkbox", { name })).toBeChecked();
  });

  it("uses the defaults when the preferences cookie is malformed", () => {
    document.cookie = "croc-web-transfer-preferences=%invalid; Path=/";
    render(<App />);
    expect(screen.getByLabelText("Scrambled code")).not.toBeChecked();
    fireEvent.click(screen.getByRole("checkbox", { name: "Require confirmation" }));
    expect(document.cookie).not.toContain("%invalid");
  });

  it("serializes replacements and ignores stale callbacks and completion", async () => {
    const checkbox = await start();
    const original = sessions[0];
    expect((screen.getByLabelText("Share link") as HTMLInputElement).value).toContain(sessions.at(-1)!.secret);
    fireEvent.click(checkbox);
    expect(original.signal.aborted).toBe(true);
    expect(checkbox).toBeDisabled();
    expect(screen.queryByLabelText("Share link")).not.toBeInTheDocument();
    expect(sessions).toHaveLength(1);

    act(() => {
      original.callbacks.onStatus?.("stale status");
      original.callbacks.onConnectionPhase?.("connected");
      original.callbacks.onFileComplete?.("stale file");
    });
    expect(screen.queryByText("stale status")).not.toBeInTheDocument();
    await act(async () => original.resolve());
    await waitFor(() => expect(sessions).toHaveLength(2));
    const letters = sessions[1];
    expect(letters.secret).toMatch(/^[a-z]{8}-[a-z]{8}-[a-z]{8}$/);
    expect((screen.getByLabelText("Share link") as HTMLInputElement).value).toContain(letters.secret);
    expect(screen.getByLabelText("QR value")).toHaveTextContent(letters.secret);
    expect(checkbox).toBeEnabled();
    expect(screen.queryByText("All files arrived safely")).not.toBeInTheDocument();
    expect(mocks.prepareFiles.mock.calls[0][0]).toEqual(mocks.prepareFiles.mock.calls[1][0]);

    fireEvent.click(checkbox);
    expect(letters.signal.aborted).toBe(true);
    await act(async () => letters.reject(new Error("old session closed")));
    await waitFor(() => expect(sessions).toHaveLength(3));
    expect((screen.getByLabelText("Share link") as HTMLInputElement).value).toContain(sessions.at(-1)!.secret);
    expect(screen.queryByText("old session closed")).not.toBeInTheDocument();
    expect(checkbox).not.toBeChecked();
  });

  it("locks switching synchronously when a recipient connects", async () => {
    const checkbox = await start();
    act(() => {
      sessions[0].callbacks.onConnectionPhase?.("connected");
      fireEvent.click(checkbox);
    });
    expect(checkbox).toBeDisabled();
    expect(sessions[0].signal.aborted).toBe(false);
    expect(sessions).toHaveLength(1);
    await act(async () => sessions[0].resolve());
    expect(screen.getByText("All files arrived safely")).toBeVisible();
    expect(checkbox).toBeDisabled();
  });

  it("ignores late link copy feedback after a restart", async () => {
    let finishCopy: () => void = () => {};
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText: () => new Promise<void>((resolve) => { finishCopy = resolve; }) },
    });
    const checkbox = await start();
    fireEvent.click(screen.getByRole("button", { name: "Copy link" }));
    fireEvent.click(checkbox);
    await act(async () => sessions[0].resolve());
    await waitFor(() => expect(sessions).toHaveLength(2));
    await act(async () => finishCopy());
    expect(screen.queryByRole("button", { name: "Link copied" })).not.toBeInTheDocument();
  });

  it("retains letters for subsequent sends and recovers from regeneration errors", async () => {
    const checkbox = await start();
    mocks.generateCodeForRelay.mockRejectedValueOnce(new Error("random generation failed"));
    fireEvent.click(checkbox);
    await act(async () => sessions[0].reject(new Error("aborted")));
    await screen.findByText("random generation failed");
    expect(checkbox).toBeChecked();
    fireEvent.click(screen.getByRole("button", { name: "Send file" }));
    await waitFor(() => expect(sessions).toHaveLength(2));
    expect(sessions[1].secret).toMatch(/^[a-z]{8}-[a-z]{8}-[a-z]{8}$/);
    await act(async () => sessions[1].resolve());
    fireEvent.click(screen.getByRole("button", { name: "Send file" }));
    await waitFor(() => expect(sessions).toHaveLength(3));
    expect(sessions[2].secret).toMatch(/^[a-z]{8}-[a-z]{8}-[a-z]{8}$/);
  });
});
