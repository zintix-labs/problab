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

package dev

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/go-chi/chi/v5"
	"github.com/zintix-labs/problab"
	"github.com/zintix-labs/problab/demo/demo_configs"
	"github.com/zintix-labs/problab/demo/demo_logic"
	"github.com/zintix-labs/problab/dto"
	"github.com/zintix-labs/problab/internal/optimalrt"
	"github.com/zintix-labs/problab/sdk/core"
	"github.com/zintix-labs/problab/sdk/sampler"
	"github.com/zintix-labs/problab/server/netsvr"
	"github.com/zintix-labs/problab/server/svrcfg"
	"github.com/zintix-labs/problab/spec"
)

// testRouter 以 chi 實作 NetRouter。
type testRouter struct{ r chi.Router }

func (s *testRouter) Use(mw func(http.Handler) http.Handler) { s.r.Use(mw) }
func (s *testRouter) Get(p string, h http.HandlerFunc)       { s.r.Get(p, h) }
func (s *testRouter) Post(p string, h http.HandlerFunc)      { s.r.Post(p, h) }
func (s *testRouter) Put(p string, h http.HandlerFunc)       { s.r.Put(p, h) }
func (s *testRouter) Delete(p string, h http.HandlerFunc)    { s.r.Delete(p, h) }
func (s *testRouter) Group(p string, fn func(netsvr.NetRouter)) {
	s.r.Route(p, func(r chi.Router) { fn(&testRouter{r: r}) })
}

func newServer(t *testing.T, lab *problab.Problab) *httptest.Server {
	t.Helper()
	rt := &testRouter{r: chi.NewRouter()}
	Register(rt, &svrcfg.SvrCfg{Problab: lab, Mode: svrcfg.ModeDev})
	ts := httptest.NewServer(rt.r)
	t.Cleanup(ts.Close)
	return ts
}

func demoLab(t *testing.T) *problab.Problab {
	t.Helper()
	lab, err := problab.NewAuto(core.Default(), problab.Configs(demo_configs.FS), problab.Logics(demo_logic.Logics))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lab.Close() })
	return lab
}

func post(t *testing.T, ts *httptest.Server, path string, body any) (int, []byte) {
	t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case []byte:
		rd = bytes.NewReader(b)
	default:
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	res, err := ts.Client().Post(ts.URL+path, "application/json", rd)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, raw
}

func spin(t *testing.T, ts *httptest.Server, req map[string]any) spinResponse {
	t.Helper()
	code, raw := post(t, ts, "/dev/spin", req)
	if code != http.StatusOK {
		t.Fatalf("/dev/spin %v: status %d body %s", req, code, raw)
	}
	var resp spinResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func seedReq(gid int, choose, value string, rounds int) map[string]any {
	return map[string]any{"gid": gid, "betmode": 0, "choose": choose, "input": "seed", "value": value, "rounds": rounds}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// normJSON 把 v 序列化後解回 any 再序列化：物件的鍵一律依字母排序，比對內容時不受欄位順序影響。
func normJSON(t *testing.T, v any) string {
	t.Helper()
	var x any
	if err := json.Unmarshal([]byte(mustJSON(t, v)), &x); err != nil {
		t.Fatal(err)
	}
	return mustJSON(t, x)
}

// replayOf 依原局每一段的結果組出回放輸入：續段的 choose_next 與 cp 取自上一段。
func replayOf(b bet) []map[string]any {
	segs := make([]map[string]any, len(b.Segments))
	for i, s := range b.Segments {
		in := map[string]any{"start_b64u": s.State.StartCoreSnapB64U, "cycle": i}
		if i > 0 {
			prev := b.Segments[i-1]
			in["choice"] = *s.Choice
			in["choose_next"] = prev.ChooseNext
			if len(prev.State.Checkpoint) != 0 {
				in["cp"] = prev.State.Checkpoint
			}
		}
		segs[i] = in
	}
	return segs
}

// ---------- optimal fixtures ----------

// publishBank 以 raw 機台依序的快照建立一份均勻權重的庫；任何快照都是合法的 seed。
func publishBank(t *testing.T, root, name string, gid spec.GID, seed int64, n int) (dist, bank string) {
	t.Helper()
	raw := demoLab(t)
	m, err := raw.NewMachine(gid, problab.MachineConfig{Seed: problab.SeedInt64(seed)})
	if err != nil {
		t.Fatal(err)
	}
	var seeds []byte
	weights := make([]float64, n)
	for i := range n {
		snap, err := m.SnapshotCore()
		if err != nil {
			t.Fatal(err)
		}
		seeds = append(seeds, snap...)
		weights[i] = 1
		m.SpinUnsafe(problab.SpinInput{BetMode: 0, BetMult: 1})
	}
	published, err := optimalrt.PublishGachaPair(filepath.Join(root, name), optimalrt.GachaPair{
		Picker: sampler.BuildAliasTableF64(weights), SeedLen: len(seeds) / n, SeedBank: seeds,
	})
	if err != nil {
		t.Fatal(err)
	}
	dist, _ = filepath.Rel(root, published.Gacha)
	bank, _ = filepath.Rel(root, published.SeedBank)
	return filepath.ToSlash(dist), filepath.ToSlash(bank)
}

var optimalBlock = regexp.MustCompile(`(?m)^optimal_setting:\n(?:  .*\n)*`)

func optimalLab(t *testing.T, config, block, root string) *problab.Problab {
	t.Helper()
	raw, err := fs.ReadFile(demo_configs.FS, config)
	if err != nil {
		t.Fatal(err)
	}
	if !optimalBlock.Match(raw) {
		t.Fatalf("%s has no optimal_setting block", config)
	}
	cfg := fstest.MapFS{"game.yaml": &fstest.MapFile{Data: optimalBlock.ReplaceAllLiteral(raw, []byte(block))}}
	lab, err := problab.NewAuto(core.Default(), problab.Configs(cfg), problab.Logics(demo_logic.Logics), problab.WithOptimalDir(root))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lab.Close() })
	return lab
}

