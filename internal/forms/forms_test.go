package forms

import "testing"

// A reader of a private naywee form takes the released form it replaces, and nothing else; Next and Released step between the two.
func TestEachPrivateFormReadsItsReleasedForm(t *testing.T) {
	for released, form := range map[string]string{
		"elderlygate/mankit/server/v1": Server,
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
	if Reads(Server, ReleasedStore) {
		t.Error("a server record reader took a store file")
	}
}

// The shared signal files keep their released forms, and take the naywee form an unreleased build wrote.
func TestSharedFilesKeepTheirReleasedForms(t *testing.T) {
	if Queue != "elderlygate/mankit/queue/v1" || Mark != "elderlygate/mankit/store/v1" {
		t.Fatalf("shared forms %s and %s, want the released ones", Queue, Mark)
	}
	if !Reads(Queue, "naywee/mankit/queue/v2") || !Reads(Mark, "naywee/mankit/store/v2") || Next(Queue) != Queue {
		t.Error("a shared file of an unreleased build is not read, or a shared form steps on")
	}
}
