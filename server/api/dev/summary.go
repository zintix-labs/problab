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

package dev

import (
	"encoding/json"
	"fmt"
	"hash/fnv"

	"github.com/zintix-labs/problab/dto"
	"github.com/zintix-labs/problab/errs"
)

// summary 格式：一批局只回每局的摘要、回放輸入與結果雜湊，瀏覽器不必一次握著每一局的完整結果；
// 要看哪一局，前端再以回放輸入呼叫 /dev/replay 重算。每局的回放輸入只有幾十個 byte，
// 不隨盤面大小、FG 長度而變，所以一批的大小只跟局數有關。

// replayInput 是一段的回放輸入，欄位與 /dev/replay 的 segments 相同；第 0 段只有
// start_b64u 與 cycle，續段再帶 choice、choose_next 與上一段的 cp。
type replayInput struct {
	StartB64U  string          `json:"start_b64u"`
	Cycle      int             `json:"cycle"`
	Choice     *int            `json:"choice,omitempty"`
	ChooseNext []int           `json:"choose_next,omitempty"`
	Checkpoint json.RawMessage `json:"cp,omitempty"`
}

// parseFormat 檢查 /dev/spin 的 format，回傳是否為 summary。summary 的局之後要靠回放輸入重算，
// 所以只接受 seed 輸入與自動選擇（first、last）：player 停在選擇點，續段需要最後一段的完整結果；
// snap 本來就只有一局。
func parseFormat(format, input string, mode chooseMode) (bool, error) {
	switch format {
	case "", "full":
		return false, nil
	case "summary":
		if input != "seed" || mode == choosePlayer {
			return false, errs.NewWarn("format summary requires input seed and choose first or last")
		}
		return true, nil
	default:
		return false, errs.NewWarn(fmt.Sprintf("format must be full or summary, got %q", format))
	}
}

// summarize 把一局換成摘要：保留投注、贏分與是否結束，加上 FG、段數、回放輸入與雜湊，丟掉完整結果。
func summarize(b bet) (bet, error) {
	h, err := betHash(b.Segments)
	if err != nil {
		return bet{}, err
	}
	out := bet{Index: b.Index, Bet: b.Bet, Win: b.Win, IsEnd: b.IsEnd, Cycles: len(b.Segments), Hash: h}
	out.Replay = make([]replayInput, len(b.Segments))
	for i, s := range b.Segments {
		if len(s.GameModes) > 1 {
			out.FG = true
		}
		in := replayInput{StartB64U: s.State.StartCoreSnapB64U, Cycle: i}
		if i > 0 {
			prev := b.Segments[i-1]
			in.Choice, in.ChooseNext, in.Checkpoint = s.Choice, prev.ChooseNext, prev.State.Checkpoint
		}
		out.Replay[i] = in
	}
	return out, nil
}

// betHash 是一局完整結果的雜湊：各段序列化成 JSON 後的 64 位元 FNV-1a，以 16 位十六進位表示。
// summary 格式的 Spin 與 /dev/replay 用同一個算法，前端比對兩者就知道重算的結果是否與 Spin 時相同
// （伺服器重啟後遊戲設定或程式改過時會不同）。
func betHash(segments []dto.SpinResult) (string, error) {
	raw, err := json.Marshal(segments)
	if err != nil {
		return "", errs.NewFatal("hash bet: " + err.Error())
	}
	h := fnv.New64a()
	_, _ = h.Write(raw)
	return fmt.Sprintf("%016x", h.Sum64()), nil
}
