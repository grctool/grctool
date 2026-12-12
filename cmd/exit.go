// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0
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

package cmd

import (
	"errors"

	"github.com/spf13/cobra"
)

// Exit codes shared by commands that follow the GRCTool convention.
const (
	// ExitOK means every task succeeded.
	ExitOK = 0
	// ExitPartialFailure means some tasks failed and the rest ran.
	ExitPartialFailure = 1
	// ExitConfigError means the configuration or a flag value is invalid.
	ExitConfigError = 2
)

// ExitError carries a process exit code out of a command. The main package
// exits with Code instead of the generic failure code.
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string { return e.Err.Error() }
func (e *ExitError) Unwrap() error { return e.Err }

// configError marks err as a configuration error (exit code 2).
func configError(err error) error {
	if err == nil {
		return nil
	}
	return &ExitError{Code: ExitConfigError, Err: err}
}

// ExitCodeFor returns the process exit code for an error from Execute.
// Errors without an ExitError use 1.
func ExitCodeFor(err error) int {
	if err == nil {
		return ExitOK
	}
	var ee *ExitError
	if errors.As(err, &ee) {
		return ee.Code
	}
	return ExitPartialFailure
}

// configFlagError reports a bad flag or flag value as a config error. Set it
// on a command with SetFlagErrorFunc; subcommands inherit it.
func configFlagError(_ *cobra.Command, err error) error { return configError(err) }

// configArgs wraps a positional-argument validator so a bad argument count is
// a config error.
func configArgs(v cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error { return configError(v(cmd, args)) }
}