// optimalNormalLab 是開啟 optimal 的 demo_0：start 庫有 1000 筆 seed。
func optimalNormalLab(t *testing.T) *problab.Problab {
	root := t.TempDir()
	dist, bank := publishBank(t, root, "start", 0, 7, 1000)
	block := fmt.Sprintf("optimal_setting:\n  use_optimal: true\n  modes:\n    - start: {dist: %s, bank: %s}\n\n", dist, bank)
	return optimalLab(t, "game_0_demonormal.yaml", block, root)
}

// optimalEntryLab 是開啟 optimal 的 demo_3：start 與入口 3、7 各有一份庫，續段依入口抽庫。
func optimalEntryLab(t *testing.T) *problab.Problab {
	root := t.TempDir()
	slot := func(name string, seed int64) string {
		dist, bank := publishBank(t, root, name, 3, seed, 64)
		return fmt.Sprintf("{dist: %s, bank: %s}", dist, bank)
	}
	block := fmt.Sprintf("optimal_setting:\n  use_optimal: true\n  modes:\n    - start: %s\n      after:\n        3: %s\n        7: %s\n",
		slot("start", 100), slot("a", 101), slot("b", 102))
	return optimalLab(t, "game_3_demoentry.yaml", block, root)
}

// ---------- tests ----------

// 同一組輸入兩次結果完全相同；seed 留空時回傳的值貼回後也相同。
func TestSpinIsDeterministic(t *testing.T) {
	ts := newServer(t, demoLab(t))
	for gid := range 4 {
		for _, choose := range []string{"first", "last"} {
			first := spin(t, ts, seedReq(gid, choose, "hex:0a0b", 200))
			second := spin(t, ts, seedReq(gid, choose, "hex:0a0b", 200))
			if first.Seed != "hex:0a0b" || len(first.Bets) != 200 || mustJSON(t, first) != mustJSON(t, second) {
				t.Fatalf("gid %d %s: two runs differ (seed %q, %d bets)", gid, choose, first.Seed, len(first.Bets))
			}
			for _, b := range first.Bets {
				if !b.IsEnd || b.Segments[0].Cycle != 0 {
					t.Fatalf("gid %d %s: bet %d unfinished", gid, choose, b.Index)
				}
			}
		}
	}
	auto := spin(t, ts, seedReq(0, "first", "", 50))
	again := spin(t, ts, seedReq(0, "first", auto.Seed, 50))
	if auto.Seed == "" || mustJSON(t, auto.Bets) != mustJSON(t, again.Bets) {
		t.Fatalf("generated seed %q does not reproduce the batch", auto.Seed)
	}
}

