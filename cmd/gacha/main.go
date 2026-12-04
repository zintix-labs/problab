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

// Command gacha converts and inspects optimal gacha files.
//
//	gacha migrate -snapshot-format <format> [-force] <gacha.json.zst files>
//	gacha migrate -no-snapshot-format [-force] <gacha.json.zst files>
//	gacha inspect [-snapshot-format <format>] <gacha.bin files>
//
// migrate writes each retired gacha.json.zst as a gacha.bin next to it, named by
// replacing .json.zst with .bin (gacha.json.zst → gacha.bin). The alias table and
// seed length are copied unchanged; the snapshot format of the PRNG that produced
// the seed bank is recorded in the header and checked when the file is loaded.
// An existing target with the same content is left alone; one with different
// content is an error unless -force is given. The source file is kept.
//
// inspect validates gacha.bin files and prints their header. With
// -snapshot-format it also checks the recorded format.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/zintix-labs/problab/gachabin"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "gacha:", err)
		os.Exit(1)
	}
}

const usage = `usage:
  gacha migrate -snapshot-format <format> [-force] <gacha.json.zst files>
  gacha migrate -no-snapshot-format [-force] <gacha.json.zst files>
  gacha inspect [-snapshot-format <format>] <gacha.bin files>`

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("no command given\n%s", usage)
	}
	switch args[0] {
	case "migrate":
		return runMigrate(args[1:], out)
	case "inspect":
		return runInspect(args[1:], out)
	default:
		return fmt.Errorf("unknown command %q\n%s", args[0], usage)
	}
}

func runMigrate(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	format := fs.String("snapshot-format", "", "snapshot format of the PRNG that produced the seed banks (Problab.SnapshotFormat)")
	noFormat := fs.Bool("no-snapshot-format", false, "record no snapshot format: the runtime will not check it")
	force := fs.Bool("force", false, "overwrite a target gacha.bin whose content differs")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if (*format == "") == !*noFormat {
		return errors.New("migrate: give exactly one of -snapshot-format <format> and -no-snapshot-format")
	}
	if fs.NArg() == 0 {
		return errors.New("migrate: no files given")
	}
	for _, src := range fs.Args() {
		result, err := migrateFile(src, *format, *force)
		if err != nil {
			return fmt.Errorf("migrate %s: %w", src, err)
		}
		if _, err := fmt.Fprintln(out, result); err != nil {
			return err
		}
	}
	return nil
}

// migrateFile converts one file and reports what it did.
func migrateFile(src, format string, force bool) (string, error) {
	name, err := gachabin.MigratedName(filepath.Base(src))
	if err != nil {
		return "", err
	}
	dst := filepath.Join(filepath.Dir(src), name)
	f, err := os.Open(src)
	if err != nil {
		return "", err
	}
	data, err := gachabin.FromLegacy(f, format)
	_ = f.Close()
	if err != nil {
		return "", err
	}
	parsed, err := gachabin.Parse(data)
	if err != nil {
		return "", fmt.Errorf("verify converted file: %w", err)
	}
	if _, err := parsed.Table(); err != nil {
		return "", fmt.Errorf("verify converted file: %w", err)
	}

	existing, err := os.ReadFile(dst)
	switch {
	case err == nil && bytes.Equal(existing, data):
		return fmt.Sprintf("unchanged  %s", dst), nil
	case err == nil && !force:
		return "", fmt.Errorf("%s exists with different content (use -force to overwrite)", dst)
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return "", err
	}
	if err := writeAtomic(dst, data); err != nil {
		return "", err
	}
	return fmt.Sprintf("wrote      %s  (%d entries, seed_len %d, snapshot format %s)", dst, parsed.Size, parsed.SeedLen, parsed.SnapshotFormat), nil
}

// writeAtomic writes data to a temporary file in the target directory, syncs
// it and renames it into place, so readers never see a partial file.
func writeAtomic(dst string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".gacha-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, dst)
}

func runInspect(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	format := fs.String("snapshot-format", "", "check the recorded snapshot format against this one")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return errors.New("inspect: no files given")
	}
	for _, path := range fs.Args() {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		f, err := gachabin.Parse(data)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if _, err := f.Table(); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		status := "ok"
		if *format != "" {
			if err := f.CheckSnapshotFormat(*format); err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			if f.SnapshotFormat.Unspecified() {
				status = "ok (no snapshot format recorded; not checked)"
			} else {
				status = "ok (snapshot format matches)"
			}
		}
		if _, err := fmt.Fprintf(out, "%s\n  version          %d\n  entries          %d\n  seed_len         %d\n  seed bank bytes  %d\n  snapshot format  %s\n  %s\n",
			path, gachabin.Version, f.Size, f.SeedLen, int64(f.Size)*int64(f.SeedLen), f.SnapshotFormat, status); err != nil {
			return err
		}
	}
	return nil
}
