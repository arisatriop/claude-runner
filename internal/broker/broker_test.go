package broker

import (
	"fmt"
	"strings"
	"testing"

	"github.com/arisatriop/claude-runner/internal/model"
)

// drain reads all buffered events currently in the channel without blocking.
func drain(ch Subscriber) []model.LogEvent {
	var out []model.LogEvent
	for {
		select {
		case e := <-ch:
			out = append(out, e)
		default:
			return out
		}
	}
}

func TestBroker_ReplayThenLive(t *testing.T) {
	b := New()
	replay := []model.LogEvent{{Type: "log", Payload: "past-1"}, {Type: "log", Payload: "past-2"}}
	ch := b.Subscribe("id", replay)

	b.Publish("id", model.LogEvent{Type: "log", Payload: "live"})

	got := drain(ch)
	if len(got) != 3 || got[0].Payload != "past-1" || got[2].Payload != "live" {
		t.Errorf("want replay then live, got %+v", got)
	}
}

func TestBroker_UnsubscribeStopsDelivery(t *testing.T) {
	b := New()
	ch := b.Subscribe("id", nil)
	b.Unsubscribe("id", ch)

	// Publishing after unsubscribe must not panic (closed channel) and the id
	// should be cleaned up.
	b.Publish("id", model.LogEvent{Type: "log", Payload: "after"})
	if _, ok := <-ch; ok {
		t.Error("expected channel to be closed after Unsubscribe")
	}
}

// TestBroker_DropMarkerOnSlowConsumer verifies C6: a slow consumer's overflow is
// surfaced as an explicit marker once it catches up, never silently swallowed.
func TestBroker_DropMarkerOnSlowConsumer(t *testing.T) {
	b := New()
	ch := b.Subscribe("id", nil) // buffer 64

	for i := 0; i < 100; i++ { // overflow without reading
		b.Publish("id", model.LogEvent{Type: "log", Payload: fmt.Sprintf("e%d", i)})
	}
	drain(ch) // catch up

	b.Publish("id", model.LogEvent{Type: "log", Payload: "final"})

	var sawMarker bool
	for _, e := range drain(ch) {
		if strings.Contains(e.Payload, "dropped") {
			sawMarker = true
		}
	}
	if !sawMarker {
		t.Error("expected an explicit drop marker after the consumer overflowed")
	}
}