// 一局的贏分是各段贏分的加總；總計只算已結束的局。
func TestSpinTotalsSumSegments(t *testing.T) {
	ts := newServer(t, demoLab(t))
	resp := spin(t, ts, seedReq(2, "first", "5", 500))
	multi, totalBet, totalWin := 0, 0, 0
	for _, b := range resp.Bets {
		win := 0
		for _, s := range b.Segments {
			win += s.TotalWin
		}
		if len(b.Segments) > 1 {
			multi++
		}
		if b.Win != win || b.Bet != 40 {
			t.Fatalf("bet %d: win %d segments %d bet %d", b.Index, b.Win, win, b.Bet)
		}
		totalBet += b.Bet
		totalWin += b.Win
	}
	if multi == 0 || resp.TotalBet != totalBet || resp.TotalWin != totalWin {
		t.Fatalf("multi %d totals %d/%d want %d/%d", multi, resp.TotalBet, resp.TotalWin, totalBet, totalWin)
	}
}

func TestSpinRoundsClamp(t *testing.T) {
	ts := newServer(t, demoLab(t))
	resp := spin(t, ts, seedReq(0, "first", "1", 1500))
	if resp.Rounds != fullRounds || len(resp.Bets) != fullRounds || !resp.Clamped || resp.RequestedRounds != 1500 || resp.Format != "full" {
		t.Fatalf("rounds %d bets %d clamped %v format %q", resp.Rounds, len(resp.Bets), resp.Clamped, resp.Format)
	}
	req := seedReq(0, "first", "1", maxRounds+500)
	req["format"] = "summary"
	resp = spin(t, ts, req)
	if resp.Rounds != maxRounds || len(resp.Bets) != maxRounds || !resp.Clamped || resp.Format != "summary" {
		t.Fatalf("summary: rounds %d bets %d clamped %v format %q", resp.Rounds, len(resp.Bets), resp.Clamped, resp.Format)
	}
	resp = spin(t, ts, seedReq(0, "first", "1", 0))
	if resp.Rounds != 1 || resp.Clamped {
		t.Fatalf("rounds 0 => %d clamped %v", resp.Rounds, resp.Clamped)
	}
	resp = spin(t, ts, seedReq(2, "player", "1", 50))
	if resp.Rounds != 1 || len(resp.Bets) != 1 || resp.Clamped {
		t.Fatalf("player => rounds %d", resp.Rounds)
	}
	snap := resp.Bets[0].Segments[0].State.StartCoreSnapB64U
	resp = spin(t, ts, map[string]any{"gid": 2, "betmode": 0, "choose": "first", "input": "snap", "value": snap, "rounds": 50})
	if resp.Rounds != 1 || len(resp.Bets) != 1 || resp.Seed != "" {
		t.Fatalf("snap => rounds %d seed %q", resp.Rounds, resp.Seed)
	}
}

