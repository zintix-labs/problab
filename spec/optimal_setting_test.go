// Copyright 2025 Zintix Labs
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.

package spec

import (
	"encoding/json"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func seededModes(n int) OptimalModes {
	modes := make(OptimalModes, n)
	for i := range modes {
		modes[i] = OptimalMode{Start: &GachaSlot{Dist: "gacha.bin", Bank: "seed_bank.bin"}}
	}
	return modes
}

func TestOptimalSettingRequiresExactBetUnitCoverage(t *testing.T) {
	gs := &GameSetting{
		GameName:       "test",
		BetUnits:       []int{10, 20},
		MaxWinLimit:    100,
		OptimalSetting: OptimalSetting{UseOptimal: true, Modes: seededModes(1)},
	}
	if err := gs.valid(); err == nil || !strings.Contains(err.Error(), "exactly one entry per bet_unit") {
		t.Fatalf("error %v, want a bet-unit coverage error", err)
	}
	gs.OptimalSetting.Modes = seededModes(2)
	if err := gs.valid(); err != nil && strings.Contains(err.Error(), "optimal_setting") {
		t.Fatalf("valid optimal setting rejected: %v", err)
	}
}

// use_optimal 而沒有 modes 時，錯誤訊息寫出 modes 的寫法。
func TestOptimalSettingWithoutModesShowsTheForm(t *testing.T) {
	err := OptimalSetting{UseOptimal: true}.valid()
	if err == nil || !strings.Contains(err.Error(), "modes must not be empty") || !strings.Contains(err.Error(), "start: {dist:") {
		t.Fatalf("error %v", err)
	}
	if err := (OptimalSetting{}).valid(); err != nil {
		t.Fatalf("optimal off without modes rejected: %v", err)
	}
}

// 已移除的 gachas、seed_bank、artifact 鍵不論是否開啟 optimal 都報錯，並指向 modes 的寫法；
// 遊戲設定其餘部分仍以寬鬆方式解析。
func TestOptimalSettingRejectsRetiredKeys(t *testing.T) {
	for _, key := range []string{"gachas", "seed_bank", "artifact"} {
		for _, on := range []string{"true", "false"} {
			doc := "optimal_setting:\n  use_optimal: " + on + "\n  " + key + ": [x]\n"
			var gs GameSetting
			err := yaml.Unmarshal([]byte(doc), &gs)
			if err == nil || !strings.Contains(err.Error(), "no longer supported") || !strings.Contains(err.Error(), "optimal_setting.modes") {
				t.Errorf("yaml %s (use_optimal %s): error %v", key, on, err)
			}
			var s OptimalSetting
			err = json.Unmarshal([]byte(`{"use_optimal":`+on+`,"`+key+`":["x"]}`), &s)
			if err == nil || !strings.Contains(err.Error(), "no longer supported") {
				t.Errorf("json %s (use_optimal %s): error %v", key, on, err)
			}
		}
	}
	var gs GameSetting
	doc := "optimal_setting:\n  use_optimal: true\n  modes:\n    - start: {dist: g.bin, bank: b.bin}\nunknown_top_level: 1\n"
	if err := yaml.Unmarshal([]byte(doc), &gs); err != nil || len(gs.OptimalSetting.Modes) != 1 || gs.OptimalSetting.Modes[0].Start.Dist != "g.bin" {
		t.Fatalf("modes form: %+v %v", gs.OptimalSetting, err)
	}
}
