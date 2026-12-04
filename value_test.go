package main

import (
	"encoding/json"
	"testing"
)

func TestEncodeEscapesLikePython(t *testing.T) {
	got := string(EncodePython(Obj{{"n", "Büro 😀 <a&b>/\"\\\n\x7f"}}))
	want := "{\n  \"n\": \"B\\u00fcro \\ud83d\\ude00 <a&b>/\\\"\\\\\\n\\u007f\"\n}"
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestEncodeEmptyContainersAndScalars(t *testing.T) {
	got := string(EncodePython([]any{[]any{}, Obj{}, nil, true, json.Number("7")}))
	if want := "[\n  [],\n  {},\n  null,\n  true,\n  7\n]"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestDecodeKeepsFieldOrder(t *testing.T) {
	v, err := Decode([]byte(`{"b":1,"a":{"d":2,"c":3}}`))
	if err != nil {
		t.Fatal(err)
	}
	o := v.(Obj)
	if o[0].Key != "b" || o[1].Key != "a" {
		t.Fatalf("top order %v", o)
	}
	in := o[1].Val.(Obj)
	if in[0].Key != "d" || in[1].Key != "c" {
		t.Fatalf("inner order %v", in)
	}
	if _, err := Decode([]byte(`{} {}`)); err == nil {
		t.Fatal("trailing data accepted")
	}
}
