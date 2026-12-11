package scheduler

import (
	"slices"
	"testing"
)

// The fill reserve follows the projected context buffers: a device with
// half the context grows by half; whole on one device; by the model buffers
// when no device has a context buffer; rounded up.
func TestFillShares(t *testing.T) {
	cases := []struct {
		name string
		fill int
		proj []projShare
		want []int
	}{
		{"one device", 1024, []projShare{{model: 9000, context: 1200}}, []int{1024}},
		{"by context", 1024, []projShare{{model: 4700, context: 260}, {model: 9500, context: 1270}, {model: 9500, context: 1270}}, []int{96, 465, 465}},
		{"by model without context", 1000, []projShare{{model: 3000}, {model: 1000}}, []int{750, 250}},
		{"off", 0, []projShare{{context: 5}, {context: 5}}, []int{0, 0}},
	}
	for _, c := range cases {
		if got := fillShares(c.fill, c.proj); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
