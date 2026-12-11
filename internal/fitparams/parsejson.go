package fitparams

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// Schema is the JSON form's schema string this build reads.
const Schema = "potluck-fit/1"

// The JSON form as printed (llama fork change 12). Every figure is a
// pointer: a missing one rejects the run. Unknown fields are ignored here
// and kept in Projection.Raw.
type (
	jsonOut struct {
		Schema *string `json:"schema"`
		Unit   *string `json:"unit"`
		Build  *struct {
			Commit *string `json:"commit"`
		} `json:"build"`
		Devices   *[]jsonDevice `json:"devices"`
		Host      *jsonHost     `json:"host"`
		NCtx      int           `json:"n_ctx"`
		TypeK     string        `json:"type_k"`
		TypeV     string        `json:"type_v"`
		FlashAttn string        `json:"flash_attn"`
	}
	jsonFigs struct {
		Model   *int `json:"model"`
		Context *int `json:"context"`
		Compute *int `json:"compute"`
		Output  *int `json:"output"`
		Self    *int `json:"self"`
		Scratch *int `json:"scratch"` // optional: builds before fork change 13 lack it
	}
	jsonDevice struct {
		Index   *int    `json:"index"`
		Name    *string `json:"name"`
		Kind    string  `json:"kind"`
		Backend string  `json:"backend"`
		jsonFigs
		Draft *jsonFigs `json:"draft"`
	}
	jsonHost struct {
		Name          *string `json:"name"`
		ModelResident *int    `json:"model_resident"`
		ModelLazy     *int    `json:"model_mapped_lazy"`
		jsonFigs
		Draft *jsonFigs `json:"draft"`
	}
)

