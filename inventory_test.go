package inventory

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestReserve_ConcurrentOversell: 100 in stock, 200 goroutines each reserve 1.
// Without proper locking more than 100 reservations can succeed (oversell).
// With proper locking exactly 100 succeed and 100 fail.
func TestReserve_ConcurrentOversell(t *testing.T) {
	const stock, workers = 100, 200
	svc := NewSafeInventoryService(Product{ID: "p1", Name: "Widget", Stock: stock})

	var (
		wg        sync.WaitGroup
		start     = make(chan struct{})
		succeeded int64
		failed    int64
	)

	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			<-start // release all goroutines at once to maximise contention
			switch err := svc.Reserve("p1", 1); {
			case err == nil:
				atomic.AddInt64(&succeeded, 1)
			case errors.Is(err, ErrInsufficientStock):
				atomic.AddInt64(&failed, 1)
			default:
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()

	if succeeded != stock {
		t.Errorf("succeeded = %d, want %d", succeeded, stock)
	}
	if failed != workers-stock {
		t.Errorf("failed = %d, want %d", failed, workers-stock)
	}
	if got := svc.GetStock("p1"); got != 0 {
		t.Errorf("remaining stock = %d, want 0", got)
	}
}

// TestReserveMultiple_Atomicity: B cannot satisfy the request, so neither A nor B may change.
func TestReserveMultiple_Atomicity(t *testing.T) {
	svc := NewSafeInventoryService(
		Product{ID: "A", Stock: 10},
		Product{ID: "B", Stock: 5},
	)

	err := svc.ReserveMultiple([]ReserveItem{
		{ProductID: "A", Quantity: 8},
		{ProductID: "B", Quantity: 8},
	})
	if !errors.Is(err, ErrInsufficientStock) {
		t.Fatalf("err = %v, want ErrInsufficientStock", err)
	}
	if got := svc.GetStock("A"); got != 10 {
		t.Errorf("A stock = %d, want 10 (unchanged)", got)
	}
	if got := svc.GetStock("B"); got != 5 {
		t.Errorf("B stock = %d, want 5 (unchanged)", got)
	}
}

func TestReserveMultiple_Success(t *testing.T) {
	svc := NewSafeInventoryService(Product{ID: "A", Stock: 10}, Product{ID: "B", Stock: 5})

	if err := svc.ReserveMultiple([]ReserveItem{{"A", 8}, {"B", 5}}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if a, b := svc.GetStock("A"), svc.GetStock("B"); a != 2 || b != 0 {
		t.Errorf("stock A=%d B=%d, want A=2 B=0", a, b)
	}
}

// Same product listed twice must be checked against the combined quantity.
func TestReserveMultiple_DuplicateProducts(t *testing.T) {
	svc := NewSafeInventoryService(Product{ID: "A", Stock: 10})

	err := svc.ReserveMultiple([]ReserveItem{{"A", 6}, {"A", 6}})
	if !errors.Is(err, ErrInsufficientStock) {
		t.Fatalf("err = %v, want ErrInsufficientStock", err)
	}
	if got := svc.GetStock("A"); got != 10 {
		t.Errorf("A stock = %d, want 10", got)
	}
}

// An unknown product must fail the whole call (and must not panic).
func TestReserveMultiple_UnknownProductIsAllOrNothing(t *testing.T) {
	svc := NewSafeInventoryService(Product{ID: "A", Stock: 10})

	err := svc.ReserveMultiple([]ReserveItem{{"A", 1}, {"nope", 1}})
	if !errors.Is(err, ErrProductNotFound) {
		t.Fatalf("err = %v, want ErrProductNotFound", err)
	}
	if got := svc.GetStock("A"); got != 10 {
		t.Errorf("A stock = %d, want 10", got)
	}
}

func TestReserve_Errors(t *testing.T) {
	svc := NewSafeInventoryService(Product{ID: "A", Stock: 3})

	if err := svc.Reserve("missing", 1); !errors.Is(err, ErrProductNotFound) {
		t.Errorf("unknown product: err = %v", err)
	}
	if err := svc.Reserve("A", 4); !errors.Is(err, ErrInsufficientStock) {
		t.Errorf("too many: err = %v", err)
	}
	if err := svc.Reserve("A", 0); !errors.Is(err, ErrInvalidQuantity) {
		t.Errorf("zero qty: err = %v", err)
	}
	if err := svc.Reserve("A", -1); !errors.Is(err, ErrInvalidQuantity) {
		t.Errorf("negative qty: err = %v", err)
	}
	if got := svc.GetStock("A"); got != 3 {
		t.Errorf("stock = %d, want 3", got)
	}
	if got := svc.GetStock("missing"); got != 0 {
		t.Errorf("unknown stock = %d, want 0", got)
	}
}

// Readers run concurrently with writers; run with -race to verify there is no data race,
// and check that readers never observe an impossible value.
func TestGetStock_ConcurrentWithReserve(t *testing.T) {
	const stock = 1000
	svc := NewSafeInventoryService(Product{ID: "p", Stock: stock})

	var wg sync.WaitGroup
	start := make(chan struct{})

	for i := 0; i < stock; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_ = svc.Reserve("p", 1)
		}()
	}
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for j := 0; j < 200; j++ {
				if got := svc.GetStock("p"); got < 0 || got > stock {
					t.Errorf("observed impossible stock %d", got)
					return
				}
			}
		}()
	}
	close(start)
	wg.Wait()

	if got := svc.GetStock("p"); got != 0 {
		t.Errorf("final stock = %d, want 0", got)
	}
}

