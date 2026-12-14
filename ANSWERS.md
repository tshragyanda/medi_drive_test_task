# Answers

## Q1: Why is the mutex in `SafeReserve` completely useless?

```go
func (s *InventoryService) SafeReserve(...) error {
    var mu sync.Mutex  // <-- HERE
    mu.Lock()
    // ...
}
```

A mutex only provides mutual exclusion between goroutines that lock **the same mutex instance**.
Here `mu` is a local variable, so every call to `SafeReserve` creates its own new, unlocked
`sync.Mutex` on its own stack frame (or heap, if it escapes). Goroutine 1 locks its mutex,
goroutine 2 locks a different mutex, and neither ever waits for the other, because `Lock()` on a
fresh mutex always succeeds immediately.

Meanwhile the data that needs protecting, `s.products` and the `Product.Stock` fields, is shared
between all goroutines and is not guarded by anything. So the check and the decrement still run
in parallel, exactly as in the unlocked `Reserve`, and you get the same oversell and lost updates.

The lock is not useless because of a locking mistake inside the function. It is useless because
of its **scope**: the mutex must have the same lifetime and visibility as the data it guards. The
fix is to make it a field of the service struct (`s.mu`), so all goroutines share it.

## Q2: Two goroutines call `ReserveMultiple` in opposite order with per-product locks. What can happen, and how do you prevent it?

- Goroutine 1: reserve A, then B. Goroutine 2: reserve B, then A.

**What can happen: deadlock.** G1 locks A and G2 locks B. Then G1 waits for B (held by G2) and
G2 waits for A (held by G1). Each holds a lock the other needs and neither can proceed, so both
block forever. This is the classic lock-ordering deadlock (circular wait).

**How to prevent it:**
1. **Consistent lock ordering (the standard fix).** Sort the items by product ID and lock in that
   order, always. If both goroutines lock A before B, a cycle cannot form. Also merge duplicate
   IDs first, so the same non-reentrant lock is never taken twice by the same goroutine, which
   would deadlock a goroutine against itself.
2. **A single lock for the whole service** (what my implementation does). With one `RWMutex`
   there is only ever one lock to take, so lock-ordering deadlocks are impossible. The cost is
   that writes to unrelated products serialize.
3. For very large inventories where one lock is a bottleneck: per-product locks with ordered
   acquisition (option 1), or sharded locks keyed by product ID, again acquired in a fixed order.
4. Optionally add `TryLock` with back-off and retry, or a timeout, as a safety net. This detects
   trouble but is not a substitute for ordering.

I chose option 2: it keeps the all-or-nothing logic simple and obviously correct, and the
critical sections are tiny (map lookups and integer arithmetic).

## Q3: Why is this "fix" worse than having no locks at all?

```go
s.mu.Lock()
product := s.products[productID]
s.mu.Unlock()  // Release early

if product.Stock < quantity {     // unprotected read
    return ErrInsufficientStock
}

s.mu.Lock()
product.Stock -= quantity         // later, separate critical section
s.mu.Unlock()
```

**The specific bug: a check-then-act gap (TOCTOU) with an unprotected read.** The check and the
update are in two different critical sections, with an unlocked window in between.

- Two goroutines can both read `Stock == 1` in the unlocked window, both pass the check, and then
  take the lock one after the other and both subtract. Stock goes to -1 and two customers
  "bought" one item. That is the same oversell as having no locks.
- The `product.Stock` read in the check happens **without** the lock while other goroutines write
  it under the lock, so it is still a data race.
- The pointer `product` escapes the lock: the map lookup was protected, but the object it
  returns is used after unlocking.

**Why it is arguably worse than no locks:**
- It has the **same bugs but looks correct.** `Lock/Unlock` calls give reviewers a false sense of
  security, so the bug survives code review and lives until a real traffic spike.
- It adds locking overhead and contention for no correctness benefit.
- The variant where the check is done under `RLock`, the lock is released, and the update is
  done under `Lock` would pass `-race` with zero warnings (every access is locked) and still
  oversell. That is a *logical* race the race detector cannot see.

To be precise: in terms of the resulting oversell it is not more broken than no locks. It is
worse in that it hides the same defect behind code that looks safe. The correct version holds one
lock across the check and the update.

## Q4: You run tests with `-race` and get no warnings. Is the code race-free?

**No.** `-race` only gives evidence, never proof.

1. **It is a dynamic detector.** It only reports races that actually happen in that run: both
   conflicting accesses must be executed, in different goroutines, without synchronization between
   them. Code paths your tests never reach, or goroutine interleavings that did not occur, are
   not checked. A race that needs a rare schedule can pass thousands of runs.
2. **It detects data races, not race conditions.** A data race is an unsynchronized conflicting
   memory access. A race *condition* is a logic bug that depends on timing. Code that locks
   every access correctly can still be wrong: Q3's variant with `RLock` for the check, unlock,
   then `Lock` for the update has no data race but still oversells. Check-then-act bugs,
   non-atomic multi-step operations, wrong lock granularity and ordering bugs are invisible to it.
3. **It does not find deadlocks or livelocks**, such as the opposite-order locking in Q2.
4. **It only sees what is instrumented and executed.** Races inside cgo code, or in external
   systems (two service instances updating the same database row), are out of its reach.
5. **A clean run depends on test quality.** Without a test with real concurrency and an
   assertion on the invariant (e.g. exactly 100 of 200 reservations succeed, stock never
   negative), there is nothing to catch the bug.

So `-race` is necessary but not sufficient. It is best used with concurrent tests that check
invariants, repeated runs (`-count=N`, `GOMAXPROCS` variations, and `-race` in CI), code review of
lock scope and ordering, and stress or load tests.
