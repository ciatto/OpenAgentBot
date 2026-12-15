package main

import (
	"context"
	"time"
)

func (s *memorySessionStore) AcquireFence(_ context.Context, key string, ttl time.Duration) (string, bool, error) {
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	token, err := randomID(32)
	if err != nil {
		return "", false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if item, ok := s.values[key]; ok && (item.expiresAt.IsZero() || time.Now().Before(item.expiresAt)) {
		return "", false, nil
	}
	s.values[key] = memorySessionValue{value: token, expiresAt: time.Now().Add(ttl)}
	return token, true, nil
}

func (s *memorySessionStore) CommitFence(_ context.Context, lockKey, token, valueKey, value string, ttl time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ownsFenceLocked(lockKey, token) {
		return false, nil
	}
	s.values[valueKey] = memorySessionValue{value: value, expiresAt: time.Now().Add(ttl)}
	delete(s.values, lockKey)
	return true, nil
}

func (s *memorySessionStore) DeleteIfFence(_ context.Context, lockKey, token, valueKey string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ownsFenceLocked(lockKey, token) {
		return false, nil
	}
	delete(s.values, valueKey)
	delete(s.values, lockKey)
	return true, nil
}

func (s *memorySessionStore) ReleaseFence(_ context.Context, lockKey, token string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ownsFenceLocked(lockKey, token) {
		return false, nil
	}
	delete(s.values, lockKey)
	return true, nil
}

func (s *memorySessionStore) RevokeFencedValue(_ context.Context, valueKey, lockKey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, valueKey)
	delete(s.values, lockKey)
	return nil
}

func (s *memorySessionStore) ownsFenceLocked(lockKey, token string) bool {
	item, ok := s.values[lockKey]
	if !ok {
		return false
	}
	if !item.expiresAt.IsZero() && !time.Now().Before(item.expiresAt) {
		delete(s.values, lockKey)
		return false
	}
	return item.value == token
}