// parseJSON reads the JSON form: exactly one object; schema Schema; unit
// MiB; a build commit of hex digits; devices[] with index i at position i,
// a name and every figure; a host with every figure. Every figure is in
// 0..MaxMiB, self is the sum of its parts (model + context + compute +
// output, the host's model_resident in place of its model, plus a draft's
// self) and a draft's self the sum of its own parts, and the host's model
// is model_resident + model_mapped_lazy; each within one MiB per part, as
// the tool rounds every figure up on its own. Parse checks the device names
// and the model file.
func parseJSON(stdout string) (Projection, error) {
	raw := bytes.TrimSpace([]byte(stdout))
	dec := json.NewDecoder(bytes.NewReader(raw))
	var o jsonOut
	if err := dec.Decode(&o); err != nil {
		return Projection{}, fmt.Errorf("the JSON output cannot be read: %v", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return Projection{}, fmt.Errorf("the JSON output has more than one object")
	}
	switch {
	case o.Schema == nil:
		return Projection{}, fmt.Errorf("the JSON output has no schema")
	case *o.Schema != Schema:
		return Projection{}, fmt.Errorf("the JSON output is schema %q, this build reads %q", clip(*o.Schema), Schema)
	case o.Unit == nil || *o.Unit != "MiB":
		return Projection{}, fmt.Errorf("the JSON output's unit is not MiB")
	case o.Build == nil || o.Build.Commit == nil || !isCommit(*o.Build.Commit):
		return Projection{}, fmt.Errorf("the JSON output names no build commit")
	case o.Devices == nil:
		return Projection{}, fmt.Errorf("the JSON output has no devices")
	case o.Host == nil:
		return Projection{}, fmt.Errorf("the JSON output has no %s", HostName)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return Projection{}, fmt.Errorf("the JSON output cannot be read: %v", err)
	}
	p := Projection{LazySplit: true, Build: *o.Build.Commit, NCtx: max(o.NCtx, 0), FlashAttn: o.FlashAttn == "enabled" || o.FlashAttn == "on", Raw: compact.Bytes()}
	p.KVQuant = quantType(o.TypeK) || quantType(o.TypeV)
	p.ScratchKnown = o.Host.Scratch != nil
	for _, d := range *o.Devices {
		p.ScratchKnown = p.ScratchKnown || d.Scratch != nil
	}
	for i, d := range *o.Devices {
		what := fmt.Sprintf("device %d", i+1)
		if d.Index == nil || *d.Index != i {
			return Projection{}, fmt.Errorf("%s: index is not %d", what, i)
		}
		if d.Name == nil || strings.TrimSpace(*d.Name) == "" {
			return Projection{}, fmt.Errorf("%s: no name", what)
		}
		what = fmt.Sprintf("device %d (%s)", i+1, clip(*d.Name))
		f, err := d.figures(what)
		if err != nil {
			return Projection{}, err
		}
		dr, err := draftOf(what, d.Draft)
		if err != nil {
			return Projection{}, err
		}
		if err := selfAgrees(what, f.SelfMiB, []int{f.ModelMiB, f.ContextMiB, f.ComputeMiB, f.OutputMiB}, dr); err != nil {
			return Projection{}, err
		}
		p.Devices = append(p.Devices, Device{Name: *d.Name, Kind: d.Kind, Backend: d.Backend, Figures: f, Draft: dr})
	}
	h := o.Host
	if h.Name != nil && *h.Name != HostName {
		return Projection{}, fmt.Errorf("the host entry is named %q, not %s", clip(*h.Name), HostName)
	}
	resident, err := figure(HostName, "model_resident", h.ModelResident)
	if err != nil {
		return Projection{}, err
	}
	lazy, err := figure(HostName, "model_mapped_lazy", h.ModelLazy)
	if err != nil {
		return Projection{}, err
	}
	f, err := h.figures(HostName)
	if err != nil {
		return Projection{}, err
	}
	if abs(f.ModelMiB-(resident+lazy)) > 2 {
		return Projection{}, fmt.Errorf("%s: model %d MiB is not model_resident %d + model_mapped_lazy %d", HostName, f.ModelMiB, resident, lazy)
	}
	dr, err := draftOf(HostName, h.Draft)
	if err != nil {
		return Projection{}, err
	}
	if err := selfAgrees(HostName, f.SelfMiB, []int{resident, f.ContextMiB, f.ComputeMiB, f.OutputMiB}, dr); err != nil {
		return Projection{}, err
	}
	p.Host = Host{Figures: f, ResidentMiB: resident, LazyMiB: lazy, Draft: dr}
	return p, nil
}

// figures reads the five figures of j.
func (j jsonFigs) figures(what string) (Figures, error) {
	var v [5]int
	for i, x := range []struct {
		name string
		v    *int
	}{{"model", j.Model}, {"context", j.Context}, {"compute", j.Compute}, {"output", j.Output}, {"self", j.Self}} {
		n, err := figure(what, x.name, x.v)
		if err != nil {
			return Figures{}, err
		}
		v[i] = n
	}
	f := Figures{ModelMiB: v[0], ContextMiB: v[1], ComputeMiB: v[2], OutputMiB: v[3], SelfMiB: v[4]}
	if j.Scratch != nil {
		n, err := figure(what, "scratch", j.Scratch)
		if err != nil {
			return Figures{}, err
		}
		f.ScratchMiB = n
	}
	return f, nil
}

// draftOf reads an entry's draft, nil when there is none.
func draftOf(what string, j *jsonFigs) (*Draft, error) {
	if j == nil {
		return nil, nil
	}
	what += " draft"
	f, err := j.figures(what)
	if err != nil {
		return nil, err
	}
	if err := selfAgrees(what, f.SelfMiB, []int{f.ModelMiB, f.ContextMiB, f.ComputeMiB, f.OutputMiB}, nil); err != nil {
		return nil, err
	}
	return &Draft{ModelMiB: f.ModelMiB, ContextMiB: f.ContextMiB, ComputeMiB: f.ComputeMiB, OutputMiB: f.OutputMiB, SelfMiB: f.SelfMiB, ScratchMiB: f.ScratchMiB}, nil
}

// selfAgrees: self is the sum of parts (and of draft's self) within one MiB
// per part.
func selfAgrees(what string, self int, parts []int, draft *Draft) error {
	sum := 0
	for _, x := range parts {
		sum += x
	}
	n := len(parts)
	if draft != nil {
		sum += draft.SelfMiB
		n++
	}
	if abs(self-sum) > n {
		return fmt.Errorf("%s: self %d MiB is not the sum of its parts (%d MiB, within %d)", what, self, sum, n)
	}
	return nil
}

// quantType: t names a quantized KV type (q8_0, q4_0, ...), not a float.
func quantType(t string) bool {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "", "f32", "f16", "bf16":
		return false
	}
	return true
}

// figure is one required figure in 0..MaxMiB.
func figure(what, name string, v *int) (int, error) {
	switch {
	case v == nil:
		return 0, fmt.Errorf("%s: no %s figure", what, name)
	case *v < 0 || *v > MaxMiB:
		return 0, fmt.Errorf("%s: %s %d is not a whole number of MiB in 0..%d", what, name, *v, MaxMiB)
	}
	return *v, nil
}

// isCommit: s is 7 to 40 hex digits.
func isCommit(s string) bool {
	if len(s) < 7 || len(s) > 40 {
		return false
	}
	for _, r := range strings.ToLower(s) {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}
