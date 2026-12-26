// @ts-check
// What an agent or the nightly tidy-up asks a person about one memory, or about a wider change, in the words of the
// 검토 cards (reviewInbox.mjs). Nothing here decides anything.

// Two memories of which one can go (maintenance.go maintenanceReasons): why.
/** @type {Record<string, string>} */
export const TIDY_REASON = {
  same_meaning: "두 기억이 같은 말을 해요. 하나만 있어도 에이전트가 똑같이 알아요.",
  more_specific: "남길 기억이 더 자세해요. 다른 하나의 내용이 거기에 들어 있다고 봤어요.",
  newer_replaces_older: "새 기억이 예전 기억과 반대예요. 지금 생각은 새 기억이라고 봤어요."
};

// One memory that may no longer hold (maintenance.go invalidationReasons): [the question, why, the reason code of 지우기, what to check first]
const DOUBT = {
  outdated: ["이 기억은 이제 맞지 않을 수 있어요. 지울까요?", "지금은 달라진 내용이라고 봤어요.", "stale"],
  incorrect: ["이 기억은 사실과 다를 수 있어요. 지울까요?", "적힌 내용이 사실과 다르다고 봤어요.", "wrong"],
  path_missing: ["이 기억에 적힌 파일을 찾지 못했어요. 지울까요?", "적힌 경로에 파일이 없었어요.", "stale", "파일을 옮겼거나 다른 컴퓨터에만 있을 수도 있어요. 옮겼다면 고치기로 경로를 바꿔 주세요."]
};

/**
 * What a card asks about one memory, and why. code: the reason 지우기 sends; "" when the person has to pick one.
 * @param {{type?: string, reason?: string, evidence?: {samples: number, passed: number}}} x
 */
export function aboutMemory({ type = "", reason = "", evidence }) {
  if (type === "invalidation") {
    const [ask, why, code, first = ""] = DOUBT[reason] || [DOUBT.outdated[0], "", "stale"];
    return { ask, why: [why, first].filter(Boolean), code };
  }
  return { ask: type === "lesson_often_failing" ? "이 교훈이 자주 실패해요. 다시 볼까요?" : "이 규칙을 자주 어겨요. 다시 볼까요?",
    why: evidence ? [`최근 ${evidence.samples}번 중 ${evidence.passed}번만 지켜졌어요.`] : [], code: "" };
}

// The record a change names, read so the card can show its name and what it says now: [path, its {title, text}]
const PAGE = [(id) => `/v1/wiki/pages/${id}`, (r) => r.reviewed || r.draft];
const TOPIC = [(id) => `/v1/mental-models/${id}`, (r) => ({ title: r.title, text: r.active?.text || r.query })];
const RULE = [(id) => `/v1/directives/${id}`, (r) => ({ title: r.title, text: r.rule })];
const FILE = [() => "/v1/files/memories/documents", (r, id) => ({ title: r.items?.find((d) => d.id === id)?.label })];

// Changes an agent may ask for but never make (maintenance_change.go changeActions). Deleting this space or emptying its
// memories runs on accept, after a typed project id that the server checks again; the rest only record that a person agrees.
const agree = (label, target = null) => ({ label, target, title: "에이전트가 바꾸자고 해요", what: "좋아요를 누르면 동의했다고만 남아요. 바꾸는 건 사람이 직접 해요." });
export const CHANGES = {
  knowledge_folder_create: agree("위키 폴더 만들기"), knowledge_page_create: agree("위키 페이지 만들기"), knowledge_page_edit: agree("위키 페이지 고치기", PAGE), knowledge_node_delete: agree("위키 페이지 지우기", PAGE),
  document_delete: agree("문서 지우기", FILE), mental_model_refresh: agree("주제 요약 새로 쓰기", TOPIC), mental_model_clear: agree("주제 요약 비우기", TOPIC), mental_model_delete: agree("주제 지우기", TOPIC),
  directive_delete: agree("규칙 지우기", RULE), space_config_change: agree("공간 설정 바꾸기"), space_create: agree("새 공간 만들기"),
  space_delete: { label: "공간 지우기", ok: "지우기", done: "공간을 지웠어요.", cap: "delete_spaces", title: "에이전트가 이 공간을 지우자고 해요", what: "이 공간의 기억·자료·첨부 파일·설정이 모두 지워지고 되돌릴 수 없어요.",
    ask: (id) => `‘${id}’ 공간을 지울까요?\n이 공간의 기억·자료·첨부 파일·설정이 모두 지워지고 되돌릴 수 없어요. 지우려면 프로젝트 ID를 그대로 적어 주세요.` },
  memories_clear: { label: "기억 비우기", ok: "비우기", done: "기억을 비웠어요.", cap: "delete_memories", title: "에이전트가 이 공간의 기억을 비우자고 해요", what: "기억·후보·관찰이 모두 지워지고 되돌릴 수 없어요. 설정·문서·위키·첨부 파일은 그대로 남아요.",
    ask: (id) => `‘${id}’ 공간의 기억만 비울까요?\n기억·후보·관찰이 모두 지워지고 되돌릴 수 없어요. 설정·문서·위키·첨부 파일은 그대로 남아요. 비우려면 프로젝트 ID를 그대로 적어 주세요.` }
};

const params = (c) => (c.params && typeof c.params === "object" ? c.params : {});
/**
 * Why a proposal was made or a pair settled, by the code the server counts it with (decisions.go): the words of its card
 * where it has some, else those of merge_proposals.go mergeReasonCodes and conflict.go resolutionWinner.
 * @type {Record<string, string>}
 */
export const PROPOSAL_REASON = {
  ...Object.fromEntries(Object.entries(CHANGES).map(([code, c]) => [code, c.label])),
  ...Object.fromEntries(Object.entries(DOUBT).map(([code, d]) => [code, d[1]])),
  ...TIDY_REASON, low_pass_rate: "잘 지켜지지 않았어요.",
  new_information: "새로운 내용이에요.", adds_detail: "있던 기억에 내용을 더해요.", already_covered: "이미 같은 뜻의 기억이 있어요.", updates_older: "예전 기억의 내용이 바뀌었어요.",
  keep_both: "둘 다 맞아요", reject_both: "둘 다 지우기", keep_first: "한쪽만 맞아요"
};

/** What the change is about, as the agent named it: a title, folder or space id, else the id of the record. */
export const changeName = (c) => { const v = params(c); return [v.title, v.path, v.project_id, c.target].find((t) => typeof t === "string" && t) || ""; };
/** What the agent proposes, as text: the page, else the settings one per line; "" when there is nothing to read. */
export function proposedText(c) {
  const v = params(c);
  if (typeof v.text === "string" && v.text) return v.text;
  const set = c.action === "space_config_change" ? v : v.config;
  return set && typeof set === "object" ? Object.entries(set).map(([k, x]) => `${k}: ${typeof x === "string" ? x : JSON.stringify(x)}`).join("\n") : "";
}
