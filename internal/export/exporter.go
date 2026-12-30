package export

import "github.com/AkileshD/Eco-BPF-real-/internal/energy"

// Exporter is a place where attributed intervals go: the memory behind the JSON API, the
// history on disk, Prometheus. The collector hands every interval to each of them once, in
// order, and waits, so an exporter must be quick. An error is shown to the user once and
// never stops the agent.
//
// res comes from energy.Compute with zero Options, so every function is in it.
type Exporter interface {
	Name() string
	Export(m Meta, res energy.Result) error
}

// Memory is the Exporter that the JSON API reads from.
type Memory struct{ *Ring[Interval] }

// Name implements Exporter.
func (Memory) Name() string { return "memory" }

// Export implements Exporter.
func (m Memory) Export(meta Meta, res energy.Result) error {
	if last, ok := m.Last(); ok && last.clockSet != meta.ClockSet {
		m.Change(func(iv *Interval) {
			by := meta.ClockSet - iv.clockSet
			iv.Start, iv.Time, iv.clockSet = iv.Start.Add(by), iv.Time.Add(by), meta.ClockSet
		})
	}
	m.Push(NewInterval(meta, res))
	return nil
}
