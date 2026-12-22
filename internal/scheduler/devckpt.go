package scheduler

import (
	"strconv"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/core"
	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/llamaflags"
)

// Context checkpoints kept on the devices (llama --ctx-checkpoints-device N,
// potluck-llama-v0.4.4 and later). The newest N checkpoints of every slot
// stay on the devices that hold the state: each device keeps N x slots
// copies of its part of the checkpoint cell, allocated on first use and
// kept for the life of the load, so they are counted from load. A device's
// part is the cell x its share of the recurrent (or window) layers; the
// layers are spread with the weights, so the share is the device's model
// buffers over all devices' model buffers.

// devCkptCopies is N x slots for p: its own --ctx-checkpoints-device in
// extra_args, else the ctx_checkpoints_device setting; 0 turns it off.
func (c *schedCore) devCkptCopies(p *core.Profile) int {
	n := c.cfg.Defaults.CtxCheckpointsDevice
	for i, a := range p.ExtraArgs {
		if a == llamaflags.CtxCheckpointsDevice && i+1 < len(p.ExtraArgs) {
			if v, err := strconv.Atoi(p.ExtraArgs[i+1]); err == nil {
				n = v
			}
		}
	}
	if n <= 0 {
		return 0
	}
	return n * max(p.Parallel, 1)
}

// devCkptCellMiB is the MiB all of p's device-held checkpoints take over
// the devices together (N x slots x cell), 0 when off or the model keeps
// no checkpoint (a plain model, an unreadable header).
func (c *schedCore) devCkptCellMiB(p *core.Profile) float64 {
	copies := c.devCkptCopies(p)
	if copies == 0 {
		return 0
	}
	cs, ok := c.needs.(CheckpointSizer)
	if !ok {
		return 0
	}
	ck, err := cs.CheckpointOf(p)
	if err != nil || ck.CellBytes <= 0 {
		return 0
	}
	return float64(copies) * float64(ck.CellBytes) / (1 << 20)
}

// devCkptShares is each device line's part of total (devCkptCellMiB), in
// the lines' order, by their model buffers; rounded up.
func devCkptShares(total float64, models []int) []int {
	out := make([]int, len(models))
	sum := 0
	for _, m := range models {
		sum += max(m, 0)
	}
	if total <= 0 || sum == 0 {
		return out
	}
	for i, m := range models {
		if m > 0 {
			v := total * float64(m) / float64(sum)
			out[i] = int(v)
			if float64(out[i]) < v {
				out[i]++
			}
		}
	}
	return out
}
