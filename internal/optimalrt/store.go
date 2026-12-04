// Copyright 2025 Zintix Labs
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.

package optimalrt

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/zintix-labs/problab/spec"
)

type cacheEntry struct {
	ready    chan struct{}
	artifact *Artifact
	err      error
}

// Store owns all optimal artifacts for exactly one Problab instance.
type Store struct {
	source artifactSource
	check  pairCheck

	mu        sync.Mutex
	entries   map[string]*cacheEntry
	closed    bool
	loading   sync.WaitGroup
	closeOnce sync.Once
	closeErr  error
	loads     atomic.Uint64
}

// NewStore 從 fs.FS 讀取 optimal 檔案，全部讀入記憶體。snapshotSize 與 snapshotFormat 是 runtime
// PRNG 的快照大小與格式（格式可為空字串），每一份 gacha 都必須相符。checkSnapshot 不為 nil 時，
// 載入 seed bank 後以它檢查第一筆快照（例如以 runtime 的 PRNG Restore），提前發現快照格式不符。
func NewStore(source fs.FS, snapshotSize int, snapshotFormat string, checkSnapshot func([]byte) error) *Store {
	return &Store{
		source:  fsSource{fsys: source},
		check:   pairCheck{snapshotSize: snapshotSize, snapshotFormat: snapshotFormat, checkSnapshot: checkSnapshot},
		entries: make(map[string]*cacheEntry),
	}
}

// NewDirStore 從一般目錄讀取 optimal 檔案；在支援的平台上 gacha 與 seed bank 都以唯讀 mmap 開啟。
// 參數意義同 NewStore。
func NewDirStore(root string, snapshotSize int, snapshotFormat string, checkSnapshot func([]byte) error) (*Store, error) {
	source, err := newDirSource(root)
	if err != nil {
		return nil, err
	}
	return &Store{
		source:  source,
		check:   pairCheck{snapshotSize: snapshotSize, snapshotFormat: snapshotFormat, checkSnapshot: checkSnapshot},
		entries: make(map[string]*cacheEntry),
	}, nil
}

// Resolve returns the single immutable Artifact associated with the setting.
// Concurrent callers for the same key wait for the first load to finish.
func (s *Store) Resolve(gs *spec.GameSetting) (*Artifact, error) {
	if gs == nil {
		return nil, fmt.Errorf("game setting is nil")
	}
	if !gs.OptimalSetting.UseOptimal {
		return nil, nil
	}
	load, key := loadLegacyArtifact, legacyKey(gs.OptimalSetting, gs.BetUnits)
	if len(gs.OptimalSetting.Modes) > 0 {
		load, key = loadModesArtifact, modesKey(gs.OptimalSetting.Modes, gs.BetUnits)
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, fmt.Errorf("optimal store is closed")
	}
	if existing, ok := s.entries[key]; ok {
		s.mu.Unlock()
		<-existing.ready
		if existing.err != nil {
			return nil, existing.err
		}
		s.mu.Lock()
		closed := s.closed
		s.mu.Unlock()
		if closed {
			return nil, fmt.Errorf("optimal store is closed")
		}
		if err := existing.artifact.ValidateBetUnits(gs.BetUnits); err != nil {
			return nil, err
		}
		return existing.artifact, nil
	}
	entry := &cacheEntry{ready: make(chan struct{})}
	s.entries[key] = entry
	s.loading.Add(1)
	s.mu.Unlock()
	defer s.loading.Done()

	artifact, err := load(s.source, key, s.check, gs)
	s.loads.Add(1)

	s.mu.Lock()
	entry.artifact = artifact
	entry.err = err
	close(entry.ready)
	s.mu.Unlock()
	return artifact, err
}

// Close prevents new resolves, waits for any in-progress load, then releases
// every unique artifact exactly once.
func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		s.loading.Wait()

		s.mu.Lock()
		artifacts := make([]*Artifact, 0, len(s.entries))
		for _, entry := range s.entries {
			if entry.artifact != nil {
				artifacts = append(artifacts, entry.artifact)
			}
		}
		s.mu.Unlock()
		for _, artifact := range artifacts {
			if err := artifact.Close(); err != nil && s.closeErr == nil {
				s.closeErr = err
			}
		}
	})
	return s.closeErr
}

func legacyKey(opt spec.OptimalSetting, betUnits []int) string {
	var b strings.Builder
	b.WriteString("legacy-v0\x00")
	for _, path := range opt.Gachas {
		b.WriteString(path)
		b.WriteByte(0)
	}
	b.WriteByte(1)
	for _, path := range opt.SeedBank {
		b.WriteString(path)
		b.WriteByte(0)
	}
	b.WriteByte(2)
	for _, betUnit := range betUnits {
		fmt.Fprintf(&b, "%d\x00", betUnit)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return "legacy:" + hex.EncodeToString(sum[:])
}

// modesKey identifies an optimal_setting.modes setting: every mode's start and
// entries in ascending order, a seeded slot as its two paths and a slot on the
// machine RNG as a fixed marker, followed by the bet units.
func modesKey(modes spec.OptimalModes, betUnits []int) string {
	var b strings.Builder
	b.WriteString("modes-v1\x00")
	slot := func(s *spec.GachaSlot) {
		if s == nil || !s.Seeded() {
			b.WriteString("-\x00")
			return
		}
		b.WriteString("+")
		b.WriteString(s.Dist)
		b.WriteByte(0)
		b.WriteString(s.Bank)
		b.WriteByte(0)
	}
	for _, mode := range modes {
		b.WriteByte(1)
		slot(mode.Start)
		for _, entry := range sortedEntries(mode.After) {
			fmt.Fprintf(&b, "%d\x00", entry)
			slot(mode.After[entry])
		}
	}
	b.WriteByte(2)
	for _, betUnit := range betUnits {
		fmt.Fprintf(&b, "%d\x00", betUnit)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return "modes:" + hex.EncodeToString(sum[:])
}

// LoadCount is exposed for diagnostics and invariants tests.
func (s *Store) LoadCount() uint64 {
	if s == nil {
		return 0
	}
	return s.loads.Load()
}
