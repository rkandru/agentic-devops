package dispatchertest

import (
	"context"
	"fmt"
	"sort"
	"sync"
)

// MemStore is an in-memory ArtifactStore.
type MemStore struct {
	mu   sync.Mutex
	data map[string][]byte
	gets []string
}

// NewMemStore returns an empty store.
func NewMemStore() *MemStore { return &MemStore{data: map[string][]byte{}} }

// Put stores data under key.
func (m *MemStore) Put(_ context.Context, key string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key] = append([]byte(nil), data...)
	return nil
}

// Get returns what Put stored.
func (m *MemStore) Get(_ context.Context, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gets = append(m.gets, key)
	d, ok := m.data[key]
	if !ok {
		return nil, fmt.Errorf("no artifact %q", key)
	}
	return append([]byte(nil), d...), nil
}

// Gets returns the key of every Get so far, in order.
func (m *MemStore) Gets() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.gets...)
}

// Keys returns every stored key, sorted.
func (m *MemStore) Keys() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	keys := make([]string, 0, len(m.data))
	for k := range m.data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// FailingStore is an ArtifactStore whose writes fail while Down is set.
type FailingStore struct {
	*MemStore
	mu   sync.Mutex
	down bool
}

// NewFailingStore returns a working store.
func NewFailingStore() *FailingStore { return &FailingStore{MemStore: NewMemStore()} }

// SetDown makes Put fail (or work again).
func (f *FailingStore) SetDown(down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = down
}

// Put fails while the store is down.
func (f *FailingStore) Put(ctx context.Context, key string, data []byte) error {
	f.mu.Lock()
	down := f.down
	f.mu.Unlock()
	if down {
		return fmt.Errorf("artifact store is down")
	}
	return f.MemStore.Put(ctx, key, data)
}
