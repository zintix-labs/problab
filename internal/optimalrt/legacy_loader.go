// Copyright 2025 Zintix Labs
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.

package optimalrt

import (
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/zintix-labs/problab/gachabin"
	"github.com/zintix-labs/problab/spec"
)

// pairCheck 是載入每一對 gacha 與 seed bank 時，依 runtime 的 PRNG 做的檢查。
type pairCheck struct {
	snapshotSize   int                // seed bank 每筆快照的 bytes 數，必須等於 gacha 的 seed_len
	snapshotFormat string             // runtime PRNG 的快照格式；gacha 有記錄格式時必須相符
	checkSnapshot  func([]byte) error // 不為 nil 時，以它檢查第一筆快照
}

func loadLegacyArtifact(source artifactSource, key string, check pairCheck, gs *spec.GameSetting) (*Artifact, error) {
	opt := gs.OptimalSetting
	if len(opt.Gachas) != len(gs.BetUnits) {
		return nil, fmt.Errorf("gachas count (%d) must match bet_units count (%d)", len(opt.Gachas), len(gs.BetUnits))
	}
	if len(opt.SeedBank) != len(gs.BetUnits) {
		return nil, fmt.Errorf("seed_bank count (%d) must match bet_units count (%d)", len(opt.SeedBank), len(gs.BetUnits))
	}

	modes := make([]modeSources, len(gs.BetUnits))
	closeFns := make([]func() error, 0, len(gs.BetUnits))
	loaded := false
	defer func() {
		if !loaded {
			for i := len(closeFns) - 1; i >= 0; i-- {
				_ = closeFns[i]()
			}
		}
	}()
	backend := ""
	for i := range gs.BetUnits {
		m, closeFn, modeBackend, err := loadGachaPair(source, opt.Gachas[i], opt.SeedBank[i], check)
		if err != nil {
			return nil, fmt.Errorf("load bet mode %d: %w", i, err)
		}
		closeFns = append(closeFns, closeFn)
		backend = mergeBackend(backend, modeBackend)
		modes[i] = modeSources{start: seedSource{seeded: true, pair: m}}
	}
	loaded = true
	return newArtifact(key, backend, modes, gs.BetUnits, closeFns...), nil
}

// loadModesArtifact 載入 optimal_setting.modes：每個 bet mode 先載入 start，再依入口值遞增
// 載入 after，讓載入順序與錯誤訊息固定。抽庫的位置經由 loadGachaPair（mmap 與首筆檢查），
// 照常使用 RNG 的位置不開任何檔案。任一份失敗時，以相反順序釋放已載入的部分。同一組路徑
// 出現多次時各載入一次。
func loadModesArtifact(files artifactSource, key string, check pairCheck, gs *spec.GameSetting) (*Artifact, error) {
	settings := gs.OptimalSetting.Modes
	if len(settings) != len(gs.BetUnits) {
		return nil, fmt.Errorf("modes count (%d) must match bet_units count (%d)", len(settings), len(gs.BetUnits))
	}
	modes := make([]modeSources, len(settings))
	var closeFns []func() error
	loaded := false
	defer func() {
		if !loaded {
			for i := len(closeFns) - 1; i >= 0; i-- {
				_ = closeFns[i]()
			}
		}
	}()
	backend := ""
	load := func(slot *spec.GachaSlot, where string) (seedSource, error) {
		if slot == nil {
			return seedSource{}, fmt.Errorf("%s: gacha slot is missing", where)
		}
		if !slot.Seeded() {
			return seedSource{}, nil
		}
		m, closeFn, slotBackend, err := loadGachaPair(files, slot.Dist, slot.Bank, check)
		if err != nil {
			return seedSource{}, fmt.Errorf("%s: %w", where, err)
		}
		closeFns = append(closeFns, closeFn)
		backend = mergeBackend(backend, slotBackend)
		return seedSource{seeded: true, pair: m}, nil
	}
	for i, setting := range settings {
		start, err := load(setting.Start, fmt.Sprintf("load bet mode %d start", i))
		if err != nil {
			return nil, err
		}
		modes[i].start = start
		if setting.After == nil {
			continue
		}
		modes[i].after = make(map[int]seedSource, len(setting.After))
		for _, entry := range sortedEntries(setting.After) {
			src, err := load(setting.After[entry], fmt.Sprintf("load bet mode %d after[%d]", i, entry))
			if err != nil {
				return nil, err
			}
			modes[i].after[entry] = src
		}
	}
	if backend == "" {
		backend = "none" // 所有位置都照常使用 RNG：沒有載入任何 seed bank
	}
	loaded = true
	return newArtifact(key, backend, modes, gs.BetUnits, closeFns...), nil
}

func sortedEntries(after map[int]*spec.GachaSlot) []int {
	entries := make([]int, 0, len(after))
	for entry := range after {
		entries = append(entries, entry)
	}
	sort.Ints(entries)
	return entries
}

// loadGachaPair 載入一對 gacha.bin 與 seed bank。兩者都經由 OpenBinary 取得：目錄來源在支援的
// 平台上是唯讀 mmap，其餘讀入記憶體；closeFn 釋放兩者。gacha 的 alias 表直接讀取這份唯讀資料，
// 不解碼、不複製。
func loadGachaPair(source artifactSource, gachaPath, bankPath string, check pairCheck) (mode, func() error, string, error) {
	data, closeGacha, gachaBackend, err := source.OpenBinary(gachaPath, -1)
	if err != nil {
		return mode{}, nil, "", fmt.Errorf("load gacha (%s): %w", gachaPath, err)
	}
	release := closeGacha
	fail := func(err error) (mode, func() error, string, error) {
		_ = release()
		return mode{}, nil, "", err
	}
	f, err := gachabin.Parse(data)
	if err != nil {
		return fail(fmt.Errorf("load gacha (%s): %w", gachaPath, err))
	}
	if f.SeedLen != check.snapshotSize {
		return fail(fmt.Errorf("gacha (%s) snapshot size mismatch: artifact=%d runtime=%d", gachaPath, f.SeedLen, check.snapshotSize))
	}
	if err := f.CheckSnapshotFormat(check.snapshotFormat); err != nil {
		return fail(fmt.Errorf("gacha (%s): %w", gachaPath, err))
	}
	table, err := f.Table()
	if err != nil {
		return fail(fmt.Errorf("load gacha (%s): %w", gachaPath, err))
	}
	if f.Size > math.MaxInt/f.SeedLen {
		return fail(fmt.Errorf("gacha (%s) seed bank size overflows: size=%d seed_len=%d", gachaPath, f.Size, f.SeedLen))
	}
	bank, closeBank, bankBackend, err := source.OpenBinary(bankPath, int64(f.Size*f.SeedLen))
	if err != nil {
		return fail(fmt.Errorf("load seed_bank (%s): %w", bankPath, err))
	}
	release = func() error { return errors.Join(closeBank(), closeGacha()) }
	if check.checkSnapshot != nil {
		if err := check.checkSnapshot(bank[:f.SeedLen]); err != nil {
			return fail(fmt.Errorf("seed_bank (%s): the runtime PRNG rejects the first snapshot: %w", bankPath, err))
		}
	}
	return mode{picker: table, seedLen: f.SeedLen, bank: bank}, release, mergeBackend(gachaBackend, bankBackend), nil
}

func mergeBackend(current, next string) string {
	if current == "" || current == next {
		return next
	}
	return "mixed"
}
