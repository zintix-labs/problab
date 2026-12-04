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
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/zintix-labs/problab/sdk/core"
	"github.com/zintix-labs/problab/sdk/sampler"
)

func testTable() *sampler.AliasTableF64 {
	return sampler.BuildAliasTableF64([]float64{1, 2, 3, 4, 0.5})
}

// 檔頭與兩個區段的位元組排法是對外的格式契約，逐欄位固定。
func TestEncodeLayout(t *testing.T) {
	table := testTable()
	data, err := Encode(table, 16, "fmt/a")
	if err != nil {
		t.Fatal(err)
	}
	n := table.Size
	if len(data) != 64+12*n {
		t.Fatalf("length %d, want %d", len(data), 64+12*n)
	}
	if string(data[0:8]) != "PLGACHA\x00" {
		t.Fatalf("magic %q", data[0:8])
	}
	if v := binary.LittleEndian.Uint32(data[8:12]); v != 1 {
		t.Fatalf("version %d", v)
	}
	if v := binary.LittleEndian.Uint32(data[12:16]); v != 16 {
		t.Fatalf("seed_len %d", v)
	}
	if v := binary.LittleEndian.Uint64(data[16:24]); v != uint64(n) {
		t.Fatalf("size %d", v)
	}
	sum := sha256.Sum256([]byte("fmt/a"))
	if !bytes.Equal(data[24:32], sum[:8]) {
		t.Fatalf("snapshot format id %x", data[24:32])
	}
	if !bytes.Equal(data[32:64], make([]byte, 32)) {
		t.Fatal("reserved bytes are not zero")
	}
	for i := range n {
		if got := math.Float64frombits(binary.LittleEndian.Uint64(data[64+8*i:])); got != table.Prob[i] {
			t.Fatalf("prob[%d] = %v, want %v", i, got, table.Prob[i])
		}
		if got := binary.LittleEndian.Uint32(data[64+8*n+4*i:]); int(got) != table.Aliases[i] {
			t.Fatalf("aliases[%d] = %d, want %d", i, got, table.Aliases[i])
		}
	}
	unspecified, err := Encode(table, 16, "")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(unspecified[24:32], make([]byte, 8)) {
		t.Fatal("an empty snapshot format is not recorded as zero")
	}
}

// Parse 回傳的區段是輸入的切片，解回的 alias 表與寫入的完全相同。
func TestParseRoundTrip(t *testing.T) {
	table := testTable()
	data, err := Encode(table, 16, "fmt/a")
	if err != nil {
		t.Fatal(err)
	}
	f, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if f.SeedLen != 16 || f.Size != table.Size || f.SnapshotFormat != SnapshotFormatID("fmt/a") {
		t.Fatalf("header %+v", f)
	}
	if &f.Prob[0] != &data[64] || &f.Aliases[0] != &data[64+8*table.Size] {
		t.Fatal("sections are copies, not views of the input")
	}
	got, err := f.AliasTable()
	if err != nil {
		t.Fatal(err)
	}
	for i := range table.Size {
		if math.Float64bits(got.Prob[i]) != math.Float64bits(table.Prob[i]) || got.Aliases[i] != table.Aliases[i] {
			t.Fatalf("entry %d differs", i)
		}
	}
}

// Table 抽樣的結果與消耗的亂數和原本的 AliasTableF64 相同。
func TestTablePicksLikeAliasTable(t *testing.T) {
	table := sampler.BuildAliasTableF64([]float64{5, 1, 0, 3, 2, 8, 1})
	data, err := Encode(table, 4, "")
	if err != nil {
		t.Fatal(err)
	}
	f, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	view, err := f.Table()
	if err != nil {
		t.Fatal(err)
	}
	newCore := func() *core.Core {
		rng, err := core.Default().New(core.EncodeInt64Seed(42))
		if err != nil {
			t.Fatal(err)
		}
		return core.New(rng)
	}
	a, b := newCore(), newCore()
	for i := range 10000 {
		if x, y := table.Pick(a), view.Pick(b); x != y {
			t.Fatalf("pick %d: %d vs %d", i, x, y)
		}
	}
	if a.Uint64() != b.Uint64() {
		t.Fatal("the two tables consumed different amounts of randomness")
	}
}

func TestParseRejects(t *testing.T) {
	valid, err := Encode(testTable(), 16, "")
	if err != nil {
		t.Fatal(err)
	}
	mutate := func(f func([]byte) []byte) []byte { return f(append([]byte(nil), valid...)) }
	for _, c := range []struct {
		name string
		data []byte
		want string
	}{
		{"short", valid[:10], "shorter than"},
		{"magic", mutate(func(b []byte) []byte { b[0] = 'X'; return b }), "bad magic"},
		{"version", mutate(func(b []byte) []byte { b[8] = 2; return b }), "unsupported version 2"},
		{"reserved", mutate(func(b []byte) []byte { b[40] = 1; return b }), "reserved"},
		{"seed_len", mutate(func(b []byte) []byte { binary.LittleEndian.PutUint32(b[12:], 0); return b }), "seed_len"},
		{"size zero", mutate(func(b []byte) []byte { binary.LittleEndian.PutUint64(b[16:], 0); return b }), "size must be > 0"},
		{"size huge", mutate(func(b []byte) []byte { binary.LittleEndian.PutUint64(b[16:], math.MaxUint64); return b }), "out of range"},
		{"truncated", valid[:len(valid)-1], "want"},
		{"trailing", append(append([]byte(nil), valid...), 0), "want"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := Parse(c.data)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %v, want it to mention %q", err, c.want)
			}
		})
	}
}

