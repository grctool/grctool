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

package logger

import (
	"context"
	"time"
)

// noopLogger is a Logger that discards everything. It is returned by the
// package-level WithComponent before the global logger is initialized, so
// callers never have to nil-check the result.
type noopLogger struct{}

// NewNoop returns a Logger that discards all output.
func NewNoop() Logger { return noopLogger{} }

func (noopLogger) Trace(string, ...Field)               {}
func (noopLogger) Debug(string, ...Field)               {}
func (noopLogger) Info(string, ...Field)                {}
func (noopLogger) Warn(string, ...Field)                {}
func (noopLogger) Error(string, ...Field)               {}
func (n noopLogger) WithFields(...Field) Logger         { return n }
func (n noopLogger) WithContext(context.Context) Logger { return n }
func (n noopLogger) WithComponent(string) Logger        { return n }
func (noopLogger) TraceOperation(string) Tracer         { return &noopTracer{start: time.Now()} }
func (n noopLogger) RequestLogger(string) Logger        { return n }
func (noopLogger) DumpJSON(interface{}, string)         {}
func (noopLogger) Timing(string) TimingLogger           { return noopTimingLogger{} }

type noopTracer struct{ start time.Time }

func (*noopTracer) Step(string, ...Field)     {}
func (*noopTracer) Success(...Field)          {}
func (*noopTracer) Error(error, ...Field)     {}
func (t *noopTracer) Duration() time.Duration { return time.Since(t.start) }

type noopTimingLogger struct{}

func (noopTimingLogger) Mark(string, ...Field) {}
func (noopTimingLogger) Complete(...Field)     {}
func (noopTimingLogger) Abandon(string)        {}
