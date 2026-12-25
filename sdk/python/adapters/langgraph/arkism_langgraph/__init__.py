"""Arkism memory as a LangGraph long-term memory store (BaseStore). Pass it to compile(store=...) or
create_agent(store=...) and nodes reach it through runtime.store. Every HTTP call goes through arkism_client;
this module only maps store operations onto it.

Arkism is a reviewed memory, not a key-value table, so the store keeps its rules:
- search with a query recalls approved memories; search without a query, and list_namespaces, return nothing;
- put proposes the value as one memory candidate (the key becomes its subject) that search and get return
  once Arkism's review activates it;
- get reads one approved memory by its Arkism id;
- delete is refused: retiring a memory is a person's decision in Arkism.
"""

import asyncio
import datetime
import json
import logging

from arkism_client import ArkismError, best_effort, remember_message
from langgraph.store.base import BaseStore, GetOp, Item, ListNamespacesOp, PutOp, SearchItem, SearchOp

__all__ = ["ArkismStore"]

log = logging.getLogger("arkism_langgraph")
_USABLE = ("approved", "active")
_KEPT = ("accepted", "candidate", "merged")
_FAILED = object()


def _when(value):
    if isinstance(value, str) and value:
        return datetime.datetime.fromisoformat(value.replace("Z", "+00:00"))
    return datetime.datetime.now(datetime.timezone.utc)


def _value(record):
    return {"text": record["text"], "kind": record.get("kind") or "memory"}


def _matches(value, flt):
    return all(value.get(k) == v for k, v in (flt or {}).items())


def _claim_text(value):
    for key in ("text", "content", "memory"):
        if isinstance(value.get(key), str) and value[key].strip():
            return value[key]
    return json.dumps(value, ensure_ascii=False, sort_keys=True)


class ArkismStore(BaseStore):
    """A BaseStore over one Arkism scope. Namespaces are labels the graph chooses; Arkism keeps every memory
    in the scope given here, and results carry the namespace that was asked for. A search or put that fails
    (server down, permission missing) is logged and the graph goes on; strict=True raises the ArkismError
    instead. A value Arkism refuses is logged too, or raises ValueError with strict. get always raises, because
    None means that there is no such memory."""

    supports_ttl = False

    def __init__(self, client, scope, origin="langgraph-adapter", strict=False):
        self.client, self.scope, self.origin, self.strict = client, scope, origin, strict

    def batch(self, ops):
        return [self._run(op) for op in ops]

    async def abatch(self, ops):
        return await asyncio.to_thread(self.batch, list(ops))

    def _run(self, op):
        if isinstance(op, SearchOp):
            return self._search(op)
        if isinstance(op, GetOp):
            return self._get(op)
        if isinstance(op, PutOp):
            return self._put(op)
        if isinstance(op, ListNamespacesOp):
            return []
        raise ValueError("unknown store operation: %r" % (op,))

    def _search(self, op):
        if not op.query:
            return []
        got = best_effort(lambda: self.client.recall(self.scope, op.query, limit=op.limit + op.offset), None, log, "search", self.strict)
        items = (got or {}).get("items") or []
        found = [SearchItem(namespace=op.namespace_prefix, key=h.get("id") or "", value=_value(h),
                            created_at=_when(h.get("created_at")), updated_at=_when(h.get("created_at")), score=h.get("score"))
                 for h in items if h.get("text")]
        found = [i for i in found if _matches(i.value, op.filter)]
        return found[op.offset:op.offset + op.limit]

    def _get(self, op):
        try:
            record = self.client.get_v1_by_collection_by_id("memories", op.key, query=self.scope)
        except ArkismError as err:
            if err.status == 404:
                return None
            raise
        if not record or record.get("status") not in _USABLE or not record.get("text"):
            return None
        return Item(value=_value(record), key=record["id"], namespace=op.namespace,
                    created_at=_when(record.get("created_at")), updated_at=_when(record.get("updated_at")))

    def _put(self, op):
        if op.value is None:
            raise NotImplementedError("Arkism memories are not deleted by agents; a person retires them in Arkism.")
        result = best_effort(lambda: self.client.remember(self.scope, _claim_text(op.value), subject=op.key or "memory", origin=self.origin),
                             _FAILED, log, "put", self.strict)
        if result is _FAILED:
            return None
        if [i for i in (result or {}).get("items") or [] if i.get("status") in _KEPT]:
            return None
        if self.strict:
            raise ValueError("put %r: %s" % (op.key, remember_message(result)))
        log.warning("put %r: %s", op.key, remember_message(result))
        return None
