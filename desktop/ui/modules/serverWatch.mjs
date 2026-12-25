// @ts-check
// Whether the server answers, as the status card and the banner show it. Every request says what it met (heard);
// what differs from the last known state is checked with one cheap question before the app believes it, and the
// app's 10 s tick asks too, so a server that comes back is noticed without a click.
const STEP = 10000, LONGEST = 5 * 60000;

// deps: state, request, changed() (draw the state), back() (the server answers again), busy() (the person is in the middle
// of something), reload() (load everything again).
export function createServerWatch(deps) {
  const { state } = deps;
  let looking = false, wait = 0, next = 0;

  // full: ask /readyz, which also looks at the database and the file store; otherwise only when something was wrong.
  async function look(full = false) {
    if (looking || !state.token) return;
    looking = true;
    const generation = state.connection.generation, deep = full || state.away || state.ready !== true;
    const answer = await deps.request(deep ? "/readyz" : "/healthz", { cache: "no-store" }).then(() => true, (e) => (e.status ? false : null));
    looking = false;
    if (generation !== state.connection.generation) return;
    const was = { away: state.away, ready: state.ready };
    state.away = answer === null;
    if (deep && answer !== null) state.ready = answer;
    if (was.away !== state.away || was.ready !== state.ready) deps.changed();
    if (was.away && !state.away) deps.back();
    retry();
  }
  // What failed to load while the server was away loads by itself, each time a little later while it keeps failing.
  function retry() {
    if (!state.loadError) { wait = 0; next = 0; return; }
    if (state.away || state.ready === false || state.loading || !state.loadError.retry || Date.now() < next || deps.busy()) return;
    wait = Math.min(LONGEST, Math.max(STEP, wait * 2)); next = Date.now() + wait;
    deps.reload();
  }
  function heard(answered, status = 0) {
    if (looking || (answered === !state.away && !(status >= 500 && state.ready))) return;
    void look(status >= 500);
  }
  return { look, heard };
}
