// @ts-check
// Two saved memories marked as contradicting each other (POST /v1/memories/conflicts). A held one stays away from every
// agent, and off the active list, until a person picks; their relation names both. A saved memory that holds a waiting
// correction is on the list of corrections instead (GET /v1/memory_candidates?status=conflicted).

/**
 * @typedef {{collection: string, id: string, revision: number}} Ref
 * @typedef {{id: string, revision: number, status?: string, text?: string, created_at?: string, conflict?: {hold?: string}, relations: Ref[]}} Relation
 * @typedef {{id: string, text: string, created_at: string, effective_at?: string, conflict_id?: string}} Memory
 * @typedef {{p: Relation, keep: Memory, retire: Memory | null, type: "contradiction"}} Pair keep: the upper one on the card, the newer of the two; alone when the other was deleted
 */

// what is stored as the reason when the person gave none
export const CONFLICT_REASON = "Arkism 앱에서 사용자가 선택";

/**
 * The pairs that wait for a decision.
 * @param {(path: string) => Promise<any>} request
 * @param {(extra?: Record<string, unknown>) => unknown} query
 * @returns {Promise<Pair[]>}
 */
export async function readPairs(request, query) {
  /** @param {string} path */
  const read = (path) => request(`/v1/${path}?${query()}`).catch((e) => { if (e?.status === 404) return null; throw e; });
  /** @type {Memory[]} */
  const held = (await request(`/v1/memories?${query({ status: "conflicted", include_inactive: "true", limit: 50 })}`)).items || [];
  /** @param {Memory} m */
  const saved = (m) => Date.parse(m.effective_at || m.created_at);
  /** @param {string} id @returns {Promise<Pair[]>} */
  const pair = async (id) => {
    /** @type {Relation | null} */
    const p = await read(`memory_relations/${encodeURIComponent(id)}`), refs = p?.status === "active" ? p.relations || [] : [];
    if (!p || refs.length !== 2 || refs.some((r) => r.collection !== "memories")) return [];
    const [a, b] = await Promise.all(refs.map((r) => held.find((m) => m.id === r.id) || read(`memories/${encodeURIComponent(r.id)}`)));
    const [keep, retire] = !a || b && saved(b) > saved(a) ? [b, a] : [a, b];
    return keep ? [{ p, keep, retire, type: "contradiction" }] : [];
  };
  return (await Promise.all([...new Set(held.flatMap((m) => m.conflict_id || []))].map(pair))).flat();
}

/**
 * What the server is told about a pair, in the words of its relation: which of the two members stays.
 * @param {Pair} t
 * @param {string} decision accept (the upper one stays), swap (the lower one), dismiss (both) or forget_both
 */
export function pairChoice({ p, keep, retire }, decision) {
  const upper = p.relations[0].id === keep.id;
  /** @param {boolean} first */
  const only = (first) => (retire ? (first ? "first_supersedes_second" : "second_supersedes_first") : first ? "keep_first" : "keep_second");
  return { memories: p.relations, action: "resolve", conflict_id: p.id, expected_revision: p.revision,
    resolution: { accept: only(upper), swap: only(!upper), dismiss: "keep_both", forget_both: "reject_both" }[decision] };
}
