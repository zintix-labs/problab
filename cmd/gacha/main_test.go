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

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/zintix-labs/problab/gachabin"
	"github.com/zintix-labs/problab/sdk/sampler"
)

func writeLegacy(t *testing.T, path string, weights []float64) *sampler.AliasTableF64 {
	t.Helper()
	table := sampler.BuildAliasTableF64(weights)
	raw, err := json.Marshal(map[string]any{"picker": table, "seed_len": 16})
	if err != nil {
		t.Fatal(err)
	}
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = enc.Close() }()
	if err := os.WriteFile(path, enc.EncodeAll(raw, nil), 0o644); err != nil {
		t.Fatal(err)
	}
	return table
}

// migrate 在原檔旁寫出 gacha.bin，保留原檔；內容相同時不重寫，不同時要 -force。
func TestMigrate(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "bonus.json.zst")
	table := writeLegacy(t, src, []float64{1, 2, 3})
	dst := filepath.Join(dir, "bonus.bin")

	var out bytes.Buffer
	if err := run([]string{"migrate", "-snapshot-format", "fmt/a", src}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "wrote") {
		t.Fatalf("output %q", out.String())
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	want, err := gachabin.Encode(table, 16, "fmt/a")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("migrated file differs from encoding the same table")
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatal("the source file was removed")
	}
	if info, err := os.Stat(dst); err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("target mode %v: %v", info.Mode(), err)
	}

	out.Reset()
	if err := run([]string{"migrate", "-snapshot-format", "fmt/a", src}, &out); err != nil || !strings.Contains(out.String(), "unchanged") {
		t.Fatalf("rerun: %q %v", out.String(), err)
	}
	if err := run([]string{"migrate", "-snapshot-format", "fmt/b", src}, &out); err == nil || !strings.Contains(err.Error(), "-force") {
		t.Fatalf("conflict: %v", err)
	}
	if err := run([]string{"migrate", "-snapshot-format", "fmt/b", "-force", src}, &out); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(dst)
	f, err := gachabin.Parse(got)
	if err != nil || f.SnapshotFormat != gachabin.SnapshotFormatID("fmt/b") {
		t.Fatalf("forced rewrite: %+v %v", f, err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Fatalf("temporary files left behind: %v", entries)
	}
}

func TestMigrateArguments(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "gacha.json.zst")
	writeLegacy(t, src, []float64{1, 1})
	for _, args := range [][]string{
		{"migrate", src},
		{"migrate", "-snapshot-format", "x", "-no-snapshot-format", src},
		{"migrate", "-snapshot-format", "x"},
		{"migrate", "-no-snapshot-format", filepath.Join(dir, "gacha.bin")},
		{"unknown"},
		{},
	} {
		if err := run(args, &bytes.Buffer{}); err == nil {
			t.Errorf("run(%q) succeeded", args)
		}
	}
	if err := run([]string{"migrate", "-no-snapshot-format", src}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "gacha.bin"))
	if f, err := gachabin.Parse(data); err != nil || !f.SnapshotFormat.Unspecified() {
		t.Fatalf("-no-snapshot-format: %+v %v", f, err)
	}
}

func TestInspect(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "gacha.json.zst")
	writeLegacy(t, src, []float64{1, 2})
	if err := run([]string{"migrate", "-snapshot-format", "fmt/a", src}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "gacha.bin")
	var out bytes.Buffer
	if err := run([]string{"inspect", "-snapshot-format", "fmt/a", bin}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"entries          2", "seed_len         16", "seed bank bytes  32", "snapshot format matches"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output %q lacks %q", out.String(), want)
		}
	}
	if err := run([]string{"inspect", "-snapshot-format", "fmt/b", bin}, &out); err == nil {
		t.Fatal("inspect accepted a different snapshot format")
	}
	if err := run([]string{"inspect", src}, &out); err == nil || !strings.Contains(err.Error(), "migrate") {
		t.Fatalf("inspect of a legacy file: %v", err)
	}
}
