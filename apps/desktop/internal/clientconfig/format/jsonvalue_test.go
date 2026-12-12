package format

import "testing"

func TestObjectsKeepTheirMemberOrder(t *testing.T) {
	value := Object{{"version", Number("2")}, {"b", map[string]any{"y": true, "x": nil}}, {"a", Object{}}}
	if got := Encode(value); got != `{"version":2,"b":{"x":null,"y":true},"a":{}}` {
		t.Errorf("compact %s", got)
	}
	want := "{\n  \"version\": 2,\n  \"b\": {\n    \"x\": null,\n    \"y\": true\n  },\n  \"a\": {}\n}"
	if got := EncodePretty(value); got != want {
		t.Errorf("pretty %q", got)
	}
}

func TestMembersMayHaveDotsInTheirNames(t *testing.T) {
	text := "{\n  // agents\n  \"agent_servers\": {\n    \"a.b\": { \"command\": \"x\" }, // kept\n  },\n}\n"
	doc, err := ParseJSON(text, JSONFormat{Syntax: &JSONCTrailing})
	if err != nil {
		t.Fatal(err)
	}
	parents := []string{"agent_servers"}
	if value, ok, present := doc.Member(parents, "a.b"); !ok || !present || value.(map[string]any)["command"] != "x" {
		t.Fatalf("member = %v %v %v", value, ok, present)
	}
	if _, _, present := doc.Member(parents, "a"); present {
		t.Fatal("a dotted name was split")
	}
	if err := doc.SetMember(parents, "Codex · AstrLink v1.2", map[string]any{"command": "y"}, NoRank); err != nil {
		t.Fatal(err)
	}
	doc.RemoveMember(parents, "a.b")
	doc.RemoveMember(parents, "missing.name")
	want := "{\n  // agents\n  \"agent_servers\": {\n    \"Codex · AstrLink v1.2\": {\n      \"command\": \"y\",\n    },\n  },\n}\n"
	if got := doc.Render(); got != want {
		t.Fatalf("rendered %q", got)
	}
	if err := doc.SetMember([]string{"new.parent"}, "x", true, NoRank); err != nil {
		t.Fatal(err)
	}
	if value, _, _ := doc.Member([]string{"new.parent"}, "x"); value != true || doc.Has("new") {
		t.Fatalf("a dotted parent was split: %v", value)
	}
}

func TestInvalidJSONNamesThePositionSerdeDoes(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		// At the end of the text the column is the last character's.
		{`{"env": `, "is not valid JSON (line 1, column 8)"},
		{"{\n  \"a\": 1,\n", "is not valid JSON (line 3, column 0)"},
		{`{"a" 1}`, "is not valid JSON (line 1, column 6)"},
	} {
		_, err := ParseJSON(tc.text, JSONFormat{})
		if invalid, ok := err.(*Invalid); !ok || invalid.Message != tc.want {
			t.Errorf("%q: %v", tc.text, err)
		}
	}
}
