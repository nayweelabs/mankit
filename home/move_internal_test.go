package home

import (
	"testing"
	"time"
)

// Another ask for an app's folders while its move runs waits for the move, so it never reads a folder half moved.
func TestASecondAskWaitsForTheMove(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	started, release := make(chan struct{}), make(chan struct{})
	was := mover
	t.Cleanup(func() { mover = was })
	MoveWith(func(id string) {
		close(started)
		<-release
	})
	go func() { _, _ = Product("waiting-app") }()
	<-started
	done := make(chan struct{})
	go func() {
		_, _ = ProductData("waiting-app")
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("the second ask did not wait for the move")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the second ask never went on")
	}
}
