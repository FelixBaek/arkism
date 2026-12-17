package memory

import (
	"encoding/json"
	"testing"
)

func TestEncodeRecordKeepsVectorOutOfDoc(t *testing.T) {
	vec := make([]float64, VectorDimension)
	for i := range vec {
		vec[i] = 0.001 * float64(i%7)
	}
	r := Record{ID: "m1", Text: "a fact", Embedding: &Embedding{Provider: "tei", Space: "tei:x", Dimension: VectorDimension, ContentHash: "h", Vector: vec}}
	payload, doc, err := encodeRecord(r)
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Embedding map[string]any `json:"embedding"`
		Text      string         `json:"text"`
	}
	if err := json.Unmarshal(doc, &d); err != nil || d.Text != "a fact" || d.Embedding["space"] != "tei:x" || d.Embedding["dimension"] != float64(VectorDimension) {
		t.Fatal("doc lost the fields search filters on", err, d)
	}
	if v, ok := d.Embedding["vector"]; ok && v != nil {
		t.Fatal("doc still carries the vector")
	}
	back, err := pgDecode(payload)
	if err != nil || back.Embedding == nil || len(back.Embedding.Vector) != VectorDimension || back.Embedding.Vector[6] != vec[6] {
		t.Fatal("payload must keep the vector the service decodes", err)
	}
	if len(r.Embedding.Vector) != VectorDimension {
		t.Fatal("encoding changed the caller's record")
	}
	if len(doc)*4 > len(payload) {
		t.Fatal("doc is not much smaller than the payload", len(doc), len(payload))
	}
	plain, plainDoc, err := encodeRecord(Record{ID: "j1", Kind: "embedding"})
	if err != nil || string(plain) != string(plainDoc) {
		t.Fatal("a record without a vector keeps doc equal to payload", err)
	}
}

func TestStorageDocKeepsUnrelatedPayloads(t *testing.T) {
	for _, in := range []string{`{"id":"a","embedding":null}`, `{"id":"a","embedding":{"space":"s"}}`, `not json`, `{"id":"a"}`} {
		if got := string(storageDoc([]byte(in))); got != in {
			t.Fatalf("%s changed to %s", in, got)
		}
	}
	got := string(storageDoc([]byte(`{"id":"a","embedding":{"space":"s","vector":[0.5,1]},"text":"x <y>"}`)))
	var d struct {
		Embedding map[string]any `json:"embedding"`
		Text      string         `json:"text"`
	}
	if err := json.Unmarshal([]byte(got), &d); err != nil || d.Embedding["space"] != "s" || d.Embedding["vector"] != nil || d.Text != "x <y>" {
		t.Fatal("vector not removed", got, err)
	}
}
