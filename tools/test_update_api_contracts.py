"""Focused contracts for explicitly bounded recall candidate pools."""

import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from update_api_contracts import Schemas, fill_request_bodies


class RecallCandidateContractTest(unittest.TestCase):
    def schema(self, mode, name="memory.SpaceRecallQuality"):
        types = {name: {
            "params": [], "source": "internal/memory/recall_quality.go",
            "comment": "Recall quality settings.",
            "type": {"kind": "struct", "fields": [
                {"name": "candidate_pool", "optional": True, "comment": "",
                 "type": {"kind": "name", "name": "int"}},
                {"name": "evidence_selection", "optional": True, "comment": "",
                 "type": {"kind": "name", "name": "bool"}},
                {"name": "local_expand", "optional": True, "comment": "",
                 "type": {"kind": "name", "name": "bool"}},
            ]},
        }}
        generator = Schemas(types)
        ref = generator.named(name, mode)
        return generator.out[ref["$ref"].rsplit("/", 1)[1]]

    def test_request_and_response_share_exact_supported_budgets(self):
        for mode in ("Request", "Response"):
            with self.subTest(mode=mode):
                shape = self.schema(mode)
                pool = shape["properties"]["candidate_pool"]
                self.assertEqual(pool["type"], "integer")
                self.assertEqual(pool["enum"], [0, 50, 100])
                self.assertEqual(pool["default"], 0)
                self.assertNotIn("candidate_pool", shape.get("required", []))
                self.assertFalse(shape["additionalProperties"])

    def test_evidence_selection_is_an_optional_disabled_boolean(self):
        for mode in ("Request", "Response"):
            shape = self.schema(mode)
            flag = shape["properties"]["evidence_selection"]
            self.assertEqual(flag["type"], "boolean")
            self.assertIs(flag["default"], False)
            self.assertNotIn("evidence_selection", shape.get("required", []))

    def test_pool_constraint_does_not_change_local_expansion(self):
        for mode in ("Request", "Response"):
            with self.subTest(mode=mode):
                self.assertEqual(self.schema(mode)["properties"]["local_expand"],
                                 {"type": "boolean"})

    def test_same_field_name_in_other_dto_is_not_constrained(self):
        pool = self.schema("Request", "memory.UnrelatedSettings")["properties"]["candidate_pool"]
        self.assertEqual(pool, {"type": "integer"})


class RequestBodyTest(unittest.TestCase):
    def fill(self, op, required):
        def struct(*names):
            return {"params": [], "source": "x.go", "comment": "", "type": {"kind": "struct", "fields": [
                {"name": n, "optional": False, "comment": "", "type": {"kind": "name", "name": "string"}} for n in names]}}
        types = {"memory.Scope": struct("workspace_id", "project_id", "user_id", "agent_id"), "memory.RoutingGroup": struct("enabled"),
                 "memory.NoteInput": struct("scope", "text")}
        doc = {"paths": {"/v1/notes": {"post": op}}}
        fill_request_bodies(doc, Schemas(types), {"POST /v1/notes": "NoteInput"}, {"POST /v1/notes": "routeJSON"}, required)
        return op

    def test_a_missing_body_is_filled_from_the_handler_type_and_kept_current(self):
        op = self.fill({}, {})
        self.assertEqual(op["x-go-request"], "NoteInput")
        self.assertEqual(op["requestBody"]["content"]["application/json"]["schema"],
                         {"allOf": [{"$ref": "#/components/schemas/WireRequestNoteInput"}, {"required": ["scope"]}]})
        self.fill(op, {"POST /v1/notes": ["text"]})
        self.assertEqual(op["requestBody"]["content"]["application/json"]["schema"]["allOf"][1], {"required": ["scope", "text"]})

    def test_a_hand_written_body_is_left_alone(self):
        op = {"requestBody": {"content": {"application/json": {"schema": {"type": "object"}}}}}
        self.assertEqual(self.fill(dict(op), {}), op)

    def test_an_unknown_required_field_fails(self):
        with self.assertRaisesRegex(ValueError, "missing from NoteInput"):
            self.fill({}, {"POST /v1/notes": ["txt"]})


if __name__ == "__main__":
    unittest.main()
