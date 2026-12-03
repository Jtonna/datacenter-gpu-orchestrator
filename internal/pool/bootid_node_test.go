package pool

import (
	"strings"
	"testing"
)

// The agent's boot id reaches the node view (core.Node.BootID); a later
// heartbeat without boot_id clears it, and a bad value is silently dropped.
func TestBootIDNodeFromHeartbeat(t *testing.T) {
	r := newRig(t)
	r.p.Register(regReq(upID))
	body := strings.Replace(string(hbBody("s1", "", true, "true")), `"seq":1,`, `"seq":1,"boot_id":"0123456789abcdef0123456789abcdef",`, 1)
	if res := r.p.Heartbeat(upID, []byte(body)); res.Status != 200 {
		t.Fatalf("heartbeat %d %s", res.Status, res.Err)
	}
	if n, _ := r.node(upID); n.BootID != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("node %+v", n)
	}
	// A later heartbeat without boot_id: BootID is "" again.
	r.heartbeat(upID)
	if n, _ := r.node(upID); n.BootID != "" {
		t.Fatalf("node %+v", n)
	}
}

// TestBootIDNodeBadValueDropped: a heartbeat with a bad boot id returns 200
// and the node's BootID is "".
func TestBootIDNodeBadValueDropped(t *testing.T) {
	r := newRig(t)
	r.p.Register(regReq(upID))
	good := strings.Replace(string(hbBody("s1", "", true, "true")), `"seq":1,`, `"seq":1,"boot_id":"0123456789abcdef0123456789abcdef",`, 1)
	if res := r.p.Heartbeat(upID, []byte(good)); res.Status != 200 {
		t.Fatalf("heartbeat %d %s", res.Status, res.Err)
	}
	if n, _ := r.node(upID); n.BootID == "" {
		t.Fatalf("valid boot id not kept: %+v", n)
	}
	// The bad value replaces it with "", it does not keep the old one.
	body := strings.Replace(string(hbBody("s1", "", true, "true")), `"seq":1,`, `"seq":1,"boot_id":"not a boot id",`, 1)
	if res := r.p.Heartbeat(upID, []byte(body)); res.Status != 200 {
		t.Fatalf("heartbeat %d %s", res.Status, res.Err)
	}
	if n, _ := r.node(upID); n.BootID != "" {
		t.Fatalf("node %+v", n)
	}
}
