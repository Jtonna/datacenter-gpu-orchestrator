// Package obsrec writes Potluck's observability records to the log store
// (observability plan, slices S1 to S3): every history event (source event),
// every finished request (source request) and one stats sample per machine
// every 10 s (source stats). Each record is one JSON line whose fields
// Potluck builds itself, with the trace ids of section e (request_id,
// instance_key, session_id, launch_id) as plain fields.
//
// Push only: the workers keep pushing their heartbeats and log lines to
// Potluck; these records are made from what Potluck already holds in memory
// and are written by Potluck, the trusted side, to the store it already has.
// No worker talks to the store and no machine is asked for anything.
//
// Never blocking: Add encodes a record and puts it in a bounded queue in
// RAM (the oldest records are dropped first, and counted); one background
// sender posts batches. A slow or absent store never slows the caller.
package obsrec

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/logschema"
	"github.com/Jtonna/datacenter-gpu-orchestrator/internal/supervise"
)

// Sources of the records (the store's source field).
const (
	SourceEvent   = logschema.SourceEvent
	SourceRequest = logschema.SourceRequest
	SourceStats   = logschema.SourceStats
)

// Defaults.
const (
	DefaultMaxBytes = 4 << 20 // the queue
	maxBatchBytes   = 1 << 20 // one post
	sendEvery       = time.Second
	firstPause      = 5 * time.Second
	maxPause        = 60 * time.Second
)

// Options configure a Writer.
type Options struct {
	// URL is the store's intake address for records, "" while central
	// logging is off (logrelay.Relay.RecordURL). It must not block.
	URL func() string
	// HTTP is the client of the sender; a 10 s timeout when nil.
	HTTP *http.Client
	// MaxBytes bounds the queue; DefaultMaxBytes when 0.
	MaxBytes int
	Logger   *slog.Logger
	Now      func() time.Time
	// SendEvery replaces the sender's tick (tests).
	SendEvery time.Duration
}

// Figures are the writer's counts.
type Figures struct {
	Queued    int    `json:"queued"`
	Sent      uint64 `json:"sent"`
	Dropped   uint64 `json:"dropped"`
	Failed    uint64 `json:"failed_posts"`
	LastError string `json:"last_error,omitempty"`
}

// Writer queues records and sends them. Create it with New.
type Writer struct {
	o   Options
	log *slog.Logger

	mu      sync.Mutex
	q       [][]byte
	bytes   int
	sent    uint64
	dropped uint64
	failed  uint64
	lastErr string
	warned  time.Time
}

