package events

import "time"

// Segments makes the history write a segment every n events or every, whichever comes first, until the test ends.
func Segments(n int, every time.Duration) (undo func()) {
	n0, every0 := segmentEvents, segmentEvery
	segmentEvents, segmentEvery = n, every
	return func() { segmentEvents, segmentEvery = n0, every0 }
}
