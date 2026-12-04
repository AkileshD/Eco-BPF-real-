package sampler

// Mock is a Sampler that returns the same batch on every Read. It runs on any OS, so
// `ecobpf energy -mock-watts` works on the Mac. The weights are made up: they are
// test data, not samples of anything.
type Mock struct {
	batch Batch
	event Event
	cpus  []int
}

// NewMock returns a Mock that reports event (never EventAuto) on cpus.
func NewMock(batch Batch, event Event, cpus []int) *Mock {
	if event == EventAuto {
		event = EventCycles
	}
	return &Mock{batch: batch, event: event, cpus: cpus}
}

// Read returns a copy of the batch (callers may change their copy).
func (m *Mock) Read() (Batch, error) {
	b := m.batch
	b.Records = append([]Record(nil), m.batch.Records...)
	b.CPUs = append([]CPUStats(nil), m.batch.CPUs...)
	return b, nil
}

// Event returns the event given to NewMock.
func (m *Mock) Event() Event { return m.event }

// CPUs returns the CPUs given to NewMock.
func (m *Mock) CPUs() []int { return m.cpus }

// Close does nothing.
func (m *Mock) Close() error { return nil }
