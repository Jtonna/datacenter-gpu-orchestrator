package main

import (
	"testing"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/scheduler"
)

// A load's machines have their part from the placement before their agents
// report a role: the host node of the instance host, the rest workers.
func TestPlacedRoles(t *testing.T) {
	st := &scheduler.Status{Instances: []scheduler.InstanceStatus{{
		Profile: "big", State: "starting", Host: scheduler.HostOnNode, HostNode: "mac-h",
		Nodes: []scheduler.PlacedNodeStatus{{ID: "mac-h"}, {ID: "mac-w1"}, {ID: "mac-w2"}},
	}}}
	got := placedRoles(st)
	if got["mac-h"] != "host" || got["mac-w1"] != "worker" || got["mac-w2"] != "worker" || len(got) != 3 {
		t.Fatalf("%v", got)
	}
	if len(placedRoles(nil)) != 0 {
		t.Fatal("no status, no roles")
	}
}
