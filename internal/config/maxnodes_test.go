package config

import (
	"encoding/json"
	"strings"
	"testing"
)

// max_nodes (v116.7): an optional per-profile cap on the nodes one load may
// use, host and workers counted. An int of at least 1, not below the number
// of force_nodes, llama only.
func TestMaxNodesParses(t *testing.T) {
	llama := "  p:\n    model: m.gguf\n    ctx: 4096\n"
	c := mustParse(t, prof(llama))
	if c.Profiles["p"].MaxNodes != 0 {
		t.Fatalf("unset max_nodes = %d, want 0", c.Profiles["p"].MaxNodes)
	}
	for _, n := range []string{"1", "2", "9"} {
		c = mustParse(t, prof(llama+"    max_nodes: "+n+"\n"))
		if got := c.Profiles["p"].MaxNodes; got == 0 || n != itoa(got) {
			t.Fatalf("max_nodes %s parsed as %d", n, got)
		}
	}
	// within force_nodes' length
	c = mustParse(t, prof(llama+"    force_nodes: [a, b]\n    max_nodes: 2\n"))
	if c.Profiles["p"].MaxNodes != 2 {
		t.Fatalf("forced max_nodes = %d", c.Profiles["p"].MaxNodes)
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestMaxNodesRejects(t *testing.T) {
	llama := "  p:\n    model: m.gguf\n    ctx: 4096\n"
	cases := []struct {
		name, yaml string
		want       []string
	}{
		{"zero", prof(llama + "    max_nodes: 0\n"), []string{`profile "p"`, "max_nodes", "at least 1", "got 0"}},
		{"negative", prof(llama + "    max_nodes: -2\n"), []string{"max_nodes", "at least 1", "got -2"}},
		{"not an int", prof(llama + "    max_nodes: two\n"), []string{"cannot unmarshal", "into int"}},
		{"below force_nodes", prof(llama + "    force_nodes: [a, b, c]\n    max_nodes: 2\n"), []string{"max_nodes", "2 is below the 3 nodes force_nodes lists"}},
		{"command profile", prof("  c:\n    kind: command\n    cmd: run ${PORT}\n    needs_mib: 10\n    max_nodes: 1\n"), []string{"max_nodes", "only valid with kind: llama"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := parseErr(tc.yaml, nil)
			if err == nil {
				t.Fatal("parsed, want an error")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Fatalf("error %q lacks %q", err, w)
				}
			}
		})
	}
}

// The profile document (API, stored config) carries max_nodes as written,
// and the schema lists it.
func TestMaxNodesInSpecAndSchema(t *testing.T) {
	two := 2
	b, err := json.Marshal(ProfileSpec{Model: "m.gguf", MaxNodes: &two})
	if err != nil || !strings.Contains(string(b), `"max_nodes":2`) {
		t.Fatalf("spec json %s (%v), want max_nodes 2", b, err)
	}
	b, _ = json.Marshal(ProfileSpec{Model: "m.gguf"})
	if strings.Contains(string(b), "max_nodes") {
		t.Fatalf("unset max_nodes written: %s", b)
	}
	// the API body (JSON) refuses a fraction or a string
	for _, bad := range []string{`{"max_nodes":1.5}`, `{"max_nodes":"2"}`} {
		var sp ProfileSpec
		if err := json.Unmarshal([]byte(bad), &sp); err == nil {
			t.Fatalf("%s decoded to %v, want an error", bad, *sp.MaxNodes)
		}
	}
	found := false
	for _, f := range profileFields {
		if f.Key == "max_nodes" {
			found = true
			if f.Type != "int" || f.Min == nil || *f.Min != 1 || f.AppliesTo != "llama" || !strings.Contains(f.Description, "host") {
				t.Fatalf("schema field %+v", f)
			}
		}
	}
	if !found {
		t.Fatal("max_nodes missing from the profile schema")
	}
}
