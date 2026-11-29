import { useCallback, useEffect, useRef, useState } from "react";
import type { SASChallenge } from "./protocol/types";

export function useSASVerification() {
  const [pending, setPending] = useState<{
    challenge: SASChallenge;
    answer(approved: boolean): void;
  }>();
  const cancel = useRef<(() => void) | undefined>(undefined);
  useEffect(() => () => cancel.current?.(), []);
  const verify = useCallback(
    (challenge: SASChallenge, signal: AbortSignal) =>
      new Promise<boolean>((resolve) => {
        cancel.current?.();
        if (signal.aborted) {
          resolve(false);
          return;
        }
        const finish = (approved: boolean) => {
          signal.removeEventListener("abort", abort);
          if (cancel.current === abort) {
            cancel.current = undefined;
            setPending(undefined);
          }
          resolve(approved);
        };
        const abort = () => finish(false);
        cancel.current = abort;
        signal.addEventListener("abort", abort, { once: true });
        setPending({ challenge, answer: finish });
      }),
    [],
  );
  const panel = pending && (
    <section
      className="sas-verification"
      aria-label="Verify transfer"
      role="group"
    >
      <h3>Compare verification words</h3>
      <p className="sas-words">
        <strong>{pending.challenge.words.join(" ")}</strong>
      </p>
      <p>
        Compare these words with the other person over a trusted call or
        channel.
      </p>
      <div className="sas-actions">
        <button
          className="primary-button"
          type="button"
          onClick={() => pending.answer(true)}
        >
          Words match
        </button>
        <button
          className="secondary-button"
          type="button"
          onClick={() => pending.answer(false)}
        >
          Cancel
        </button>
      </div>
    </section>
  );
  return { verify, panel };
}