// New builds a writer; Run starts its sender.
func New(o Options) *Writer {
	if o.HTTP == nil {
		o.HTTP = &http.Client{Timeout: 10 * time.Second}
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = DefaultMaxBytes
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.SendEvery <= 0 {
		o.SendEvery = sendEvery
	}
	if o.URL == nil {
		o.URL = func() string { return "" }
	}
	log := o.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Writer{o: o, log: log}
}

// On reports whether records are written now (central logging is on).
func (w *Writer) On() bool { return w != nil && w.o.URL() != "" }

// Add queues one record. rec must hold "source"; "_time" is set to now
// when absent and "_msg" to the source when absent. A nil writer, or one
// whose store is off, drops it without work. Never blocks.
func (w *Writer) Add(rec map[string]any) {
	if !w.On() {
		return
	}
	if _, ok := rec["_time"]; !ok {
		rec["_time"] = w.o.Now().UTC().Format(time.RFC3339Nano)
	}
	if m, ok := rec["_msg"].(string); !ok || m == "" {
		rec["_msg"] = fmt.Sprint(rec["source"])
	}
	b, err := json.Marshal(rec)
	if err != nil {
		w.count(func() { w.dropped++ })
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.q = append(w.q, b)
	w.bytes += len(b) + 1
	for w.bytes > w.o.MaxBytes && len(w.q) > 1 {
		w.bytes -= len(w.q[0]) + 1
		w.q[0] = nil
		w.q = w.q[1:]
		w.dropped++
	}
}

// Figures returns the counts.
func (w *Writer) Figures() Figures {
	if w == nil {
		return Figures{}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return Figures{Queued: len(w.q), Sent: w.sent, Dropped: w.dropped, Failed: w.failed, LastError: w.lastErr}
}

// take removes up to maxBatchBytes of records from the head of the queue.
func (w *Writer) take() [][]byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, size := 0, 0
	for n < len(w.q) && (n == 0 || size+len(w.q[n])+1 <= maxBatchBytes) {
		size += len(w.q[n]) + 1
		n++
	}
	if n == 0 {
		return nil
	}
	out := append([][]byte(nil), w.q[:n]...)
	clear(w.q[:n])
	w.q = w.q[n:]
	w.bytes -= size
	return out
}

// putBack returns a batch that could not be sent to the head of the
// queue, as far as the bound allows (the oldest go first).
func (w *Writer) putBack(b [][]byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	size := 0
	for _, r := range b {
		size += len(r) + 1
	}
	w.q = append(b, w.q...)
	w.bytes += size
	for w.bytes > w.o.MaxBytes && len(w.q) > 1 {
		w.bytes -= len(w.q[0]) + 1
		w.q[0] = nil
		w.q = w.q[1:]
		w.dropped++
	}
}

// post sends one batch; nil on a 2xx answer.
func (w *Writer) post(ctx context.Context, url string, batch [][]byte) error {
	var body bytes.Buffer
	for _, r := range batch {
		body.Write(r)
		body.WriteByte('\n')
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, &body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/stream+json")
	resp, err := w.o.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("store answered %d: %s", resp.StatusCode, bytes.TrimSpace(msg))
	}
	return nil
}

// sendOnce drains the queue in batches; false after a failed post.
func (w *Writer) sendOnce(ctx context.Context) bool {
	for {
		url := w.o.URL()
		if url == "" {
			w.count(func() { // logging was turned off: what is queued is dropped
				w.dropped += uint64(len(w.q))
				w.q, w.bytes = nil, 0
			})
			return true
		}
		batch := w.take()
		if len(batch) == 0 {
			return true
		}
		if err := w.post(ctx, url, batch); err != nil {
			if ctx.Err() != nil {
				return true
			}
			w.putBack(batch)
			var warn bool
			w.count(func() {
				w.failed++
				w.lastErr = err.Error()
				if warn = w.o.Now().Sub(w.warned) > time.Minute; warn {
					w.warned = w.o.Now()
				}
			})
			if warn {
				// The log store is a service of its own that may be away:
				// DEBUG only; /api/status shows the figures.
				w.log.Debug("observability records: the log store did not take a batch; they stay queued", "err", err)
			}
			return false
		}
		w.count(func() {
			w.sent += uint64(len(batch))
			w.lastErr = ""
		})
	}
}

// count runs f under the writer's lock (memory work only).
func (w *Writer) count(f func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	f()
}

// Run sends until ctx ends. A failed post pauses the sender (5 s, doubling
// to 60 s); records keep queueing meanwhile, within the bound.
func (w *Writer) Run(ctx context.Context) {
	supervise.Go(ctx, supervise.Spec{Name: "obsrec.send", Policy: supervise.Restart}, func(ctx context.Context) {
		pause := time.Duration(0)
		t := time.NewTicker(w.o.SendEvery)
		defer t.Stop()
		var told uint64 // drops already logged
		lastTold := time.Now()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if time.Since(lastTold) >= time.Minute {
				lastTold = time.Now()
				if f := w.Figures(); f.Dropped > told {
					w.log.Debug("observability records dropped", "dropped", f.Dropped-told, "dropped_total", f.Dropped, "queued", f.Queued, "last_error", f.LastError)
					told = f.Dropped
				}
			}
			if pause > 0 {
				select {
				case <-ctx.Done():
					return
				case <-time.After(pause):
				}
			}
			if w.sendOnce(ctx) {
				pause = 0
			} else if pause == 0 {
				pause = firstPause
			} else {
				pause = min(pause*2, maxPause)
			}
		}
	})
}
