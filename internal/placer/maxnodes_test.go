package placer

import (
	"strings"
	"testing"
)

// max_nodes (v116.7): the profile's cap on the nodes of one placement. Five
// nodes of 10,000 MiB each, max_pool 4: a 9,000 MiB need fits one node,
// 15,000 two, 25,000 three.
func capNodes() []Candidate {
	return []Candidate{nd("a", 1, 10000), nd("b", 1, 10000), nd("c", 1, 10000), nd("d", 1, 10000), nd("e", 1, 10000)}
}

func capped(need, maxNodes int) Request {
	return with(base(Measured(need)), func(r *Request) { r.MaxNodes = maxNodes })
}

func TestMaxNodesPlace(t *testing.T) {
	runPlaceCases(t, []placeCase{
		{name: "no cap: a three-node need takes three", req: capped(25000, 0), free: capNodes(), want: []string{"a", "b", "c"}},
		{name: "cap 1: one node that fits", req: capped(9000, 1), free: capNodes(), want: []string{"a"}},
		{name: "cap 1: a two-node need does not fit", req: capped(15000, 1), free: capNodes(), wantReason: NoFit},
		{name: "cap 2: a two-node need fits on two", req: capped(15000, 2), free: capNodes(), want: []string{"a", "b"}},
		{name: "cap 2: a one-node need still takes one", req: capped(9000, 2), free: capNodes(), want: []string{"a"}},
		{name: "cap 2: a need that fits only on three does not fit", req: capped(25000, 2), free: capNodes(), wantReason: NoFit},
		{name: "cap 3: the three-node need fits", req: capped(25000, 3), free: capNodes(), want: []string{"a", "b", "c"}},
		{name: "cap above max_pool: max_pool limits", req: capped(45000, 9), free: capNodes(), wantReason: NoFit},
	})
}

// A refusal for the cap names it; one where max_pool limits does not.
func TestMaxNodesReason(t *testing.T) {
	_, err := Place(capped(25000, 2), capNodes())
	np := reasonOf(t, err)
	if np.Reason != NoFit || np.MaxNodes != 2 {
		t.Fatalf("reason %v max_nodes %d, want NoFit 2", np.Reason, np.MaxNodes)
	}
	for _, w := range []string{"does not fit", "max_nodes 2", "the host and every worker counted"} {
		if !strings.Contains(err.Error(), w) {
			t.Fatalf("error %q lacks %q", err, w)
		}
	}
	_, err = Place(capped(45000, 9), capNodes())
	if np := reasonOf(t, err); np.MaxNodes != 0 || strings.Contains(err.Error(), "max_nodes") {
		t.Fatalf("max_pool-limited refusal names max_nodes: %v", err)
	}
}

// The fail-fast capacity check counts only max_nodes nodes: a need that
// fits only on three nodes exceeds the capacity of two.
func TestMaxNodesCapacity(t *testing.T) {
	if err := CheckCapacity(capped(25000, 3), capNodes()); err != nil {
		t.Fatalf("cap 3: %v", err)
	}
	err := CheckCapacity(capped(25000, 2), capNodes())
	np := reasonOf(t, err)
	if np.Reason != ExceedsCapacity || np.CapacityMiB != 20000 || np.MaxNodes != 2 {
		t.Fatalf("cap 2: %+v", np)
	}
	if !strings.Contains(err.Error(), "max_nodes 2") {
		t.Fatalf("error %q does not name max_nodes", err)
	}
	if err := CheckCapacity(capped(9000, 1), capNodes()); err != nil {
		t.Fatalf("cap 1, one-node need: %v", err)
	}
	if err := CheckCapacity(capped(15000, 1), capNodes()); err == nil {
		t.Fatal("cap 1, two-node need: fits, want ExceedsCapacity")
	}
}

// Plan (free plus evictable nodes) holds the cap too: evicting more nodes
// would not let a three-node need take three.
func TestMaxNodesPlan(t *testing.T) {
	free := []Candidate{nd("a", 1, 10000)}
	ev := []Evictable{idle("x", 0, 0, nd("b", 1, 10000), nd("c", 1, 10000))}
	if res, err := Plan(capped(25000, 0), free, ev); err != nil || len(res.Placement.Nodes) != 3 {
		t.Fatalf("no cap: %v %v", placedIDs(res.Placement), err)
	}
	_, err := Plan(capped(25000, 2), free, ev)
	if np := reasonOf(t, err); np.Reason != NoFit || np.MaxNodes != 2 {
		t.Fatalf("cap 2: %v", err)
	}
	res, err := Plan(capped(15000, 2), free, ev)
	if err != nil || len(res.Placement.Nodes) != 2 {
		t.Fatalf("cap 2, two-node need: %v %v", placedIDs(res.Placement), err)
	}
}

// A forced profile lists its nodes: more than max_nodes is invalid input;
// as many is the forced placement.
func TestMaxNodesForced(t *testing.T) {
	req := capped(1000, 2)
	req.Force = []ForcedNode{{Name: "a", ID: "a"}, {Name: "b", ID: "b"}, {Name: "c", ID: "c"}}
	_, err := Place(req, capNodes())
	if np := reasonOf(t, err); np.Reason != InvalidInput || !strings.Contains(np.Detail, "max_nodes 2") {
		t.Fatalf("forced 3 on cap 2: %v", err)
	}
	req.Force = req.Force[:2]
	p, err := Place(req, capNodes())
	if err != nil || len(p.Nodes) != 2 {
		t.Fatalf("forced 2 on cap 2: %v %v", placedIDs(p), err)
	}
	if _, err := Place(capped(1000, -1), capNodes()); reasonOf(t, err).Reason != InvalidInput {
		t.Fatalf("negative max_nodes: %v", err)
	}
}

func TestMaxNodesLimit(t *testing.T) {
	for _, tc := range []struct{ pool, cap, want int }{{4, 0, 4}, {4, 2, 2}, {4, 4, 4}, {4, 9, 4}, {1, 3, 1}} {
		if got := (Request{MaxPool: tc.pool, MaxNodes: tc.cap}).Limit(); got != tc.want {
			t.Fatalf("Limit(max_pool %d, max_nodes %d) = %d, want %d", tc.pool, tc.cap, got, tc.want)
		}
	}
}
