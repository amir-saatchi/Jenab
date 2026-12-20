// Package power tells when the computer goes to sleep and wakes up (SPEC
// 6.2, SPIKE-004). On Windows it uses PowerRegisterSuspendResumeNotification,
// whose events arrive on Modern Standby too; elsewhere Watch reports
// errors.ErrUnsupported and the scheduler relies on its minute check.
package power

// Event is a change of the computer's power state.
type Event int

const (
	Suspend Event = iota + 1 // the computer is going to sleep
	Resume                   // the computer woke up
)

func (e Event) String() string {
	switch e {
	case Suspend:
		return "suspend"
	case Resume:
		return "resume"
	}
	return "unknown"
}

// The PBT_* codes of WM_POWERBROADCAST that the callback gets.
const (
	pbtAPMSuspend         = 4
	pbtAPMResumeSuspend   = 7
	pbtAPMResumeAutomatic = 18
)

// event maps a PBT_* code to an Event; ok is false for the others. Both
// resume codes are a Resume: the automatic one comes on every wake, the
// other only when a user is there.
func event(code uintptr) (Event, bool) {
	switch code {
	case pbtAPMSuspend:
		return Suspend, true
	case pbtAPMResumeAutomatic, pbtAPMResumeSuspend:
		return Resume, true
	}
	return 0, false
}
