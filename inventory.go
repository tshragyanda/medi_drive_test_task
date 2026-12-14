package inventory

import (
	"errors"
	"sync"
)

var (
	ErrProductNotFound   = errors.New("product not found")
	ErrInsufficientStock = errors.New("insufficient stock")
	ErrInvalidQuantity   = errors.New("quantity must be positive")
)

type Product struct {
	ID    string
	Name  string
	Stock int
}

type ReserveItem struct {
	ProductID string
	Quantity  int
}

type SafeInventoryService struct {
	mu       sync.RWMutex
	products map[string]*Product
}

func NewSafeInventoryService(products ...Product) *SafeInventoryService {
	s := &SafeInventoryService{products: make(map[string]*Product, len(products))}
	for _, p := range products {
		p := p
		s.products[p.ID] = &p
	}
	return s
}

func (s *SafeInventoryService) AddProduct(p Product) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.products[p.ID] = &p
}

func (s *SafeInventoryService) GetStock(productID string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()

	product := s.products[productID]
	if product == nil {
		return 0
	}
	return product.Stock
}

func (s *SafeInventoryService) Reserve(productID string, quantity int) error {
	if quantity <= 0 {
		return ErrInvalidQuantity
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	product := s.products[productID]
	if product == nil {
		return ErrProductNotFound
	}
	if product.Stock < quantity {
		return ErrInsufficientStock
	}

	product.Stock -= quantity
	return nil
}

func (s *SafeInventoryService) ReserveMultiple(items []ReserveItem) error {
	needed := make(map[string]int, len(items))
	for _, item := range items {
		if item.Quantity <= 0 {
			return ErrInvalidQuantity
		}
		needed[item.ProductID] += item.Quantity
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	// Phase 1: validate everything first.
	for id, qty := range needed {
		product := s.products[id]
		if product == nil {
			return ErrProductNotFound
		}
		if product.Stock < qty {
			return ErrInsufficientStock
		}
	}

	// Phase 2: apply. Cannot fail, so there is no partial state to roll back.
	for id, qty := range needed {
		s.products[id].Stock -= qty
	}
	return nil
}
