"""Offline checks of the benchmark scoring and prompt plumbing (no server, no model calls)."""
import os
import sys
import unittest
from types import SimpleNamespace

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))

from benchlib import pipeline, porter, pricing  # noqa: E402
from locomo import protocol as locomo  # noqa: E402
from longmemeval import protocol as lme  # noqa: E402


class PorterTest(unittest.TestCase):
    def test_reference_words(self):
        # Pairs from the reference vocabulary of the original Porter algorithm.
        for word, want in [("caresses", "caress"), ("ponies", "poni"), ("cats", "cat"), ("feed", "feed"),
                           ("agreed", "agre"), ("plastered", "plaster"), ("motoring", "motor"), ("sing", "sing"),
                           ("hopping", "hop"), ("falling", "fall"), ("happy", "happi"), ("relational", "relat"),
                           ("generalization", "gener"), ("adjustment", "adjust"), ("controlling", "control"),
                           ("rate", "rate"), ("cease", "ceas")]:
            self.assertEqual(porter.stem(word), want, word)


class LocomoScoringTest(unittest.TestCase):
    stem = staticmethod(porter.stem)

    def q(self, cat, gold, qid="conv-1-q0", adversarial=None):
        return {"qid": qid, "category": cat, "question": "When?", "gold": gold, "adversarial_answer": adversarial}

    def test_single_hop_f1_normalizes(self):
        self.assertEqual(locomo.official_score(self.q(4, "The running shoes"), "running shoes!", self.stem), 1.0)
        self.assertEqual(locomo.official_score(self.q(4, "Paris"), "London", self.stem), 0.0)

    def test_multi_hop_splits_on_commas(self):
        score = locomo.official_score(self.q(1, "pottery, camping"), "camping, pottery", self.stem)
        self.assertEqual(score, 1.0)
        self.assertEqual(locomo.official_score(self.q(1, "pottery, camping"), "pottery", self.stem), 0.5)

    def test_open_domain_uses_first_gold(self):
        self.assertEqual(locomo.official_score(self.q(3, "likely yes; she said so"), "likely yes", self.stem), 1.0)

    def test_adversarial_needs_not_mentioned(self):
        q = self.q(5, locomo.NOT_MENTIONED, adversarial="a dog")
        self.assertEqual(locomo.official_score(q, "Not mentioned in the conversation", self.stem), 1.0)
        self.assertEqual(locomo.official_score(q, "a dog", self.stem), 0.0)

    def test_cat5_options_resolve_both_ways(self):
        q = self.q(5, locomo.NOT_MENTIONED, adversarial="a dog")
        opts = locomo.cat5_options(q)
        self.assertEqual({opts["a"], opts["b"]}, {locomo.NOT_MENTIONED, "a dog"})
        self.assertEqual(locomo.resolve_cat5("(a)", q), opts["a"])
        self.assertEqual(locomo.resolve_cat5("b", q), opts["b"])
        self.assertEqual(locomo.resolve_cat5("something else", q), "something else")
        self.assertIn("(a)", locomo.answer_prompt(q, ("A", "B"), "m"))

    def test_judge_label_takes_last_verdict(self):
        self.assertTrue(locomo.judge_label("It is not WRONG to round.\nCORRECT"))
        self.assertFalse(locomo.judge_label("Looks CORRECT at first, but the year differs.\nWRONG"))
        self.assertFalse(locomo.judge_label("no verdict"))

    def test_ingest_items_carry_session_dates(self):
        sample = {"conversation": {"speaker_a": "Ann", "speaker_b": "Bo",
                                   "session_2": [{"speaker": "Bo", "text": "Hi"}], "session_2_date_time": "1:56 pm on 8 May, 2023",
                                   "session_1": [{"speaker": "Ann", "text": "Hey", "blip_caption": "a cat"}],
                                   "session_1_date_time": "9:00 am on 1 May, 2023"}}
        items = locomo.ingest_items(sample)
        self.assertEqual([i["document_id"] for i in items], ["session-1", "session-2"])
        self.assertEqual(items[0]["content"], "[2023-05-01] Ann: Hey [shared an image: a cat]")
        self.assertEqual(items[1]["timestamp"], "2023-05-08T13:56:00Z")


