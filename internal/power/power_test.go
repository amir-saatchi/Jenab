package power

import "testing"

func TestEvent(t *testing.T) {
	for code, want := range map[uintptr]Event{4: Suspend, 7: Resume, 18: Resume} {
		if e, ok := event(code); !ok || e != want {
			t.Errorf("code %d: %v %v", code, e, ok)
		}
	}
	for _, code := range []uintptr{10, 0x8013, 0} {
		if _, ok := event(code); ok {
			t.Errorf("code %d is an event", code)
		}
	}
	if Suspend.String() != "suspend" || Resume.String() != "resume" {
		t.Error(Suspend, Resume)
	}
}

// Watch registers and unregisters on this machine without changing any
// power setting; no event is needed.
func TestWatchRegisters(t *testing.T) {
	stop, err := Watch(func(Event) {})
	if err != nil {
		t.Skip(err) // not Windows
	}
	if _, err := Watch(func(Event) {}); err == nil {
		t.Error("a second Watch worked")
	}
	stop()
	stop()
	stop2, err := Watch(func(Event) {})
	if err != nil {
		t.Fatal(err)
	}
	stop2()
}
