package api

import (
	"testing"
	"time"
)

func TestSlowViewerDoesNotHoldUpTheOthers(t *testing.T) {
	l := NewLive()
	slow, quick := l.join(), l.join()
	done := make(chan int)
	go func() {
		n := 0
		for range quick {
			if n++; n == 1000 {
				break
			}
		}
		done <- n
	}()
	for i := range 1000 {
		l.Publish("service", i)
		time.Sleep(10 * time.Microsecond)
	}
	if n := <-done; n != 1000 {
		t.Errorf("the quick viewer got %d of 1000", n)
	}
	n := 0
	for range slow { // ends, as the channel was closed
		n++
	}
	if n != cap(slow) {
		t.Errorf("the slow viewer got %d", n)
	}
	l.leave(slow) // twice must not panic
	l.leave(quick)
	l.Publish("service", 1)
}