// summary 格式與 full 格式是同一批局：總計相同；每局的摘要與完整結果一致，回放輸入原樣送給
// /dev/replay 會重算出同一局，回應的雜湊與摘要的雜湊相同。含選擇類遊戲的續段與 optimal 抽庫。
func TestSummaryMatchesFullAndReplay(t *testing.T) {
	for _, c := range []struct {
		name string
		lab  *problab.Problab
		gid  int
	}{
		{"demo_1 cascade", demoLab(t), 1},
		{"demo_2 choice", demoLab(t), 2},
		{"demo_0 optimal", optimalNormalLab(t), 0},
		{"demo_3 optimal entries", optimalEntryLab(t), 3},
	} {
		ts := newServer(t, c.lab)
		for _, choose := range []string{"first", "last"} {
			full := spin(t, ts, seedReq(c.gid, choose, "17", 120))
			req := seedReq(c.gid, choose, "17", 120)
			req["format"] = "summary"
			sum := spin(t, ts, req)
			if sum.Format != "summary" || sum.TotalBet != full.TotalBet || sum.TotalWin != full.TotalWin || sum.RTP != full.RTP || len(sum.Bets) != len(full.Bets) {
				t.Fatalf("%s %s: summary %+v differs from full totals %d/%d", c.name, choose, sum, full.TotalBet, full.TotalWin)
			}
			fg, multi := 0, 0
			for i, s := range sum.Bets {
				f := full.Bets[i]
				wantFG := false
				for _, seg := range f.Segments {
					wantFG = wantFG || len(seg.GameModes) > 1
				}
				if wantFG {
					fg++
				}
				if s.Cycles > 1 {
					multi++
				}
				if s.Segments != nil || s.Index != f.Index || s.Bet != f.Bet || s.Win != f.Win || s.IsEnd != f.IsEnd ||
					s.Cycles != len(f.Segments) || s.FG != wantFG || len(s.Hash) != 16 || normJSON(t, s.Replay) != normJSON(t, replayOf(f)) {
					t.Fatalf("%s %s bet %d: summary %s does not match the full bet", c.name, choose, s.Index, mustJSON(t, s))
				}
				code, raw := post(t, ts, "/dev/replay", map[string]any{"gid": c.gid, "betmode": 0, "segments": s.Replay})
				if code != http.StatusOK {
					t.Fatalf("%s %s bet %d: replay status %d body %s", c.name, choose, s.Index, code, raw)
				}
				var got replayResponse
				if err := json.Unmarshal(raw, &got); err != nil {
					t.Fatal(err)
				}
				// 雜湊是伺服器以原始結構序列化算的；測試這邊的結果是從 JSON 解回來的（ext 變成 map，
				// 鍵的順序不同），所以不在這裡重算，只比對重算回傳的雜湊與摘要的雜湊
				if got.Hash != s.Hash || mustJSON(t, got.Bet.Segments) != mustJSON(t, f.Segments) {
					t.Fatalf("%s %s bet %d: replay hash %s want %s", c.name, choose, s.Index, got.Hash, s.Hash)
				}
			}
			// 一般遊戲要碰到 FG；選擇類遊戲的 FG 在續段裡（每段一個 game mode），要碰到多段的局
			if fg == 0 && multi == 0 {
				t.Fatalf("%s %s: no FG or multi-cycle bet exercised", c.name, choose)
			}
		}
	}
}

// format 只接受 full、summary；summary 要靠回放輸入重算，player 與 snap 不能用。
func TestSpinFormatValidation(t *testing.T) {
	ts := newServer(t, demoLab(t))
	snap := spin(t, ts, seedReq(0, "first", "1", 1)).Bets[0].Segments[0].State.StartCoreSnapB64U
	for name, req := range map[string]map[string]any{
		"unknown": {"gid": 0, "betmode": 0, "choose": "first", "input": "seed", "value": "1", "rounds": 5, "format": "packed"},
		"player":  {"gid": 2, "betmode": 0, "choose": "player", "input": "seed", "value": "1", "rounds": 1, "format": "summary"},
		"snap":    {"gid": 0, "betmode": 0, "choose": "first", "input": "snap", "value": snap, "rounds": 1, "format": "summary"},
	} {
		if code, raw := post(t, ts, "/dev/spin", req); code != http.StatusBadRequest {
			t.Fatalf("%s: status %d body %s", name, code, raw)
		}
	}
	if resp := spin(t, ts, map[string]any{"gid": 0, "betmode": 0, "choose": "first", "input": "seed", "value": "1", "rounds": 3, "format": "full"}); resp.Format != "full" || len(resp.Bets[0].Segments) == 0 {
		t.Fatalf("format full: %+v", resp)
	}
}

// player 停在選擇點；以 /dev/next 一路選到局結束，格式與正式環境的續段相同。
func TestPlayerStopsAndNextFinishes(t *testing.T) {
	ts := newServer(t, demoLab(t))
	var b bet
	for seed := range 2000 {
		b = spin(t, ts, seedReq(2, "player", fmt.Sprint(seed), 1)).Bets[0]
		if !b.IsEnd {
			break
		}
	}
	if b.IsEnd || len(b.Segments) != 1 || len(b.Segments[0].ChooseNext) == 0 {
		t.Fatal("no seed stopped at a choice point")
	}
	seg := b.Segments[0]
	for cycle := 1; !seg.IsGameEnd; cycle++ {
		if cycle > problab.DefaultMaxSegments {
			t.Fatal("never finished")
		}
		code, raw := post(t, ts, "/dev/next", map[string]any{
			"gid": 2, "betmode": 0, "cycle": cycle, "choice": len(seg.ChooseNext) - 1,
			"choose_next": seg.ChooseNext, "cp": seg.State.Checkpoint,
		})
		if code != http.StatusOK {
			t.Fatalf("/dev/next cycle %d: status %d body %s", cycle, code, raw)
		}
		var next nextResponse
		if err := json.Unmarshal(raw, &next); err != nil {
			t.Fatal(err)
		}
		if next.Segment.Cycle != cycle || next.Segment.Choice == nil || *next.Segment.Choice != len(seg.ChooseNext)-1 {
			t.Fatalf("cycle %d: got cycle %d choice %v", cycle, next.Segment.Cycle, next.Segment.Choice)
		}
		seg = next.Segment
	}
}

