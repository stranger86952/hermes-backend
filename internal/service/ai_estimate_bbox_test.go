package service

import (
	"encoding/json"
	"testing"
)

func TestParseEstimateBBoxesRoundsFloats(t *testing.T) {
	raw := []json.RawMessage{
		json.RawMessage(`{"imageIndex":0,"xMin":100.4,"yMin":99.6,"xMax":800,"yMax":700.5}`),
	}
	got := parseEstimateBBoxes(raw)
	if len(got) != 1 {
		t.Fatalf("expected 1 bbox, got %d", len(got))
	}
	bb := got[0]
	if bb.ImageIndex != 0 || bb.XMin != 100 || bb.YMin != 100 || bb.XMax != 800 || bb.YMax != 701 {
		t.Fatalf("unexpected bbox: %+v", bb)
	}
}

func TestParseEstimateBBoxesSkipsMalformed(t *testing.T) {
	raw := []json.RawMessage{
		json.RawMessage(`{"imageIndex":0,"xMin":10,"yMin":10,"xMax":90,"yMax":90}`),
		json.RawMessage(`"not-an-object"`),
		json.RawMessage(`{"imageIndex":1,"xMin":20,"yMin":20,"xMax":80,"yMax":80}`),
	}
	got := parseEstimateBBoxes(raw)
	if len(got) != 2 {
		t.Fatalf("expected 2 bboxes, got %d", len(got))
	}
	if got[1].ImageIndex != 1 {
		t.Fatalf("unexpected second bbox: %+v", got[1])
	}
}

func TestParseEstimateBBoxesEmpty(t *testing.T) {
	if got := parseEstimateBBoxes(nil); len(got) != 0 {
		t.Fatalf("expected 0 bboxes, got %d", len(got))
	}
}
