// Copyright 2025 Zintix Labs
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package spec

import (
	"encoding/json"
	"fmt"

	"github.com/zintix-labs/problab/errs"
	"gopkg.in/yaml.v3"
)

// OptimalSetting 是遊戲設定的 optimal_setting。開啟 optimal 時，modes[i] 列出 bet mode i 的
// 起點來源：start 是初始段的 gacha，after 以入口值為鍵列出續段的 gacha。
type OptimalSetting struct {
	UseOptimal bool         `yaml:"use_optimal"     json:"use_optimal"`
	Modes      OptimalModes `yaml:"modes,omitempty" json:"modes,omitempty"`
}

// retiredOptimalKeys 是 optimal_setting 已移除的寫法。遊戲設定整體以寬鬆方式解析，未知的鍵
// 會被略過；這些鍵改為明確報錯，避免舊設定被默默當成沒有 optimal。
var retiredOptimalKeys = map[string]string{
	"gachas":    "optimal_setting.gachas and seed_bank are no longer supported",
	"seed_bank": "optimal_setting.gachas and seed_bank are no longer supported",
	"artifact":  "optimal_setting.artifact is no longer supported",
}

const modesHint = "list one entry per bet mode under optimal_setting.modes, e.g. `modes: [{start: {dist: <gacha.bin>, bank: <seed_bank.bin>}}]`"

func retiredOptimalKey(key string) error {
	if msg, ok := retiredOptimalKeys[key]; ok {
		return fmt.Errorf("%s; %s", msg, modesHint)
	}
	return nil
}

// UnmarshalYAML 拒絕已移除的鍵，其餘照一般方式解析。
func (s *OptimalSetting) UnmarshalYAML(node *yaml.Node) error {
	target := yamlTarget(node)
	if target.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(target.Content); i += 2 {
			if err := retiredOptimalKey(target.Content[i].Value); err != nil {
				return fmt.Errorf("line %d: %w", target.Content[i].Line, err)
			}
		}
	}
	type plain OptimalSetting
	return node.Decode((*plain)(s))
}

// UnmarshalJSON 拒絕已移除的鍵，其餘照一般方式解析。
func (s *OptimalSetting) UnmarshalJSON(raw []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err == nil {
		for key := range fields {
			if err := retiredOptimalKey(key); err != nil {
				return err
			}
		}
	}
	type plain OptimalSetting
	return json.Unmarshal(raw, (*plain)(s))
}

// valid 檢查 optimal_setting：開啟 optimal 時 modes 不得為空，且每個位置都合法。
// modes 的數量是否等於 bet_units 由 GameSetting 檢查。
func (s OptimalSetting) valid() error {
	if !s.UseOptimal {
		return nil
	}
	if len(s.Modes) == 0 {
		return errs.NewFatal("optimal_setting: modes must not be empty when use_optimal=true; " + modesHint)
	}
	if err := validModes(s.Modes); err != nil {
		return errs.NewFatal(err.Error())
	}
	return nil
}
