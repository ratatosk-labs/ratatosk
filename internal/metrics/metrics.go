// Package metrics exposes gauges in the Prometheus text format.
package metrics

import (
	"fmt"
	"math"
	"net/http"
	"sort"
	"sync"
	"sync/atomic"
)

type Gauge struct {
	name, help, kind string
	bits             atomic.Uint64
}

func (g *Gauge) Set(v float64) { g.bits.Store(math.Float64bits(v)) }
func (g *Gauge) Get() float64  { return math.Float64frombits(g.bits.Load()) }

// Add increments the value.
func (g *Gauge) Add(v float64) {
	for {
		old := g.bits.Load()
		if g.bits.CompareAndSwap(old, math.Float64bits(math.Float64frombits(old)+v)) {
			return
		}
	}
}

var (
	mu     sync.Mutex
	gauges = map[string]*Gauge{}
)

// NewGauge registers a gauge. Registering a name twice returns the first.
func NewGauge(name, help string) *Gauge { return register(name, help, "gauge") }

// NewCounter registers a counter (only ever Added to).
func NewCounter(name, help string) *Gauge { return register(name, help, "counter") }

func register(name, help, kind string) *Gauge {
	mu.Lock()
	defer mu.Unlock()
	if g, ok := gauges[name]; ok {
		return g
	}
	g := &Gauge{name: name, help: help, kind: kind}
	gauges[name] = g
	return g
}

func Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		names := make([]string, 0, len(gauges))
		for n := range gauges {
			names = append(names, n)
		}
		mu.Unlock()
		sort.Strings(names)
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		for _, n := range names {
			mu.Lock()
			g := gauges[n]
			mu.Unlock()
			fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n%s %g\n", n, g.help, n, g.kind, n, g.Get())
		}
	})
}