// snap 回放：第 0 段完全重現（含開啟 optimal 的機台）；多段局標示只保證第 0 段。
func TestSnapReplaysFirstSegment(t *testing.T) {
	for _, c := range []struct {
		name string
		lab  *problab.Problab
		gid  int
	}{
		{"demo_0", demoLab(t), 0},
		{"demo_0 optimal", optimalNormalLab(t), 0},
		{"demo_2", demoLab(t), 2},
	} {
		ts := newServer(t, c.lab)
		batch := spin(t, ts, seedReq(c.gid, "first", "11", 300))
		partial := 0
		for _, b := range batch.Bets {
			got := spin(t, ts, map[string]any{"gid": c.gid, "betmode": 0, "choose": "first", "input": "snap", "value": b.Segments[0].State.StartCoreSnapB64U})
			if mustJSON(t, got.Bets[0].Segments[0]) != mustJSON(t, b.Segments[0]) {
				t.Fatalf("%s bet %d: segment 0 not reproduced", c.name, b.Index)
			}
			if got.PartialReplay != (len(got.Bets[0].Segments) > 1) {
				t.Fatalf("%s bet %d: partial_replay %v with %d segments", c.name, b.Index, got.PartialReplay, len(got.Bets[0].Segments))
			}
			if got.PartialReplay {
				partial++
			}
		}
		if c.gid == 2 && partial == 0 {
			t.Fatalf("%s: no multi-segment bet exercised", c.name)
		}
	}
}

// 回放這局：每段從自己的快照開始，多段局完全重現，包含 optimal 依入口抽庫的續段。
func TestReplayReproducesWholeBet(t *testing.T) {
	for _, c := range []struct {
		name string
		lab  *problab.Problab
		gid  int
	}{
		{"demo_2", demoLab(t), 2},
		{"demo_3 optimal entries", optimalEntryLab(t), 3},
	} {
		ts := newServer(t, c.lab)
		for _, choose := range []string{"first", "last"} {
			batch := spin(t, ts, seedReq(c.gid, choose, "21", 300))
			multi := 0
			for _, b := range batch.Bets {
				if len(b.Segments) == 1 {
					continue
				}
				multi++
				code, raw := post(t, ts, "/dev/replay", map[string]any{"gid": c.gid, "betmode": 0, "segments": replayOf(b)})
				if code != http.StatusOK {
					t.Fatalf("%s %s bet %d: status %d body %s", c.name, choose, b.Index, code, raw)
				}
				var got replayResponse
				if err := json.Unmarshal(raw, &got); err != nil {
					t.Fatal(err)
				}
				got.Bet.Index = b.Index
				if mustJSON(t, got.Bet) != mustJSON(t, b) {
					t.Fatalf("%s %s bet %d: replay differs", c.name, choose, b.Index)
				}
			}
			if multi == 0 {
				t.Fatalf("%s %s: no multi-segment bet exercised", c.name, choose)
			}
		}
	}
}

