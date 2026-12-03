import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { useSASVerification } from "./SASVerification";
import type { SASChallenge } from "./protocol/types";

afterEach(cleanup);
const challenge: SASChallenge = {
  format: "B256",
  sessionID: "abc",
  words: ["aardvark", "adroitness"],
};

describe("human SAS comparison", () => {
  for (const decision of [true, false])
    it(`requires an explicit ${decision ? "approval" : "cancellation"}`, async () => {
      let verify!: ReturnType<typeof useSASVerification>["verify"];
      function TestPanel() {
        const sas = useSASVerification();
        verify = sas.verify;
        return sas.panel;
      }
      render(<TestPanel />);
      let pending!: Promise<boolean>;
      act(() => {
        pending = verify(challenge, new AbortController().signal);
      });
      for (const word of challenge.words) {
        expect(screen.getByText(word, { exact: true })).toBeVisible();
      }
      expect(screen.getByLabelText("Verification words").textContent).toBe("aardvark adroitness");
      expect(screen.getByText(/trusted call or channel/)).toBeTruthy();
      fireEvent.click(
        screen.getByRole("button", {
          name: decision ? "Words match" : "Cancel",
        }),
      );
      expect(await pending).toBe(decision);
      expect(screen.queryByRole("group")).toBeNull();
    });

  it("dismisses and refuses a pending comparison on abort", async () => {
    let verify!: ReturnType<typeof useSASVerification>["verify"];
    function TestPanel() {
      const sas = useSASVerification();
      verify = sas.verify;
      return sas.panel;
    }
    render(<TestPanel />);
    const controller = new AbortController();
    let pending!: Promise<boolean>;
    act(() => {
      pending = verify(challenge, controller.signal);
    });
    act(() => controller.abort());
    expect(await pending).toBe(false);
    expect(screen.queryByRole("group")).toBeNull();
  });

  it("refuses pending comparisons on unmount", async () => {
    let verify!: ReturnType<typeof useSASVerification>["verify"];
    function TestPanel() {
      const sas = useSASVerification();
      verify = sas.verify;
      return sas.panel;
    }
    const view = render(<TestPanel />);
    let pending!: Promise<boolean>;
    act(() => {
      pending = verify(challenge, new AbortController().signal);
    });
    view.unmount();
    expect(await pending).toBe(false);
  });
});
