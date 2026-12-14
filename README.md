# Thread-Safe Inventory Service

A thread-safe in-memory inventory service in Go built on `sync.RWMutex`.

## Features

- `GetStock` uses a read lock, so readers do not block each other.
- `Reserve` checks and updates stock in a single critical section.
- `ReserveMultiple` is all-or-nothing: either every item is reserved or none is.
- Duplicate product IDs in one request are summed before validation.

## Requirements

- Go 1.21 or newer (check with `go version`)

## Project Structure

```
.
├── go.mod
├── inventory.go        # Thread-safe implementation
├── inventory_test.go   # Concurrent tests
├── REVIEW.md           # Race condition analysis
└── ANSWERS.md          # Answers to the questions
```

## Running the Tests

Run all tests:

```bash
go test ./...
```

Run with the race detector (recommended):

```bash
go test -race ./...
```

Run several times to increase the chance of exposing races:

```bash
go test -race -count=10 ./...
```

Verbose output for each test:

```bash
go test -race -v ./...
```

Run a single test:

```bash
go test -race -run TestReserve_ConcurrentOversell -v
```

Static checks:

```bash
go vet ./...
```

## Usage Example

```go
svc := inventory.NewSafeInventoryService(
    inventory.Product{ID: "A", Name: "Product A", Stock: 10},
    inventory.Product{ID: "B", Name: "Product B", Stock: 5},
)

err := svc.Reserve("A", 3)

err = svc.ReserveMultiple([]inventory.ReserveItem{
    {ProductID: "A", Quantity: 2},
    {ProductID: "B", Quantity: 1},
})

stock := svc.GetStock("A")
```

Errors: `ErrProductNotFound`, `ErrInsufficientStock`, `ErrInvalidQuantity`.