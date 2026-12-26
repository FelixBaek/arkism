"""Focused contracts for explicitly bounded recall candidate pools."""

import json
import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from update_api_contracts import Schemas, check_request_fields, fill_request_bodies, unique_keys


class UniqueKeysTest(unittest.TestCase):
    def test_a_key_written_twice_in_one_object_is_refused(self):
        self.assertEqual(json.loads('{"a": {"b": 1}, "b": 2}', object_pairs_hook=unique_keys), {"a": {"b": 1}, "b": 2})
        with self.assertRaisesRegex(SystemExit, "'description' is written twice"):
            json.loads('{"get": {"description": "old", "description": "new"}}', object_pairs_hook=unique_keys)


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


class RequestFieldTest(unittest.TestCase):
    def check(self, note, unsent=None):
        def struct(**fields):
            return {"params": [], "source": "x.go", "comment": "", "type": {"kind": "struct", "fields": [
                {"name": n, "optional": True, "comment": "", "type": t} for n, t in fields.items()]}}
        text = {"kind": "name", "name": "string"}
        types = {"memory.NoteInput": struct(text=text, links={"kind": "array", "slice": True, "elem": {"kind": "name", "name": "memory.Link"}}),
                 "memory.Link": struct(url=text, title=text)}
        doc = {"paths": {"/v1/notes": {"post": {"requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/Note"}}}}}}},
               "components": {"schemas": {"Note": {"type": "object", "properties": note}}}}
        check_request_fields(doc, types, {"POST /v1/notes": "NoteInput"}, {"POST /v1/notes": unsent or {}})

    def links(self, *names):
        return {"type": "array", "items": {"type": "object", "properties": {n: {"type": "string"} for n in names}}}

    def test_a_complete_body_passes(self):
        self.check({"text": {"type": "string"}, "links": self.links("url", "title")})

    def test_a_missing_field_fails_at_any_depth(self):
        with self.assertRaisesRegex(ValueError, "POST /v1/notes: text of NoteInput is missing"):
            self.check({"links": self.links("url", "title")})
        with self.assertRaisesRegex(ValueError, r"links\[\]\.title of NoteInput is missing"):
            self.check({"text": {"type": "string"}, "links": self.links("url")})

    def test_an_omission_needs_a_reason_and_only_while_it_lasts(self):
        self.check({"text": {"type": "string"}, "links": self.links("url")}, {"links[]": "ignored"})
        with self.assertRaisesRegex(ValueError, "no longer needs"):
            self.check({"text": {"type": "string"}, "links": self.links("url", "title")}, {"links[]": "ignored"})


if __name__ == "__main__":
    unittest.main()
