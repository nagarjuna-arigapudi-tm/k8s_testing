package engine

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
)

// Logging level, declared in config.yaml as `logLevel:` and overridable with
// HELM_TEST_LOG_LEVEL.
//
// The sibling helmTests suite once had a HELM_TEST_LOG_LEVEL that had decayed
// into a no-op the wrapper script still advertised. This one is wired to real
// output, and every level is reachable:
//
//	silent  nothing - only Go's own test results
//	error   render failures
//	warn    + skipped values files                      (default)
//	info    + one line per helm render, and the manifest count
//	debug   + the full helm command line for every render
//
// This is ordinary diagnostic logging about what the RUN did. The per-check
// audit trail is a separate thing with its own switch - see audit.go - because
// "record what every check compared" is not a verbosity setting, and tying it to
// one would mean choosing between an audit trail and quiet logs.
type LogLevel int

const (
	LogSilent LogLevel = iota
	LogError
	LogWarn
	LogInfo
	LogDebug
)

var logLevelNames = map[string]LogLevel{
	"silent":  LogSilent,
	"none":    LogSilent,
	"off":     LogSilent,
	"error":   LogError,
	"warn":    LogWarn,
	"warning": LogWarn,
	"info":    LogInfo,
	"debug":   LogDebug,
}

// KnownLogLevels lists the accepted names, for error messages and validation.
func KnownLogLevels() []string {
	out := make([]string, 0, len(logLevelNames))
	for k := range logLevelNames {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (l LogLevel) Label() string {
	switch l {
	case LogError:
		return "ERROR"
	case LogWarn:
		return "WARNING"
	case LogInfo:
		return "INFO"
	case LogDebug:
		return "DEBUG"
	}
	return "LOG"
}

// ParseLogLevel maps a name to a level. An unknown name is an error rather than
// a silent fallback - a typo in config.yaml should not quietly turn logging off.
func ParseLogLevel(name string) (LogLevel, error) {
	l, ok := logLevelNames[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return LogWarn, fmt.Errorf("log level %q is not one of %s", name, strings.Join(KnownLogLevels(), ", "))
	}
	return l, nil
}

// currentLevel gates emission; logSink decides where an emitted line goes.
//
// CONCURRENCY: logAt may be called from parallel subtests, so every write goes
// through sinkMu. A custom sink installed via SetLogSink is covered by the same
// lock.
var (
	sinkMu       sync.Mutex
	currentLevel = LogWarn
	logSink      = stderrSink
)

func stderrSink(l LogLevel, msg string) {
	fmt.Fprintf(os.Stderr, "schemacheck: %s: %s\n", l.Label(), msg)
}

// SetLogLevel sets the active level. Returns the previous one so a caller can
// restore it.
func SetLogLevel(l LogLevel) LogLevel {
	prev := currentLevel
	currentLevel = l
	return prev
}

// logAt emits when the level is enabled. Callers pass the bare message; the
// sink owns the label.
func logAt(l LogLevel, format string, a ...interface{}) {
	if l > currentLevel {
		return
	}
	msg := fmt.Sprintf(format, a...)
	sinkMu.Lock()
	defer sinkMu.Unlock()
	logSink(l, msg)
}

// logEnabled reports whether a level would emit, so a caller can skip building
// an expensive message.
func logEnabled(l LogLevel) bool { return l <= currentLevel }

// SetLogSink replaces where emitted lines go and returns the previous sink, so
// a caller can restore it. The kit's test runner uses this to collect warnings
// into the run summary instead of letting `go test` buffer them away.
func SetLogSink(f func(LogLevel, string)) func(LogLevel, string) {
	sinkMu.Lock()
	defer sinkMu.Unlock()
	prev := logSink
	if f == nil {
		f = stderrSink
	}
	logSink = f
	return prev
}

// OpenLogFile sends every emitted line to path instead of stderr, and returns a
// close function that restores the previous sink.
//
// Writes happen under the same lock as every other sink.
func OpenLogFile(path string) (func() error, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, fmt.Errorf("opening log file %s: %w", path, err)
	}
	prev := SetLogSink(func(l LogLevel, msg string) {
		fmt.Fprintf(f, "%s %s\n", l.Label(), msg)
	})
	return func() error {
		SetLogSink(prev)
		return f.Close()
	}, nil
}
