package scriptprovider

import (
	"bytes"
	"context"
	"regexp"
	"strings"
	"sync"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// sidecarLogSubsystem is the tflog subsystem pshost's stderr is logged under, so
// its lines show as @module=powershell.pshost (or <provider>.pshost in a
// derived provider) and can be told apart from the engine's own logging.
const sidecarLogSubsystem = "pshost"

// sidecarLinePattern matches the lines pshost's LogStreams writes:
// "[pshost:<action>] <LEVEL>: <message>".
var sidecarLinePattern = regexp.MustCompile(`^\[pshost:([^\]]*)\] (INFO|WARN|VERBOSE|DEBUG|ERROR): (.*)$`)

// sidecarLogWriter is the sidecar's stderr: an io.Writer that splits what pshost
// writes into lines and forwards each to tflog, mapping the PowerShell stream to
// a log level (WARN -> warn, ERROR -> error, INFO -> info, VERBOSE/DEBUG ->
// debug). A line without the prefix (the rest of a multi-line message, or .NET
// crash output) keeps the level and action of the last prefixed line; before
// any, it is logged at warn, since it can only be the host failing to start.
//
// Script streams therefore reach TF_LOG output - including anything a script
// writes with Write-Verbose/Write-Debug, so scripts must not write secrets there.
type sidecarLogWriter struct {
	ctx    context.Context
	mu     sync.Mutex
	buf    []byte
	level  string
	action string
}

func newSidecarLogWriter(ctx context.Context) *sidecarLogWriter {
	// WithoutCancel: the writer outlives the Configure call whose ctx carries the
	// provider's logger, and a cancelled ctx must not silence later lines.
	ctx = tflog.NewSubsystem(context.WithoutCancel(ctx), sidecarLogSubsystem)
	return &sidecarLogWriter{ctx: ctx, level: "WARN"}
}

// Write never fails and never blocks on anything but the mutex, so the copy
// from the stderr pipe always keeps draining.
func (w *sidecarLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		w.logLine(string(w.buf[:i]))
		w.buf = w.buf[i+1:]
	}
	return len(p), nil
}

// flush logs a trailing line that ended without a newline. Called once the
// process has exited.
func (w *sidecarLogWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.buf) > 0 {
		w.logLine(string(w.buf))
		w.buf = nil
	}
}

func (w *sidecarLogWriter) logLine(line string) {
	line = strings.TrimRight(line, "\r")
	if strings.TrimSpace(line) == "" {
		return
	}
	msg := line
	if m := sidecarLinePattern.FindStringSubmatch(line); m != nil {
		w.action, w.level, msg = m[1], m[2], m[3]
	}
	fields := map[string]interface{}{"action": w.action}
	switch w.level {
	case "ERROR":
		tflog.SubsystemError(w.ctx, sidecarLogSubsystem, msg, fields)
	case "WARN":
		tflog.SubsystemWarn(w.ctx, sidecarLogSubsystem, msg, fields)
	case "INFO":
		tflog.SubsystemInfo(w.ctx, sidecarLogSubsystem, msg, fields)
	default: // VERBOSE, DEBUG
		tflog.SubsystemDebug(w.ctx, sidecarLogSubsystem, msg, fields)
	}
}
