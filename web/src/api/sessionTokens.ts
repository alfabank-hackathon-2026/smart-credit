// An epoch invalidates refreshes started by a previous login/session.
// A transient transport failure is not proof that the server revoked the session.
export function createSessionTokens(loadToken: (signal: AbortSignal) => Promise<string | null>) {
  let token: string | null = null;
  let epoch = 0;
  let failure: "denied" | "transient" | null = null;
  let refreshing: Promise<boolean> | null = null;
  let controller: AbortController | null = null;
  function replace(next: string | null) {
    epoch++;
    controller?.abort();
    controller = null;
    refreshing = null;
    failure = null;
    token = next;
  }
  function refresh(): Promise<boolean> {
    if (refreshing) return refreshing;
    const started = epoch;
    const attempt = new AbortController();
    controller = attempt;
    const request = Promise.resolve().then(() => attempt.signal.aborted ? null : loadToken(attempt.signal)).then(next => {
      if (started !== epoch) return false;
      if (typeof next !== "string" || !next) {
        failure = "denied";
        return false;
      }
      token = next;
      failure = null;
      return true;
    }).catch(() => {
      if (started === epoch) failure = "transient";
      return false;
    }).finally(() => {
      if (refreshing === request) { refreshing = null; controller = null; }
    });
    refreshing = request;
    return request;
  }
  return { replace, refresh, epoch: () => epoch, token: () => token, failure: () => failure };
}
