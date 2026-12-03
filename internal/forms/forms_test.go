package forms

import "testing"

// A reader of a naywee form takes the released form it replaces, and nothing else; Next and Released step between the two.
func TestEachFormReadsItsReleasedForm(t *testing.T) {
	for released, form := range map[string]string{
		"elderlygate/mankit/server/v1": Server,
		"elderlygate/mankit/queue/v1":  Queue,
		"elderlygate/mankit/store/v1":  Store,
		"elderlygate/mankit/trial/v1":  Trial,
	} {
		if !Reads(form, form) || !Reads(form, released) || Reads(form, "naywee/mankit/other/v1") {
			t.Errorf("%s reads the wrong forms", form)
		}
		if Next(released) != form || Released(form) != released || Next(form) != form || Released(released) != released {
			t.Errorf("%s and %s do not step to each other", released, form)
		}
	}
	if Reads(Server, ReleasedQueue) {
		t.Error("a server record reader took a queue file")
	}
}