// 投注倍數：同一個 seed 開出同樣的盤面，投注額與贏分都乘上倍數；回放與續段沿用同一個倍數。
func TestBetMultScalesBet(t *testing.T) {
	ts := newServer(t, demoLab(t))
	withMult := func(mult int) map[string]any {
		req := seedReq(2, "first", "5", 300)
		req["betmult"] = mult
		return req
	}
	base := spin(t, ts, seedReq(2, "first", "5", 300))
	got := spin(t, ts, withMult(3))
	if base.BetMult != 1 || got.BetMult != 3 || len(got.Bets) != len(base.Bets) {
		t.Fatalf("betmult %d/%d bets %d/%d", base.BetMult, got.BetMult, len(base.Bets), len(got.Bets))
	}
	screens := func(s dto.SpinResult) string {
		var out []string
		for _, gm := range s.GameModes {
			for _, a := range gm.ActResults {
				out = append(out, fmt.Sprint(a.Screen))
			}
		}
		return strings.Join(out, "|")
	}
	multi, wins := 0, 0
	for i, b := range got.Bets {
		want := base.Bets[i]
		if b.Bet != 3*want.Bet || b.Win != 3*want.Win || len(b.Segments) != len(want.Segments) {
			t.Fatalf("bet %d: bet %d win %d segments %d, want ×3 of %d %d %d", b.Index, b.Bet, b.Win, len(b.Segments), want.Bet, want.Win, len(want.Segments))
		}
		for j, s := range b.Segments {
			if s.Bet != b.Bet || s.BetMult != 3 || screens(s) != screens(want.Segments[j]) {
				t.Fatalf("bet %d segment %d: bet %d betmult %d, or screens differ", b.Index, j, s.Bet, s.BetMult)
			}
		}
		if b.Win > 0 {
			wins++
		}
		if len(b.Segments) == 1 {
			continue
		}
		multi++
		code, raw := post(t, ts, "/dev/replay", map[string]any{"gid": 2, "betmode": 0, "betmult": 3, "segments": replayOf(b)})
		if code != http.StatusOK {
			t.Fatalf("replay bet %d: status %d body %s", b.Index, code, raw)
		}
		var rep replayResponse
		if err := json.Unmarshal(raw, &rep); err != nil {
			t.Fatal(err)
		}
		rep.Bet.Index = b.Index
		if mustJSON(t, rep.Bet) != mustJSON(t, b) {
			t.Fatalf("replay bet %d with betmult 3 differs", b.Index)
		}
	}
	if multi == 0 || wins == 0 {
		t.Fatalf("multi %d wins %d: betmult not exercised", multi, wins)
	}
}

func TestInputErrors(t *testing.T) {
	ts := newServer(t, demoLab(t))
	snap := spin(t, ts, seedReq(2, "first", "3", 1)).Bets[0].Segments[0].State.StartCoreSnapB64U
	for _, c := range []struct {
		path string
		body any
		want string
	}{
		{"/dev/spin", map[string]any{"betmode": 0, "choose": "first", "input": "seed"}, "gid is required"},
		{"/dev/spin", map[string]any{"gid": 0, "choose": "first", "input": "seed"}, "betmode is required"},
		{"/dev/spin", map[string]any{"gid": 0, "betmode": 0, "input": "seed"}, "choose is required"},
		{"/dev/spin", map[string]any{"gid": 0, "betmode": 0, "choose": "auto", "input": "seed"}, "choose must be first, last or player"},
		{"/dev/spin", map[string]any{"gid": 0, "betmode": 0, "choose": "first"}, "input is required"},
		{"/dev/spin", map[string]any{"gid": 0, "betmode": 0, "choose": "first", "input": "hex"}, "input must be seed or snap"},
		{"/dev/spin", seedReq(0, "first", "abc", 1), "invalid seed"},
		{"/dev/spin", seedReq(0, "first", "9223372036854775808", 1), "invalid seed"},
		{"/dev/spin", map[string]any{"gid": 0, "betmode": 0, "choose": "first", "input": "snap", "value": " "}, "snap must not be empty"},
		{"/dev/spin", map[string]any{"gid": 0, "betmode": 0, "choose": "first", "input": "snap", "value": "not base64url!"}, "snap must be base64url"},
		{"/dev/spin", map[string]any{"gid": 0, "betmode": 9, "choose": "first", "input": "seed"}, "betmode 9 out of range"},
		{"/dev/spin", map[string]any{"gid": 99, "betmode": 0, "choose": "first", "input": "seed"}, "gid 99 not found"},
		{"/dev/spin", map[string]any{"gid": 0, "betmode": 0, "choose": "first", "input": "seed", "seed": "1"}, "unknown field"},
		{"/dev/spin", map[string]any{"gid": 0, "betmode": 0, "betmult": 101, "choose": "first", "input": "seed"}, "betmult must be 1 to 100, got 101"},
		{"/dev/spin", map[string]any{"gid": 0, "betmode": 0, "betmult": -1, "choose": "first", "input": "seed"}, "betmult must be 1 to 100, got -1"},
		{"/dev/next", map[string]any{"gid": 2, "betmode": 0, "betmult": 101, "cycle": 1, "choice": 0, "choose_next": []int{3}}, "betmult must be 1 to 100"},
		{"/dev/replay", map[string]any{"gid": 2, "betmode": 0, "betmult": 101, "segments": []any{map[string]any{"start_b64u": snap, "cycle": 0}}}, "betmult must be 1 to 100"},
		{"/dev/spin", []byte(`{"gid": 0} {}`), "unexpected data"},
		{"/dev/next", map[string]any{"gid": 2, "betmode": 0, "cycle": 0, "choice": 0, "choose_next": []int{3}}, "cycle must be at least 1"},
		{"/dev/next", map[string]any{"gid": 2, "betmode": 0, "cycle": 1, "choice": 0}, "choose_next must not be empty"},
		{"/dev/next", map[string]any{"gid": 2, "betmode": 0, "cycle": 1, "choose_next": []int{3}}, "choice is required"},
		{"/dev/next", map[string]any{"gid": 2, "betmode": 0, "cycle": 1, "choice": 1, "choose_next": []int{3}}, "choice 1 out of range"},
		{"/dev/replay", map[string]any{"gid": 2, "betmode": 0, "segments": []any{}}, "segments must contain 1 to"},
		{"/dev/replay", map[string]any{"gid": 2, "betmode": 0, "segments": []any{map[string]any{"cycle": 0}}}, "segment 0 has no start_b64u"},
		{"/dev/replay", map[string]any{"gid": 2, "betmode": 0, "segments": []any{map[string]any{"start_b64u": snap, "cycle": 1}}}, "cycles must be 0, 1, 2"},
		{"/dev/replay", map[string]any{"gid": 2, "betmode": 0, "segments": []any{map[string]any{"start_b64u": snap, "cycle": 0, "choice": 0}}}, "segment 0 must not carry"},
		{"/dev/replay", map[string]any{"gid": 2, "betmode": 0, "segments": []any{
			map[string]any{"start_b64u": snap, "cycle": 0},
			map[string]any{"start_b64u": snap, "cycle": 1, "choose_next": []int{3}},
		}}, "choice is required"},
	} {
		code, raw := post(t, ts, c.path, c.body)
		if code != http.StatusBadRequest || !strings.Contains(string(raw), c.want) {
			t.Errorf("%s %v: status %d body %s; want 400 containing %q", c.path, c.body, code, raw, c.want)
		}
	}
}