// 檔頭正確但區段內容不合法時，Table 與 AliasTable 都拒絕。
func TestTableRejectsBadEntries(t *testing.T) {
	valid, err := Encode(testTable(), 16, "")
	if err != nil {
		t.Fatal(err)
	}
	n := testTable().Size
	for name, f := range map[string]func([]byte){
		"probability": func(b []byte) { binary.LittleEndian.PutUint64(b[64:], math.Float64bits(1.5)) },
		"nan":         func(b []byte) { binary.LittleEndian.PutUint64(b[64:], math.Float64bits(math.NaN())) },
		"alias":       func(b []byte) { binary.LittleEndian.PutUint32(b[64+8*n:], uint32(n)) },
	} {
		t.Run(name, func(t *testing.T) {
			data := append([]byte(nil), valid...)
			f(data)
			parsed, err := Parse(data)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := parsed.Table(); err == nil {
				t.Fatal("Table accepted a bad entry")
			}
			if _, err := parsed.AliasTable(); err == nil {
				t.Fatal("AliasTable accepted a bad entry")
			}
		})
	}
}

func TestEncodeRejects(t *testing.T) {
	for name, c := range map[string]struct {
		table   *sampler.AliasTableF64
		seedLen int
	}{
		"nil":       {nil, 8},
		"empty":     {&sampler.AliasTableF64{}, 8},
		"dimension": {&sampler.AliasTableF64{Size: 2, Prob: []float64{1}, Aliases: []int{0, 0}}, 8},
		"prob":      {&sampler.AliasTableF64{Size: 1, Prob: []float64{-0.1}, Aliases: []int{0}}, 8},
		"alias":     {&sampler.AliasTableF64{Size: 1, Prob: []float64{1}, Aliases: []int{1}}, 8},
		"seed_len":  {testTable(), 0},
	} {
		if _, err := Encode(c.table, c.seedLen, ""); err == nil {
			t.Errorf("%s: Encode accepted invalid input", name)
		}
	}
	if math.MaxInt > math.MaxUint32 {
		wide := uint64(math.MaxUint32) + 1
		big := int(wide)
		if _, err := Encode(testTable(), big, ""); err == nil {
			t.Error("Encode accepted a seed_len that does not fit in u32")
		}
	}
}

func TestCheckSnapshotFormat(t *testing.T) {
	for _, c := range []struct {
		file, runtime string
		ok            bool
	}{
		{"fmt/a", "fmt/a", true},
		{"", "fmt/a", true},
		{"", "", true},
		{"fmt/a", "fmt/b", false},
		{"fmt/a", "", false},
	} {
		data, err := Encode(testTable(), 16, c.file)
		if err != nil {
			t.Fatal(err)
		}
		f, err := Parse(data)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.CheckSnapshotFormat(c.runtime); (err == nil) != c.ok {
			t.Errorf("file %q runtime %q: error %v", c.file, c.runtime, err)
		}
	}
}

func legacyFile(t *testing.T, table *sampler.AliasTableF64, seedLen int) []byte {
	t.Helper()
	raw, err := json.Marshal(legacyGacha{Picker: table, SeedLen: seedLen})
	if err != nil {
		t.Fatal(err)
	}
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = enc.Close() }()
	return enc.EncodeAll(raw, nil)
}

// 舊格式轉換後，表、筆數與 seed_len 逐位元組保留，等同直接 Encode 同一張表。
func TestFromLegacyIsLossless(t *testing.T) {
	table := testTable()
	got, err := FromLegacy(bytes.NewReader(legacyFile(t, table, 16)), "fmt/a")
	if err != nil {
		t.Fatal(err)
	}
	want, err := Encode(table, 16, "fmt/a")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("converted file differs from encoding the same table")
	}
}

func TestFromLegacyRejects(t *testing.T) {
	if _, err := FromLegacy(bytes.NewReader([]byte("not zstd")), ""); err == nil {
		t.Fatal("accepted a non-zstd file")
	}
	bad := legacyFile(t, &sampler.AliasTableF64{Size: 1, Prob: []float64{1}, Aliases: []int{3}}, 16)
	if _, err := FromLegacy(bytes.NewReader(bad), ""); err == nil {
		t.Fatal("accepted an invalid legacy table")
	}
	enc, _ := zstd.NewWriter(nil)
	noPicker := enc.EncodeAll([]byte(`{"seed_len":16}`), nil)
	_ = enc.Close()
	if _, err := FromLegacy(bytes.NewReader(noPicker), ""); err == nil || !strings.Contains(err.Error(), "no picker") {
		t.Fatalf("error %v", err)
	}
}

// 把舊格式交給 Parse 時，錯誤訊息指出要轉檔。
func TestParseNamesLegacyFiles(t *testing.T) {
	old := legacyFile(t, testTable(), 16)
	if !IsLegacy(old) {
		t.Fatal("IsLegacy does not recognize a legacy file")
	}
	for _, data := range [][]byte{old, old[:8]} {
		if _, err := Parse(data); err == nil || !strings.Contains(err.Error(), "migrate") {
			t.Fatalf("error %v, want a pointer to the migration", err)
		}
	}
}

func TestMigratedName(t *testing.T) {
	for in, want := range map[string]string{
		"gacha.json.zst":         "gacha.bin",
		"bonus.json.zst": "bonus.bin",
		"a/b/gacha.json.zst":     "a/b/gacha.bin",
	} {
		if got, err := MigratedName(in); err != nil || got != want {
			t.Errorf("MigratedName(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"gacha.bin", ".json.zst", "a/.json.zst", "gacha.json"} {
		if _, err := MigratedName(in); err == nil {
			t.Errorf("MigratedName(%q) accepted a name without a stem or suffix", in)
		}
	}
}
