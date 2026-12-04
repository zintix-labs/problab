// Copyright 2026 Zintix Labs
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

package gachabin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/klauspost/compress/zstd"
	"github.com/zintix-labs/problab/sdk/sampler"
)

// LegacySuffix 是舊格式 gacha 檔的副檔名。
const LegacySuffix = ".json.zst"

var zstdMagic = []byte{0x28, 0xb5, 0x2f, 0xfd}

var errLegacy = errors.New("gachabin: this is a retired gacha.json.zst file; convert it to gacha.bin with `go run github.com/zintix-labs/problab/cmd/gacha migrate`")

// IsLegacy 回報 data 是否像舊格式的 gacha.json.zst（以 zstd 開頭）。
func IsLegacy(data []byte) bool { return bytes.HasPrefix(data, zstdMagic) }

// MigratedName 回傳舊格式檔名轉換後的檔名：去掉 .json.zst 再加上 .bin，例如
// gacha.json.zst → gacha.bin、bonus.json.zst → bonus.bin。
// name 不是以 .json.zst 結尾時回傳錯誤。
func MigratedName(name string) (string, error) {
	stem, ok := strings.CutSuffix(name, LegacySuffix)
	if !ok || stem == "" || strings.HasSuffix(stem, "/") {
		return "", fmt.Errorf("gachabin: %q does not end in %s", name, LegacySuffix)
	}
	return stem + ".bin", nil
}

// legacyGacha 是舊格式解壓後的 JSON。
type legacyGacha struct {
	Picker  *sampler.AliasTableF64 `json:"picker"`
	SeedLen int                    `json:"seed_len"`
}

// FromLegacy 讀取一份 gacha.json.zst，回傳內容相同的 gacha.bin：prob、aliases、size、seed_len
// 原樣保留，另外記錄 snapshotFormat（空字串表示未指定）。舊格式沒有記錄快照格式，由呼叫端
// 提供產生 seed bank 的 PRNG 的格式字串。
func FromLegacy(r io.Reader, snapshotFormat string) ([]byte, error) {
	g, err := decodeLegacy(r)
	if err != nil {
		return nil, err
	}
	return Encode(g.Picker, g.SeedLen, snapshotFormat)
}

func decodeLegacy(r io.Reader) (*legacyGacha, error) {
	zr, err := zstd.NewReader(r, zstd.WithDecoderConcurrency(1))
	if err != nil {
		return nil, fmt.Errorf("gachabin: open legacy gacha: %w", err)
	}
	defer zr.Close()
	raw, err := io.ReadAll(zr)
	if err != nil {
		return nil, fmt.Errorf("gachabin: decompress legacy gacha: %w", err)
	}
	var g legacyGacha
	if err := json.Unmarshal(raw, &g); err != nil {
		return nil, fmt.Errorf("gachabin: decode legacy gacha JSON: %w", err)
	}
	if g.Picker == nil {
		return nil, fmt.Errorf("gachabin: legacy gacha has no picker")
	}
	return &g, nil
}
