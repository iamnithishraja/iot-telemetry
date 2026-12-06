package hub

import (
	"strconv"
	"testing"

	"iot-telemetry/backend/internal/metrics"
)

func TestResumeFromLastEventID(t *testing.T) {
	h := New(100, metrics.New())
	for i := 0; i < 5; i++ {
		h.Publish("telemetry", "t:a", i)
	}
	lastSeen := h.Boot() + "-2"
	c, backlog, reset := h.Subscribe(lastSeen)
	defer h.Unsubscribe(c)
	if reset {
		t.Fatal("should be resumable")
	}
	if len(backlog) != 3 || backlog[0].Seq != 3 || backlog[2].Seq != 5 {
		t.Fatalf("backlog = %+v", backlog)
	}
}

func TestResetWhenBootDiffers(t *testing.T) {
	h := New(10, metrics.New())
	h.Publish("telemetry", "", 1)
	_, backlog, reset := h.Subscribe("otherboot-1")
	if !reset || backlog != nil {
		t.Fatal("an id from another process must force a reset")
	}
}

func TestResetWhenGapFellOutOfRing(t *testing.T) {
	h := New(3, metrics.New())
	for i := 0; i < 10; i++ {
		h.Publish("telemetry", "", i)
	}
	_, _, reset := h.Subscribe(h.Boot() + "-2")
	if !reset {
		t.Fatal("events 3..7 are gone, client must reset")
	}
	_, backlog, reset := h.Subscribe(h.Boot() + "-7")
	if reset || len(backlog) != 3 {
		t.Fatalf("id 7 is the edge of the ring and should resume, got reset=%v backlog=%d", reset, len(backlog))
	}
}

func TestSlowClientDoesNotBlockPublish(t *testing.T) {
	h := New(10, metrics.New())
	h.maxQueue = 4
	c, _, _ := h.Subscribe("")
	// Never drain c. Publishing many events for 2 devices coalesces to the newest per device.
	for i := 0; i < 100; i++ {
		h.Publish("telemetry", "t:dev"+strconv.Itoa(i%2), i)
	}
	select {
	case <-c.Done():
		t.Fatal("client with coalescible events should not be dropped")
	default:
	}
	if q := c.Drain(); len(q) > 4 {
		t.Fatalf("queue grew to %d", len(q))
	}
	// Events without a key cannot be coalesced: the client is dropped instead.
	for i := 0; i < 10; i++ {
		h.Publish("alert", "", i)
	}
	select {
	case <-c.Done():
	default:
		t.Fatal("hopelessly slow client should be dropped")
	}
}

func TestCloseEndsClients(t *testing.T) {
	h := New(10, metrics.New())
	c, _, _ := h.Subscribe("")
	h.Close()
	select {
	case <-c.Done():
	default:
		t.Fatal("Close must end client streams")
	}
	h.Publish("telemetry", "", 1) // must not panic after close
}
