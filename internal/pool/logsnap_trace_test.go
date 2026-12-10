package pool

import "testing"

func TestLogSnapshot_TraceLookups(t *testing.T) {
	s := &LogSnapshot{
		nodes: map[string]LogNode{"aa": {Name: "ps5-a"}, "bb": {Name: "ps5-b"}},
		launches: map[string]logLaunch{
			"ln-1": {node: "aa", profile: "m", key: "in-1-1"},
			"ln-2": {node: "bb", profile: "m", key: "in-1-1"},
			"ln-3": {node: "bb", profile: "n", key: "in-2-2"},
		},
		current: map[string]string{"aa": "ln-1"}, // bb holds two: not current
	}
	if id, prof, key, ok := s.Current("aa"); !ok || id != "ln-1" || prof != "m" || key != "in-1-1" {
		t.Fatalf("current aa = %q %q %q %v", id, prof, key, ok)
	}
	if _, _, _, ok := s.Current("bb"); ok {
		t.Fatal("a node with two launches has no current one")
	}
	if s.InstanceKey("ln-3", "bb") != "in-2-2" || s.InstanceKey("ln-3", "aa") != "" {
		t.Fatal("instance key lookup must match the node")
	}
	if id, ok := s.IDByName("ps5-b"); !ok || id != "bb" {
		t.Fatalf("by name %q %v", id, ok)
	}
	if id, ok := s.IDByName("aa"); !ok || id != "aa" {
		t.Fatalf("an id is its own id: %q %v", id, ok)
	}
}
