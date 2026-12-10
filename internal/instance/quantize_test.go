package instance

import (
	"slices"
	"testing"
)

func TestQuantizeSplit(t *testing.T) {
	for _, c := range []struct{ in, want []int }{
		{[]int{1}, []int{1}},
		{[]int{100, 100}, []int{16, 16}},
		{[]int{13500, 13500, 6800}, []int{13, 13, 6}},
		{[]int{13501, 13499, 6800}, []int{13, 13, 6}},
		{[]int{1, 100000}, []int{1, 31}},
	} {
		got := QuantizeSplit(slices.Clone(c.in))
		if !slices.Equal(got, c.want) {
			t.Errorf("QuantizeSplit(%v) = %v, want %v", c.in, got, c.want)
		}
		s := 0
		for _, v := range got {
			s += v
		}
		if len(c.in) > 1 && s != SplitSteps {
			t.Errorf("QuantizeSplit(%v) sums to %d", c.in, s)
		}
	}
}
