"""LoCoMo protocol pieces: conversation to ingest items, question prompts and scoring.

Prompts and the token-F1 score follow the LoCoMo release (snap-research/locomo,
task_eval/gpt_utils.py and task_eval/evaluation.py): short-phrase answers, the
"Use DATE of CONVERSATION" hint for temporal questions, the two-option form for
adversarial questions, and per-category F1. The only change is the context: the
answer model reads what Arkism recalled for the question instead of the whole
conversation.

The LLM judge (J) is a second, separately reported score: a generous CORRECT/WRONG
judgement over categories 1-4, the convention most published LoCoMo numbers use. It is
not part of the LoCoMo release, and its prompt here is our own wording.
"""
import hashlib
import re
import string
from collections import Counter
from datetime import datetime

CATEGORIES = {1: "multi-hop", 2: "temporal", 3: "open-domain", 4: "single-hop", 5: "adversarial"}
NOT_MENTIONED = "Not mentioned in the conversation"

ANSWER_SYSTEM = "You answer questions about a conversation from the memories you are given."
START = ("Below are memories recalled from a long conversation between {a} and {b}. The conversation takes place "
         "over multiple days; each memory starts with the date of the conversation it came from.\n\n{memories}\n\n")
QA_PROMPT = ("Based on the above context, write an answer in the form of a short phrase for the following question. "
             "Answer with exact words from the context whenever possible.\n\nQuestion: {} Short answer:")
QA_PROMPT_CAT_5 = "Based on the above context, answer the following question.\n\nQuestion: {} Short answer:"

JUDGE_SYSTEM = "You grade answers to questions about a conversation."
JUDGE_PROMPT = """Label a generated answer to a question as CORRECT or WRONG.

The question asks about something one person in a long chat should know about the other. You get the question, the
gold answer (usually short) and a generated answer (often longer).

Grade generously. The generated answer is CORRECT when it touches on the same topic or fact as the gold answer, even if
it is longer, worded differently, or adds detail. For questions about time, the gold answer is a date, month, year or
period; the generated answer is CORRECT when it points to the same date or period, in any format, including relative
wording such as "the Sunday before 25 May 2023" or "last year" when it resolves to the gold. It is WRONG when it gives a
different fact, a different time, or says the information is not available.

Question: {question}
Gold answer: {gold}
Generated answer: {answer}

Write one short sentence of reasoning, then a last line with only CORRECT or WRONG."""


def parse_session_date(text):
    """'1:56 pm on 8 May, 2023' -> datetime."""
    return datetime.strptime(text.strip(), "%I:%M %p on %d %B, %Y")


def _turn_text(turn):
    text = turn.get("text", "").strip()
    if turn.get("blip_caption"):
        text += f" [shared an image: {turn['blip_caption']}]"
    return f"{turn.get('speaker', '?')}: {text}"


def sessions(conversation):
    """[(index, datetime, turns)] in session order."""
    out = []
    for key, turns in conversation.items():
        m = re.fullmatch(r"session_(\d+)", key)
        if m and isinstance(turns, list) and turns:
            out.append((int(m.group(1)), parse_session_date(conversation[f"{key}_date_time"]), turns))
    return sorted(out)


def ingest_items(sample):
    """One ingest item per session. Every line carries the session date, so a stored chunk
    keeps its date even when the session is split."""
    conv = sample["conversation"]
    a, b = conv["speaker_a"], conv["speaker_b"]
    items = []
    for idx, when, turns in sessions(conv):
        day = when.strftime("%Y-%m-%d")
        lines = [f"[{day}] {_turn_text(t)}" for t in turns]
        items.append({"content": "\n".join(lines), "timestamp": when.strftime("%Y-%m-%dT%H:%M:%SZ"),
                      "context": f"Session {idx} of a chat between {a} and {b}, held on {when.strftime('%d %B %Y at %H:%M')}",
                      "document_id": f"session-{idx}", "tags": ["locomo"]})
    return items


def questions(sample):
    out = []
    for i, qa in enumerate(sample["qa"]):
        cat = int(qa["category"])
        gold = NOT_MENTIONED if cat == 5 else str(qa.get("answer", ""))
        out.append({"qid": f"{sample['sample_id']}-q{i}", "category": cat, "category_name": CATEGORIES.get(cat, str(cat)),
                    "question": qa["question"], "gold": gold, "adversarial_answer": qa.get("adversarial_answer"),
                    "evidence": qa.get("evidence", [])})
    return out


def cat5_options(q):
    """The official two-option form; the order is fixed per question (hash), as a seeded coin flip."""
    flip = int(hashlib.sha256(q["qid"].encode()).hexdigest(), 16) % 2 == 0
    other = q.get("adversarial_answer") or "unknown"
    return {"a": NOT_MENTIONED, "b": other} if flip else {"a": other, "b": NOT_MENTIONED}


def answer_prompt(q, speakers, memories):
    head = START.format(a=speakers[0], b=speakers[1], memories=memories or "(no memories were recalled)")
    if q["category"] == 5:
        opts = cat5_options(q)
        text = q["question"] + f" Select the correct answer: (a) {opts['a']} (b) {opts['b']}. "
        return head + QA_PROMPT_CAT_5.format(text)
    text = q["question"] + (" Use DATE of CONVERSATION to answer with an approximate date." if q["category"] == 2 else "")
    return head + QA_PROMPT.format(text)


def resolve_cat5(prediction, q):
    """Maps an '(a)'/'(b)' reply back to the option text, as the release does."""
    opts = cat5_options(q)
    p = prediction.strip().lower()
    if p.startswith("(a)") or p in ("a", "a)") or "(a)" in p[:12]:
        return opts["a"]
    if p.startswith("(b)") or p in ("b", "b)") or "(b)" in p[:12]:
        return opts["b"]
    return prediction


# Official token F1 ---------------------------------------------------------------------
def normalize_answer(s):
    s = str(s).replace(",", "").lower()
    s = "".join(ch for ch in s if ch not in set(string.punctuation))
    s = re.sub(r"\b(a|an|the|and)\b", " ", s)
    return " ".join(s.split())


def f1_score(prediction, gold, stem):
    p = [stem(w) for w in normalize_answer(prediction).split()]
    g = [stem(w) for w in normalize_answer(gold).split()]
    same = sum((Counter(p) & Counter(g)).values())
    if same == 0:
        return 0.0
    precision, recall = same / len(p), same / len(g)
    return 2 * precision * recall / (precision + recall)


def f1_multi(prediction, gold, stem):
    preds = [x.strip() for x in prediction.split(",")]
    golds = [x.strip() for x in gold.split(",")]
    return sum(max(f1_score(p, g, stem) for p in preds) for g in golds) / len(golds)


def official_score(q, prediction, stem):
    cat = q["category"]
    if cat == 5:
        low = prediction.lower()
        return 1.0 if ("no information available" in low or "not mentioned" in low) else 0.0
    gold = q["gold"].split(";")[0].strip() if cat == 3 else q["gold"]
    return f1_multi(prediction, gold, stem) if cat == 1 else f1_score(prediction, gold, stem)


def judge_prompt(q, prediction):
    return JUDGE_PROMPT.format(question=q["question"], gold=q["gold"], answer=prediction)


def judge_label(text):
    """The last CORRECT or WRONG in the reply decides."""
    found = re.findall(r"\b(CORRECT|WRONG)\b", text.upper())
    return bool(found) and found[-1] == "CORRECT"
