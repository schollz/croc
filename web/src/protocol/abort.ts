function abortError() {
  return new DOMException("Transfer cancelled", "AbortError");
}

export function checkAbort(signal?: AbortSignal) {
  if (signal?.aborted) throw abortError();
}

// Stop waiting for work that cannot itself be cancelled, such as a Blob read
// or a cached hash. Always observe the result, even if it rejects after abort.
export function waitWithAbort<T>(work: Promise<T>, signal?: AbortSignal) {
  if (!signal) return work;
  return new Promise<T>((resolve, reject) => {
    const onAbort = () => reject(abortError());
    if (signal.aborted) onAbort();
    else signal.addEventListener("abort", onAbort, { once: true });
    void work.then(resolve, reject).finally(() => {
      signal.removeEventListener("abort", onAbort);
    });
  });
}