func TestRequestLimits(t *testing.T) {
	ts := newServer(t, demoLab(t))
	huge := []byte(`{"gid": 0, "betmode": 0, "choose": "first", "input": "seed", "value": "utf8:` + strings.Repeat("x", maxBodySize) + `"}`)
	code, raw := post(t, ts, "/dev/spin", huge)
	if code != http.StatusBadRequest || !strings.Contains(string(raw), "request body exceeds") {
		t.Fatalf("huge body: status %d body %.200s", code, raw)
	}
	segs := make([]map[string]any, problab.DefaultMaxSegments+1)
	for i := range segs {
		segs[i] = map[string]any{"start_b64u": "AA", "cycle": i}
	}
	code, raw = post(t, ts, "/dev/replay", map[string]any{"gid": 2, "betmode": 0, "segments": segs})
	if code != http.StatusBadRequest || !strings.Contains(string(raw), "segments must contain 1 to 10 entries") {
		t.Fatalf("too many segments: status %d body %s", code, raw)
	}
}

// /dev/meta 只輸出畫面需要的欄位，不送出盤面產生、賠率與中獎判定的設定。
func TestMetaFieldWhitelist(t *testing.T) {
	ts := newServer(t, demoLab(t))
	res, err := ts.Client().Get(ts.URL + "/dev/meta")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var meta map[string]any
	if err := json.NewDecoder(res.Body).Decode(&meta); err != nil {
		t.Fatal(err)
	}
	keys := func(m map[string]any) string { return strings.Join(slices.Sorted(maps.Keys(m)), ",") }
	if got := keys(meta); got != "games,lang,max_bet_mult,max_rounds,max_segments,rounds,theme" {
		t.Fatalf("top-level keys %s", got)
	}
	games := meta["games"].([]any)
	if len(games) != 4 || meta["max_rounds"].(float64) != maxRounds || meta["max_segments"].(float64) != problab.DefaultMaxSegments ||
		meta["max_bet_mult"].(float64) != maxBetMult || meta["theme"] != false || meta["lang"] != "en" || meta["rounds"].(float64) != devRounds {
		t.Fatalf("meta %v", meta)
	}
	for _, g := range games {
		game := g.(map[string]any)
		if got := keys(game); got != "bet_units,fixed,gid,logic,max_win_limit,modes,name,plugin" {
			t.Fatalf("game keys %s", got)
		}
		if game["plugin"] != false {
			t.Fatalf("game %v has a plugin without DevGames", game["gid"])
		}
		for _, m := range game["modes"].([]any) {
			mode := m.(map[string]any)
			if got := keys(mode); got != "columns,rows,symbols" {
				t.Fatalf("mode keys %s", got)
			}
			if len(mode["symbols"].([]any)) == 0 || mode["columns"].(float64) < 1 || mode["rows"].(float64) < 1 {
				t.Fatalf("mode %v", mode)
			}
		}
	}
}

