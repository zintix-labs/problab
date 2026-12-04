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

package demo

import (
	"github.com/zintix-labs/problab"
	"github.com/zintix-labs/problab/catalog"
	"github.com/zintix-labs/problab/demo/demo_configs"
	"github.com/zintix-labs/problab/demo/demo_logic"
	"github.com/zintix-labs/problab/sdk/core"
)

// OptimalDir is the conventional local-only demo optimal output root.
// Generated gacha pairs in this directory are intentionally not versioned.
const OptimalDir = "demo/optimal"

func New() (*catalog.Catalog, error) {
	return catalog.New(demo_configs.FS)
}

func NewProbLab() (*problab.Problab, error) {
	return newProbLab()
}

// NewProbLabWithOptimalDir builds the demo lab against optimal gacha pairs on
// disk instead of running unoptimized. Point root at the optimizer output —
// cmd/opt publishes each bet mode at
// <output.directory>/gacha/game_<gid>/mode_<mode>/<id>/ — set use_optimal and
// each bet mode's modes[i].start.dist/bank paths (relative to root) in the game
// config, and the lab maps the gachas and seed banks through mmap. This is how
// you exercise an optimizer run end to end without wiring problab.NewAuto by
// hand.
func NewProbLabWithOptimalDir(root string) (*problab.Problab, error) {
	return newProbLab(problab.WithOptimalDir(root))
}

// NewProbLabForDev builds the demo lab for the ProbLab Dev panel (cmd/dev). It
// uses the same PRNG factory, configs and logics as NewProbLab, but assembles
// with New, RegisterAll and Freeze instead of NewAuto: NewAuto preloads every
// game's optimal artifact at startup, while this loads each game's artifact on
// its first spin. A project with optimal games passes the same optimal option
// as its production lab.
func NewProbLabForDev() (*problab.Problab, error) {
	lab, err := problab.New(
		core.Default(),
		problab.Configs(demo_configs.FS),
		problab.Logics(demo_logic.Logics),
	)
	if err != nil {
		return nil, err
	}
	if err := lab.RegisterAll(); err != nil {
		_ = lab.Close()
		return nil, err
	}
	lab.Freeze()
	return lab, nil
}

func newProbLab(opts ...problab.ProblabOption) (*problab.Problab, error) {
	return problab.NewAuto(
		core.Default(),
		problab.Configs(demo_configs.FS),
		problab.Logics(demo_logic.Logics),
		opts...,
	)
}