class LongMemEvalTest(unittest.TestCase):
    def entry(self, qid="q1", qtype="temporal-reasoning"):
        return {"question_id": qid, "question_type": qtype, "question": "How many days?", "answer": "3 days",
                "question_date": "2023/05/30 (Tue) 10:00"}

    def test_parse_date(self):
        self.assertEqual(lme.parse_date("2023/05/20 (Sat) 02:21").strftime("%Y-%m-%d %H:%M"), "2023-05-20 02:21")

    def test_judge_prompt_follows_task(self):
        self.assertEqual(lme.task(self.entry("q1_abs")), "abstention")
        self.assertIn("off-by-one", lme.judge_prompt(self.entry(), "4 days"))
        self.assertIn("unanswerable", lme.judge_prompt(self.entry("q1_abs"), "I don't know"))
        self.assertTrue(lme.judge_label("Yes."))
        self.assertFalse(lme.judge_label("no"))

    def test_subset_is_stratified_and_deterministic(self):
        data = [self.entry(f"q{i}", t) for i in range(10) for t in ("a", "b")]
        one, two = lme.subset(data, 3, 7), lme.subset(data, 3, 7)
        self.assertEqual([e["question_id"] for e in one], [e["question_id"] for e in two])
        self.assertEqual(sorted(e["question_type"] for e in one), ["a"] * 3 + ["b"] * 3)
        self.assertEqual(len(lme.subset(data, 0, 7)), 20)


class PipelineTest(unittest.TestCase):
    def test_format_memories_orders_by_date_without_ids(self):
        text = pipeline.format_memories([{"id": "x2", "text": "later", "memory_context": {"observed_at": "2023-06-01T00:00:00Z"}},
                                         {"id": "x1", "text": "earlier", "memory_context": {"observed_at": "2023-05-01T00:00:00Z"}}])
        self.assertEqual(text, "[2023-05-01] earlier\n\n[2023-06-01] later")

    def test_percentile_interpolates(self):
        self.assertIsNone(pipeline.percentile([], 50))
        self.assertEqual(pipeline.percentile([1, 2, 3, 4], 50), 2.5)
        self.assertEqual(pipeline.percentile([5], 99), 5)

    def test_summarize_groups_and_overall(self):
        rows = [{"cat": "a", "f1": 1.0}, {"cat": "a", "f1": 0.0}, {"cat": "b", "f1": None}]
        out = pipeline.summarize(rows, "cat", ["f1"])
        self.assertEqual(out["a"], {"n": 2, "f1": 0.5})
        self.assertEqual(out["b"], {"n": 1, "f1": None})
        self.assertEqual(out["overall"]["n"], 3)


class PricingTest(unittest.TestCase):
    def test_lookup_and_cost(self):
        prices = {"claude-haiku-5-5": {"input": 0.1, "output": 0.5}, "gpt-4o": {"input": 2.5, "output": 10}}
        self.assertEqual(pricing.price("claude-cli:claude-haiku-5-5", prices), (0.1, 0.5))
        self.assertEqual(pricing.price("openai:gpt-4o-2024-08-06", prices), (2.5, 10))
        self.assertIsNone(pricing.price("opencode:unknown/model", prices))
        c = SimpleNamespace(input_tokens=1_000_000, cache_read_tokens=0, cache_write_tokens=0, output_tokens=1_000_000)
        self.assertAlmostEqual(pricing.cost("openai:gpt-4o", c, prices), 12.5)

    def test_bundled_table_parses(self):
        self.assertIn("claude-haiku-5-5", pricing.table())


if __name__ == "__main__":
    unittest.main()
