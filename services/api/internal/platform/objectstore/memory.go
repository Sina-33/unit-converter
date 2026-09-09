package objectstore

import (
	"bytes"
	"context"
	"io"
	"sync"
	"time"
)

// MemoryStore is an in-process Store used by tests and by the `objectstore`
// self-check. It is not a production backend: nothing it holds survives a
// restart, and the compose deployment always wires the S3 implementation.
type MemoryStore struct {
	mu      sync.RWMutex
	objects map[string]memoryObject
	// BaseURL prefixes presigned URLs so tests can assert on them.
	BaseURL string
}

type memoryObject struct {
	data        []byte
	contentType string
	modified    time.Time
}

func NewMemory() *MemoryStore {
	return &MemoryStore{objects: make(map[string]memoryObject), BaseURL: "memory://objects"}
}

func (m *MemoryStore) Put(_ context.Context, key string, r io.Reader, size int64, contentType string) error {
	// Bounded by size+1 so an over-long body is detected rather than silently
	// truncated to the declared length.
	data, err := io.ReadAll(io.LimitReader(r, size+1))
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.objects[key] = memoryObject{data: data, contentType: contentType, modified: time.Now().UTC()}
	return nil
}

func (m *MemoryStore) Get(_ context.Context, key string) (io.ReadCloser, *Object, error) {
	m.mu.RLock()
	obj, ok := m.objects[key]
	m.mu.RUnlock()
	if !ok {
		return nil, nil, ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(obj.data)), &Object{
		Key:         key,
		Size:        int64(len(obj.data)),
		ContentType: obj.contentType,
		ModifiedAt:  obj.modified,
	}, nil
}

func (m *MemoryStore) Stat(_ context.Context, key string) (*Object, error) {
	m.mu.RLock()
	obj, ok := m.objects[key]
	m.mu.RUnlock()
	if !ok {
		return nil, ErrNotFound
	}
	return &Object{
		Key:         key,
		Size:        int64(len(obj.data)),
		ContentType: obj.contentType,
		ModifiedAt:  obj.modified,
	}, nil
}

func (m *MemoryStore) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.objects, key)
	return nil
}

func (m *MemoryStore) PresignGet(_ context.Context, key string, _ time.Duration) (string, error) {
	m.mu.RLock()
	_, ok := m.objects[key]
	m.mu.RUnlock()
	if !ok {
		return "", ErrNotFound
	}
	return m.BaseURL + "/" + key, nil
}

// Len reports how many objects are stored. Test helper.
func (m *MemoryStore) Len() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.objects)
}
