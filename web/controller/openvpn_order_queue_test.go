package controller

import (
	"context"
	"testing"
	"time"
)

func waitOpenVPNOrders(t *testing.T, id, n int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		openVPNOrderMu.Lock()
		q := openVPNOrderQueues[id]
		ok := q != nil && len(q.waiting) == n
		openVPNOrderMu.Unlock()
		if ok { return }
		time.Sleep(time.Millisecond)
	}
	t.Fatal("queue did not reach expected length")
}

func TestOpenVPNOrderFIFOAndCancellation(t *testing.T) {
	const id = 987654
	release, err := acquireOpenVPNOrder(context.Background(), id)
	if err != nil { t.Fatal(err) }
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	canceled := make(chan error, 1)
	go func() {
		r, e := acquireOpenVPNOrder(ctx, id)
		if r != nil { r() }
		canceled <- e
	}()
	waitOpenVPNOrders(t, id, 1)
	order := make(chan int, 2)
	for i := 1; i <= 2; i++ {
		go func(i int) {
			r, e := acquireOpenVPNOrder(context.Background(), id)
			if e != nil { order <- -1; return }
			order <- i
			r()
		}(i)
		waitOpenVPNOrders(t, id, i+1)
	}
	cancel()
	select {
	case e := <-canceled:
		if e == nil { t.Fatal("canceled request acquired the queue") }
	case <-time.After(2*time.Second):
		t.Fatal("cancellation stuck")
	}
	release()
	for i := 1; i <= 2; i++ {
		select {
		case got := <-order:
			if got != i { t.Fatalf("want FIFO %d, got %d", i, got) }
		case <-time.After(2*time.Second):
			t.Fatal("queue stuck")
		}
	}
}

// Independent inbounds must not wait on one another.
func TestOpenVPNOrderIndependentInbounds(t *testing.T) {
	r1, err := acquireOpenVPNOrder(context.Background(), 987655)
	if err != nil { t.Fatal(err) }
	defer r1()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	r2, err := acquireOpenVPNOrder(ctx, 987656)
	if err != nil { t.Fatal(err) }
	r2()
}