// Opposite item order in concurrent ReserveMultiple calls must not deadlock
// and must conserve stock: every unit is either reserved or still in stock.
func TestReserveMultiple_ConcurrentOppositeOrder(t *testing.T) {
	const initial, pairs = 500, 400
	svc := NewSafeInventoryService(Product{ID: "A", Stock: initial}, Product{ID: "B", Stock: initial})

	var (
		wg      sync.WaitGroup
		start   = make(chan struct{})
		success int64
	)
	for i := 0; i < pairs; i++ {
		items := []ReserveItem{{"A", 1}, {"B", 1}}
		if i%2 == 1 {
			items = []ReserveItem{{"B", 1}, {"A", 1}}
		}
		wg.Add(1)
		go func(items []ReserveItem) {
			defer wg.Done()
			<-start
			if err := svc.ReserveMultiple(items); err == nil {
				atomic.AddInt64(&success, 1)
			}
		}(items)
	}

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	close(start)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("deadlock: ReserveMultiple calls did not finish")
	}

	if success != pairs {
		t.Errorf("success = %d, want %d", success, pairs)
	}
	if a, b := svc.GetStock("A"), svc.GetStock("B"); a != initial-pairs || b != initial-pairs {
		t.Errorf("stock A=%d B=%d, want both %d", a, b, initial-pairs)
	}
}

// Concurrent multi-item reservations competing for scarce stock: A and B must
// always be decremented together, so they stay equal and never go negative.
func TestReserveMultiple_ConcurrentScarceStock(t *testing.T) {
	const stock, workers = 50, 200
	svc := NewSafeInventoryService(Product{ID: "A", Stock: stock}, Product{ID: "B", Stock: stock})

	var (
		wg      sync.WaitGroup
		start   = make(chan struct{})
		success int64
	)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if err := svc.ReserveMultiple([]ReserveItem{{"A", 1}, {"B", 1}}); err == nil {
				atomic.AddInt64(&success, 1)
			}
		}()
	}
	close(start)
	wg.Wait()

	if success != stock {
		t.Errorf("success = %d, want %d", success, stock)
	}
	if a, b := svc.GetStock("A"), svc.GetStock("B"); a != 0 || b != 0 {
		t.Errorf("stock A=%d B=%d, want 0/0", a, b)
	}
}
