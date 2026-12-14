# Race Condition Review

The buggy `InventoryService` has no synchronization at all, except `SafeReserve`, whose mutex
protects nothing. Below are the four race conditions, in the order they appear in the code.

## Race Condition 1: `GetStock` vs. `Reserve` (unsynchronized reads and writes of `Product.Stock`)
- Code:
  ```go
  func (s *InventoryService) GetStock(productID string) int {
      product := s.products[productID]
      ...
      return product.Stock          // read, no lock
  }
  // concurrently, in Reserve:
  product.Stock -= quantity         // write, no lock
  ```
- What happens: a goroutine reads `Stock` while another writes it, with no happens-before relation
  between the two. This is a data race, which is undefined behaviour in the Go memory model.
  The reader can see a stale value, and `product.Stock -= quantity` is itself a
  read-modify-write, not a single atomic operation. If the service ever adds or removes products
  at runtime, the unlocked map access can also crash the whole process with
  `fatal error: concurrent map read and map write`.
- Production scenario: goroutine G1 serves `GET /products/42/stock` and calls `GetStock("42")`
  while goroutine G2 handles a checkout and runs `Reserve("42", 3)`. G1 may show "5 left" after
  G2 already took them, so the page advertises stock that no longer exists.
- Fix approach: guard the map and every `Product` with one `sync.RWMutex`.
  `GetStock` takes `RLock` (readers do not block each other), writers take `Lock`.

## Race Condition 2: `Reserve` (check-then-act / TOCTOU)
- Code:
  ```go
  if product.Stock < quantity {   // check
      return ErrInsufficientStock
  }
  product.Stock -= quantity       // act
  ```
- What happens: the check and the update are two separate steps. Between them another goroutine can
  run the same check against the same, not yet decremented stock. Both pass, both subtract, and
  stock is oversold (it can go negative). The subtraction itself can also lose updates, because
  `-=` compiles to load, subtract, store.
- Production scenario: a flash sale with `Stock = 1`. G1 and G2 both call `Reserve("sku", 1)` at the
  same moment. Both read `Stock == 1`, both pass the check, G1 stores 0, G2 stores 0 (or -1).
  Two customers are told "reserved" for one item.
- Fix approach: take the write lock once and do check and update in the same critical section
  (`s.mu.Lock(); defer s.mu.Unlock()`), so no goroutine can run between them.

## Race Condition 3: `ReserveMultiple` (check-all then reserve-all is not atomic)
- Code:
  ```go
  for _, item := range items {                  // phase 1: check
      product := s.products[item.ProductID]
      if product.Stock < item.Quantity { return ErrInsufficientStock }
  }
  for _, item := range items {                  // phase 2: reserve
      s.products[item.ProductID].Stock -= item.Quantity
  }
  ```
- What happens: the same TOCTOU as in #2, but stretched over two loops. Stock can change after
  phase 1 has approved the order and before phase 2 applies it, so phase 2 can drive stock
  negative. There is no all-or-nothing guarantee under concurrency. (Related bug, same function:
  an unknown `ProductID` gives a nil `product` and a nil-pointer panic. A product listed twice in
  `items` is checked twice against the same stock, but subtracted twice.)
- Production scenario: A has stock 5. G1 calls `ReserveMultiple([{A,5},{B,1}])` and passes phase 1.
  Before it reaches phase 2, G2 runs `Reserve("A", 5)` and succeeds. G1 then subtracts 5 from A,
  and A ends at -5 while G1 reports success.
- Fix approach: hold one write lock for the whole call. Validate every item first (merging
  duplicate IDs and rejecting unknown products), then apply all changes. Because the state cannot
  change in between, phase 2 cannot fail and nothing needs rolling back.

## Race Condition 4: `SafeReserve` (the mutex is a local variable)
- Code:
  ```go
  func (s *InventoryService) SafeReserve(productID string, quantity int) error {
      var mu sync.Mutex   // new mutex on every call
      mu.Lock()
      defer mu.Unlock()
      ...
  }
  ```
- What happens: every call creates its own brand new, unlocked mutex, so `Lock()` always
  succeeds immediately and no two goroutines ever contend for the same lock. The critical section
  excludes nobody, so this is exactly as racy as `Reserve`, while looking safe. (It also
  dereferences a nil `product` for an unknown ID.)
- Production scenario: 200 goroutines call `SafeReserve("sku", 1)` on stock 100. Each one locks
  its own private mutex, all run the check and the decrement in parallel, and the result is the
  same oversell and lost updates as in #2. A code reviewer sees `Lock()/defer Unlock()` and
  assumes it is fine.
- Fix approach: the lock must live in shared state, as a field of the service
  (`mu sync.RWMutex` in `SafeInventoryService`), so every goroutine locks the same mutex.

## Note on reproducing these
The oversell in #2 to #4 is probabilistic: on a small critical section the scheduler often
happens to serialize the goroutines, so a test may pass many times before it fails. The race
detector (`go test -race`) is what reliably reports races #1, #2 and #4, because it detects the
unsynchronized accesses themselves and does not need the bad interleaving to cause visible damage.
