package scheduler

import (
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/needstore"
)

// LastFileStore keeps each node's last ready model file across restarts
// (needstore.Store). A NeedStore without it keeps them for the run only.
type LastFileStore interface {
	AllLastFile() ([]needstore.LastFile, error)
	PutLastFile(needstore.LastFile) error
}

// lastFileRows is each node's stored last ready model file, by node.
type lastFileRows = map[core.NodeID]needstore.LastFile

// restoreLastFiles reads the stored rows (restoreNeeds).
func (c *schedCore) restoreLastFiles(st NeedStore) {
	ls, ok := st.(LastFileStore)
	if !ok {
		return
	}
	rows, err := ls.AllLastFile()
	if err != nil {
		c.log.Warn("stored last model files cannot be read; nodes show no last load until one becomes ready", "err", err)
		return
	}
	for _, r := range rows {
		if c.restoredLast == nil {
			c.restoredLast = map[core.NodeID]needstore.LastFile{}
		}
		c.restoredLast[core.NodeID(r.Node)] = r
	}
}

// noteLastFile records a ready load's model file on node id and queues it for
// the store with the node's boot id.
func (c *schedCore) noteLastFile(id core.NodeID, file string) {
	c.ns(id).lastFile = file
	delete(c.restoredLast, id)
	if c.persist {
		row := needstore.LastFile{Node: string(id), File: file, BootID: c.raw[id].BootID, At: c.now}
		c.needOps = append(c.needOps, needOp{lastFile: &row})
	}
}

// lastFileOn is the model file of the last load that became ready on node
// id: this run's, else the stored one when the node still runs the boot it
// was stored under (both boot ids known and equal); "" otherwise.
func (c *schedCore) lastFileOn(id core.NodeID) string {
	if ns := c.nodes[id]; ns != nil && ns.lastFile != "" {
		return ns.lastFile
	}
	r, ok := c.restoredLast[id]
	if !ok || r.BootID == "" || c.raw[id].BootID != r.BootID {
		return ""
	}
	return r.File
}
