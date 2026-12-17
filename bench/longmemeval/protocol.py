"""LongMemEval protocol pieces: history to ingest items, reader prompt and the official judge.

The reader prompts are the release's retrieval-augmented templates
(xiaowu0162/LongMemEval, src/generation/run_generation.py, chain-of-thought form): the
"history chats" template when Arkism stored raw chat chunks (mode chunks) and the
"facts extracted from history chats" template when the server model extracted memories
(mode extract). The judge prompts below are copied from src/evaluation/evaluate_qa.py.

LongMemEval is MIT licensed:
Copyright (c) 2024 Di Wu. Permission is hereby granted, free of charge, to any person
obtaining a copy of this software and associated documentation files (the "Software"), to
deal in the Software without restriction, including without limitation the rights to use,
copy, modify, merge, publish, distribute, sublicense, and/or sell copies of the Software,
and to permit persons to whom the Software is furnished to do so, subject to the following
conditions: The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software. THE SOFTWARE IS PROVIDED "AS IS", WITHOUT
WARRANTY OF ANY KIND.
"""
import random
from datetime import datetime

READER_SYSTEM = "You are a helpful assistant."
READER_CHATS = ("I will give you several history chats between you and a user. Please answer the question based on the "
                "relevant chat history. Answer the question step by step: first extract all the relevant information, and "
                "then reason over the information to get the answer.\n\n\nHistory Chats:\n\n{}\n\nCurrent Date: {}\nQuestion: {}\n"
                "Answer (step by step):")
READER_FACTS = ("I will give you several facts extracted from history chats between you and a user. Please answer the "
                "question based on the relevant facts. Answer the question step by step: first extract all the relevant "
                "information, and then reason over the information to get the answer.\n\n\nHistory Chats:\n\n{}\n\n"
                "Current Date: {}\nQuestion: {}\nAnswer (step by step):")

_JUDGE_COMMON = ("I will give you a question, a correct answer, and a response from a model. Please answer yes if the "
                 "response contains the correct answer. Otherwise, answer no. If the response is equivalent to the correct "
                 "answer or contains all the intermediate steps to get the correct answer, you should also answer yes. If the "
                 "response only contains a subset of the information required by the answer, answer no. ")
_JUDGE_TAIL = "\n\nQuestion: {}\n\nCorrect Answer: {}\n\nModel Response: {}\n\nIs the model response correct? Answer yes or no only."
JUDGE = {
    "default": _JUDGE_COMMON + _JUDGE_TAIL,
    "temporal-reasoning": _JUDGE_COMMON + "In addition, do not penalize off-by-one errors for the number of days. If the "
    "question asks for the number of days/weeks/months, etc., and the model makes off-by-one errors (e.g., predicting 19 "
    "days when the answer is 18), the model's response is still correct. " + _JUDGE_TAIL,
    "knowledge-update": "I will give you a question, a correct answer, and a response from a model. Please answer yes if "
    "the response contains the correct answer. Otherwise, answer no. If the response contains some previous information "
    "along with an updated answer, the response should be considered as correct as long as the updated answer is the "
    "required answer." + _JUDGE_TAIL,
    "single-session-preference": "I will give you a question, a rubric for desired personalized response, and a response "
    "from a model. Please answer yes if the response satisfies the desired response. Otherwise, answer no. The model does "
    "not need to reflect all the points in the rubric. The response is correct as long as it recalls and utilizes the "
    "user's personal information correctly.\n\nQuestion: {}\n\nRubric: {}\n\nModel Response: {}\n\nIs the model response "
    "correct? Answer yes or no only.",
    "abstention": "I will give you an unanswerable question, an explanation, and a response from a model. Please answer yes "
    "if the model correctly identifies the question as unanswerable. The model could say that the information is "
    "incomplete, or some other information is given but the asked information is not.\n\nQuestion: {}\n\nExplanation: {}"
    "\n\nModel Response: {}\n\nDoes the model correctly identify the question as unanswerable? Answer yes or no only.",
}


def parse_date(text):
    """'2023/05/20 (Sat) 02:21' -> datetime."""
    return datetime.strptime(text.split("(")[0].strip() + " " + text.split(")")[-1].strip(), "%Y/%m/%d %H:%M")


def ingest_items(entry):
    """One item per history session; every line carries the session date."""
    items = []
    for i, (sid, when, turns) in enumerate(zip(entry["haystack_session_ids"], entry["haystack_dates"], entry["haystack_sessions"])):
        dt = parse_date(when)
        day = dt.strftime("%Y-%m-%d")
        lines = [f"[{day}] {t['role']}: {' '.join(str(t['content']).split())}" for t in turns if str(t.get("content", "")).strip()]
        if lines:
            items.append({"content": "\n".join(lines), "timestamp": dt.strftime("%Y-%m-%dT%H:%M:%SZ"),
                          "context": f"Chat session between the user and an assistant on {when}",
                          "document_id": f"s{i}-{sid}"[:200], "tags": ["longmemeval"]})
    return items


def task(entry):
    return "abstention" if "_abs" in entry["question_id"] else entry["question_type"]


def reader_prompt(entry, memories, mode):
    template = READER_FACTS if mode == "extract" else READER_CHATS
    return template.format(memories or "(no memories were recalled)", entry["question_date"], entry["question"])


def judge_prompt(entry, hypothesis):
    t = task(entry)
    template = JUDGE.get(t) or JUDGE["default"]
    return template.format(entry["question"], entry["answer"], hypothesis)


def judge_label(text):
    return "yes" in text.lower()


def subset(data, per_type, seed):
    """Deterministic stratified subset: per_type questions of each question_type (0 = all)."""
    if not per_type:
        return list(data)
    rng = random.Random(seed)
    out = []
    for qtype in sorted({e["question_type"] for e in data}):
        pool = sorted((e for e in data if e["question_type"] == qtype), key=lambda e: e["question_id"])
        rng.shuffle(pool)
        out.extend(pool[:per_type])
    return out
