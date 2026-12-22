package api

import (
	"net/http"

	"github.com/Jtonna/mixed-hardware-ai-datacenter/internal/bench"
)

// compareRuns is GET /api/bench/compare?a=<run>&b=<run>: compares two runs
// side by side using bench.CompareRuns.
func (s *Server) compareRuns(w http.ResponseWriter, r *http.Request) {
	a := r.URL.Query().Get("a")
	b := r.URL.Query().Get("b")
	if a == "" || b == "" {
		badParam(w, "a and b must name two runs")
		return
	}
	if a == b {
		badParam(w, "a and b must name two different runs")
		return
	}

	idA, err := s.opts.BenchStore.ResolveRunRef(a)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	idB, err := s.opts.BenchStore.ResolveRunRef(b)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	if idA == idB {
		badParam(w, "a and b must name two different runs")
		return
	}

	runA, err := s.opts.BenchStore.GetRunOpt(idA, false)
	if err != nil {
		s.storeErr(w, err)
		return
	}
	runB, err := s.opts.BenchStore.GetRunOpt(idB, false)
	if err != nil {
		s.storeErr(w, err)
		return
	}

	measA, err := s.opts.BenchStore.RunMeasurements(idA, bench.MeasureQuery{})
	if err != nil {
		s.storeErr(w, err)
		return
	}
	measB, err := s.opts.BenchStore.RunMeasurements(idB, bench.MeasureQuery{})
	if err != nil {
		s.storeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, bench.CompareRuns(runA, runB, measA, measB))
}
