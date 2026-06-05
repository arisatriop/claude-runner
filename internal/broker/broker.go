// Package broker is the in-memory pub/sub fan-out for live log streams. It holds
// no history and no persistence — a subscriber is seeded with whatever replay
// events the caller supplies (read from the store), then receives live events
// published while it is connected. Backpressure is explicit: a slow consumer's
// overflow is counted and surfaced as a marker rather than silently dropped.
package broker

import (
	"fmt"
	"sync"

	"github.com/arisatriop/claude-runner/internal/model"
)

// Subscriber is the channel a live log consumer reads from.
type Subscriber chan model.LogEvent

// subscriber tracks one live consumer. dropped counts events skipped because the
// consumer's buffer was full; the count is surfaced as an explicit marker once
// the consumer catches up (see Publish), so slow readers are never silently
// lied to about completeness.
type subscriber struct {
	ch      Subscriber
	dropped int
}

type Broker struct {
	mu   sync.Mutex
	subs map[string][]*subscriber
}

func New() *Broker {
	return &Broker{subs: make(map[string][]*subscriber)}
}

// Subscribe registers a consumer for id and returns its channel, pre-loaded with
// the supplied replay events (typically the persisted history). The channel is
// buffered to hold the replay plus headroom for live events.
func (b *Broker) Subscribe(id string, replay []model.LogEvent) Subscriber {
	b.mu.Lock()
	defer b.mu.Unlock()
	ch := make(Subscriber, len(replay)+64)
	for _, ev := range replay {
		ch <- ev
	}
	b.subs[id] = append(b.subs[id], &subscriber{ch: ch})
	return ch
}

func (b *Broker) Unsubscribe(id string, ch Subscriber) {
	b.mu.Lock()
	defer b.mu.Unlock()
	subs := b.subs[id]
	for i, sub := range subs {
		if sub.ch == ch {
			b.subs[id] = append(subs[:i], subs[i+1:]...)
			break
		}
	}
	if len(b.subs[id]) == 0 {
		delete(b.subs, id)
	}
	close(ch)
}

// Publish broadcasts ev to every live subscriber of id. A subscriber whose
// buffer is full has the event counted as dropped rather than blocking the whole
// broker; once that consumer catches up, the next Publish first delivers an
// explicit "N dropped" marker so it knows its log view had a gap.
func (b *Broker) Publish(id string, ev model.LogEvent) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, sub := range b.subs[id] {
		if sub.dropped > 0 {
			marker := model.LogEvent{Type: "log", Payload: fmt.Sprintf("[runner] %d log line(s) dropped (slow consumer)", sub.dropped)}
			select {
			case sub.ch <- marker:
				sub.dropped = 0
			default:
				// Still full; keep counting and try again next time.
			}
		}
		select {
		case sub.ch <- ev:
		default:
			sub.dropped++
		}
	}
}
