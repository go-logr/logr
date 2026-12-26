//go:build go1.21

/*
Copyright 2023 The logr Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package logr

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"runtime"
	"strings"
	"testing"

	"github.com/go-logr/logr/internal/testhelp"
)

func TestToSlogHandler(t *testing.T) {
	t.Run("from simple Logger", func(t *testing.T) {
		logger := New(&testLogSink{})
		handler := ToSlogHandler(logger)
		if _, ok := handler.(*slogHandler); !ok {
			t.Errorf("expected type *slogHandler, got %T", handler)
		}
	})

	t.Run("from slog-enabled Logger", func(t *testing.T) {
		logger := New(&testSlogSink{})
		handler := ToSlogHandler(logger)
		if _, ok := handler.(*slogHandler); !ok {
			t.Errorf("expected type *slogHandler, got %T", handler)
		}
	})

	t.Run("from slogSink Logger", func(t *testing.T) {
		logger := New(&slogSink{handler: slog.NewJSONHandler(os.Stderr, nil)})
		handler := ToSlogHandler(logger)
		if _, ok := handler.(*slog.JSONHandler); !ok {
			t.Errorf("expected type *slog.JSONHandler, got %T", handler)
		}
	})
}

func TestToSlogHandlerPreservesName(t *testing.T) {
	for _, tc := range []struct {
		name    string
		convert func(Logger) *slog.Logger
	}{
		{"handler", func(l Logger) *slog.Logger { return slog.New(ToSlogHandler(l)) }},
		{"context", func(l Logger) *slog.Logger { return FromContextAsSlogLogger(NewContext(context.Background(), l)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			base := FromSlogHandler(slog.NewJSONHandler(&buf, debugWithoutTime))
			named := base.WithName("review").WithName("rank").WithValues("run", 17)
			tc.convert(named).WithGroup("group").Warn("message", "key", "value")
			want := `{"level":"WARN","msg":"message","run":17,"logger":"review/rank","group":{"key":"value"}}`
			if got := strings.TrimSpace(buf.String()); got != want {
				t.Errorf("got %s, want %s", got, want)
			}
		})
	}
}

type testLogValuer func() slog.Value

func (v testLogValuer) LogValue() slog.Value { return v() }

func TestToSlogHandlerEmptyAttributeKeys(t *testing.T) {
	for _, tc := range []struct {
		name string
		attr slog.Attr
		want string
	}{
		{"string", slog.String("", "value"), `,"":"value"`},
		{"empty_string", slog.String("", ""), `,"":""`},
		{"zero_integer", slog.Int("", 0), `,"":0`},
		{"false", slog.Bool("", false), `,"":false`},
		{"slice", slog.Any("", []string{"value"}), `,"":["value"]`},
		{"named_nil", slog.Any("named", nil), `,"named":null`},
		{"zero_attr", slog.Attr{}, ""},
		{"resolved_value", slog.Any("", testLogValuer(func() slog.Value {
			return slog.StringValue("value")
		})), `,"":"value"`},
		{"resolved_nil", slog.Any("", testLogValuer(func() slog.Value {
			return slog.Value{}
		})), ""},
		{"inline_group", slog.Group("", slog.String("", "value")), `,"":"value"`},
		{"named_group", slog.Group("group", slog.String("", "value")), `,"group":"value"`},
		{"empty_group", slog.Group("group", slog.Attr{}), ""},
	} {
		for _, with := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/with=%t", tc.name, with), func(t *testing.T) {
				var buffer bytes.Buffer
				sink := &passthruLogSink{handler: slog.NewJSONHandler(&buffer, debugWithoutTime)}
				logger := slog.New(ToSlogHandler(New(sink)))
				if with {
					logger.With(tc.attr).Info("message")
				} else {
					logger.LogAttrs(context.Background(), slog.LevelInfo, "message", tc.attr)
				}
				want := `{"level":"INFO","msg":"message"` + tc.want + "}\n"
				if got := buffer.String(); got != want {
					t.Errorf("got %s, want %s", got, want)
				}
			})
		}
	}
}

func TestFromSlogHandler(t *testing.T) {
	t.Run("from slog Handler", func(t *testing.T) {
		handler := slog.NewJSONHandler(os.Stderr, nil)
		logger := FromSlogHandler(handler)
		if _, ok := logger.sink.(*slogSink); !ok {
			t.Errorf("expected type *slogSink, got %T", logger.sink)
		}
	})

	t.Run("from simple slogHandler Handler", func(t *testing.T) {
		handler := &slogHandler{sink: &testLogSink{}}
		logger := FromSlogHandler(handler)
		if _, ok := logger.sink.(*testLogSink); !ok {
			t.Errorf("expected type *testSlogSink, got %T", logger.sink)
		}
	})

	t.Run("from discard slogHandler Handler", func(t *testing.T) {
		handler := &slogHandler{}
		logger := FromSlogHandler(handler)
		if logger != Discard() {
			t.Errorf("expected type *testSlogSink, got %T", logger.sink)
		}
	})
}

var debugWithoutTime = &slog.HandlerOptions{
	ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == "time" {
			return slog.Attr{}
		}
		return a
	},
	Level: slog.LevelDebug,
}

func TestWithCallDepth(t *testing.T) {
	debugWithCaller := *debugWithoutTime
	debugWithCaller.AddSource = true
	var buffer bytes.Buffer
	logger := FromSlogHandler(slog.NewTextHandler(&buffer, &debugWithCaller))

	logHelper := func(logger Logger) {
		logger.WithCallDepth(1).Info("hello")
	}

	logHelper(logger)
	_, file, line, _ := runtime.Caller(0)
	expectedSource := fmt.Sprintf("%s:%d", path.Base(file), line-1)
	actual := buffer.String()
	if !strings.Contains(actual, expectedSource) {
		t.Errorf("expected log entry with %s as caller source code location, got instead:\n%s", expectedSource, actual)
	}
}

func TestRunSlogTestsOnNaiveSlogHandler(t *testing.T) {
	// This proves that slogHandler passes slog's own tests when given a
	// LogSink which does not implement SlogSink.
	exceptions := []string{
		// logr sinks handle time themselves
		"a Handler should ignore a zero Record.Time",
		// slogHandler does not do groups "properly", so these all fail with
		// "missing group".  It's looking for `"G":{"a":"b"}` and getting
		// `"G.a": "b"`.
		//
		// NOTE: These make a weird coupling to Go versions. Newer Go versions
		// don't need some of these exceptions, but older ones do. It's unclear
		// if that is because something changed in slog or if the test was
		// removed.
		"a Handler should handle Group attributes",
		"a Handler should handle the WithGroup method",
		"a Handler should handle multiple WithGroup and WithAttr calls",
		"a Handler should not output groups for an empty Record",
		"a Handler should not output groups if there are no attributes",
		"a Handler should not output nested groups if there are no attributes",
		"a Handler should call Resolve on attribute values in groups",
		"a Handler should call Resolve on attribute values in groups from WithAttrs",
	}
	testhelp.RunSlogTests(t, func(buffer *bytes.Buffer) slog.Handler {
		// We want a known-good Logger that emits JSON but is not a slogHandler
		// or SlogSink (since those get special treatment).  We can trust that
		// the slog JSONHandler works.
		handler := slog.NewJSONHandler(buffer, nil)
		sink := &passthruLogSink{handler: handler} // passthruLogSink does not implement SlogSink.
		logger := New(sink)
		return ToSlogHandler(logger)
	}, exceptions...)
}

func TestRunSlogTestsOnEnlightenedSlogHandler(t *testing.T) {
	// This proves that slogHandler passes slog's own tests when given a
	// LogSink which implements SlogSink.
	exceptions := []string{}
	testhelp.RunSlogTests(t, func(buffer *bytes.Buffer) slog.Handler {
		// We want a known-good Logger that emits JSON and implements SlogSink,
		// to cover those paths.  We can trust that the slog JSONHandler works.
		handler := slog.NewJSONHandler(buffer, nil)
		sink := &passthruSlogSink{handler: handler} // passthruSlogSink implements SlogSink.
		logger := New(sink)
		return ToSlogHandler(logger)
	}, exceptions...)
}

func TestSlogSinkOnDiscard(_ *testing.T) {
	// Compile-test
	logger := slog.New(ToSlogHandler(Discard()))
	logger.WithGroup("foo").With("x", 1).Info("hello")
}

func TestConversion(t *testing.T) {
	d := Discard()
	d2 := FromSlogHandler(ToSlogHandler(d))
	expectEqual(t, d, d2)

	e := Logger{}
	e2 := FromSlogHandler(ToSlogHandler(e))
	expectEqual(t, e, e2)

	text := slog.NewTextHandler(io.Discard, nil)
	text2 := ToSlogHandler(FromSlogHandler(text))
	expectEqual(t, text, text2)

	text3 := ToSlogHandler(FromSlogHandler(text).V(1))
	if handler, ok := text3.(interface {
		GetLevel() slog.Level
	}); ok {
		expectEqual(t, handler.GetLevel(), slog.Level(1))
	} else {
		t.Errorf("Expected a slogHandler which implements V(1), got instead: %T %+v", text3, text3)
	}
}

func expectEqual(t *testing.T, expected, actual any) {
	if expected != actual {
		t.Helper()
		t.Errorf("Expected %T %+v, got instead: %T %+v", expected, expected, actual, actual)
	}
}
