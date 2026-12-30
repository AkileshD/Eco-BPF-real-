package attrib

import "time"

// Step says when in its web request a sample was taken (`serve -xray`), as a small number: 1 is
// the first 0.1 ms, 2 goes up to 0.2 ms, 3 up to 0.4 ms, and so on, always twice as far. The two
// flags can be added to it. 0 is not known. It must match step_of in sampler.bpf.c.
type Step uint32

const (
	// StepAnswered: the time counts from when the answer was out. Without it, it counts from
	// when the request began, and the answer was not out yet.
	StepAnswered Step = 0x100
	// StepBeside: another goroutine of the server did the work, and nobody knows for which
	// request. The sample's tag is the last one that began or was answered before it.
	StepBeside Step = 0x200
)

// Number is the step without its flags.
func (s Step) Number() int { return int(s &^ (StepAnswered | StepBeside)) }

// Answered says whether the answer was out.
func (s Step) Answered() bool { return s&StepAnswered != 0 }

// Beside says whether another goroutine did the work.
func (s Step) Beside() bool { return s&StepBeside != 0 }

// StepTime is the time that the step with this number covers.
func StepTime(number int) (from, to time.Duration) {
	const first = 100 * time.Microsecond
	if number <= 1 {
		return 0, first
	}
	return first << (number - 2), first << (number - 1)
}