// plugin 標示應用端是否注入了這台的 <gid>.js；theme 標示是否注入了 theme.css。
func TestMetaMarksInjectedPlugins(t *testing.T) {
	rt := &testRouter{r: chi.NewRouter()}
	Register(rt, &svrcfg.SvrCfg{Problab: demoLab(t), Mode: svrcfg.ModeDev, DevGames: fstest.MapFS{
		"2.js":      &fstest.MapFile{Data: []byte("//")},
		"theme.css": &fstest.MapFile{Data: []byte("")},
	}})
	ts := httptest.NewServer(rt.r)
	t.Cleanup(ts.Close)
	res, err := ts.Client().Get(ts.URL + "/dev/meta")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var meta metaResponse
	if err := json.NewDecoder(res.Body).Decode(&meta); err != nil {
		t.Fatal(err)
	}
	if !meta.Theme {
		t.Fatal("theme.css injected but meta.theme is false")
	}
	for _, g := range meta.Games {
		if g.Plugin != (g.GID == 2) {
			t.Fatalf("game %d plugin %v", g.GID, g.Plugin)
		}
	}
}

// DevLang 是面板的預設介面語言，經 /dev/meta 的 lang 傳給前端；只接受 en、zh，空字串視為 en。
func TestMetaDefaultLang(t *testing.T) {
	lab := demoLab(t)
	rt := &testRouter{r: chi.NewRouter()}
	Register(rt, &svrcfg.SvrCfg{Problab: lab, Mode: svrcfg.ModeDev, DevLang: "zh"})
	ts := httptest.NewServer(rt.r)
	t.Cleanup(ts.Close)
	res, err := ts.Client().Get(ts.URL + "/dev/meta")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var meta metaResponse
	if err := json.NewDecoder(res.Body).Decode(&meta); err != nil {
		t.Fatal(err)
	}
	if meta.Lang != "zh" {
		t.Fatalf("lang %q, want zh", meta.Lang)
	}
	for _, lang := range []string{"", "en", "zh"} {
		if err := (&svrcfg.SvrCfg{Problab: lab, DevLang: lang}).Vaild(); err != nil {
			t.Fatalf("DevLang %q: %v", lang, err)
		}
	}
	if err := (&svrcfg.SvrCfg{Problab: lab, DevLang: "zh-TW"}).Vaild(); err == nil {
		t.Fatal("DevLang zh-TW accepted")
	}
}

// DevRounds 是面板的預設局數，經 /dev/meta 的 rounds 傳給前端；0 是預設的 50，其他值須在 1～maxRounds。
func TestMetaDefaultRounds(t *testing.T) {
	lab := demoLab(t)
	rt := &testRouter{r: chi.NewRouter()}
	Register(rt, &svrcfg.SvrCfg{Problab: lab, Mode: svrcfg.ModeDev, DevRounds: 300})
	ts := httptest.NewServer(rt.r)
	t.Cleanup(ts.Close)
	res, err := ts.Client().Get(ts.URL + "/dev/meta")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var meta metaResponse
	if err := json.NewDecoder(res.Body).Decode(&meta); err != nil {
		t.Fatal(err)
	}
	if meta.Rounds != 300 {
		t.Fatalf("rounds %d, want 300", meta.Rounds)
	}
	for _, n := range []int{0, 1, maxRounds} {
		if err := (&svrcfg.SvrCfg{Problab: lab, DevRounds: n}).Vaild(); err != nil {
			t.Fatalf("DevRounds %d: %v", n, err)
		}
	}
	for _, n := range []int{-1, maxRounds + 1} {
		if err := (&svrcfg.SvrCfg{Problab: lab, DevRounds: n}).Vaild(); err == nil {
			t.Fatalf("DevRounds %d accepted", n)
		}
	}
}
