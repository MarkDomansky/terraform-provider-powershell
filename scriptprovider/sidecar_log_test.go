package scriptprovider

import (
	"bytes"
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-log/tflogtest"
)

func TestSidecarLogWriterMapsStreamsToLevels(t *testing.T) {
	var out bytes.Buffer
	ctx := tflogtest.RootLogger(context.Background(), &out)
	w := newSidecarLogWriter(ctx)

	// Split across Write calls mid-line, CRLF endings, a continuation line, and a
	// trailing line with no newline (logged only by flush).
	chunks := []string{
		"[pshost:create] WARN: disk ",
		"almost full\r\n[pshost:create] VERBOSE: step 1\r\n",
		"  continued detail\n[pshost:read] INFO: hello\n[pshost:delete] ERROR: boom\n",
		"tail without newline",
	}
	for _, c := range chunks {
		if n, err := w.Write([]byte(c)); err != nil || n != len(c) {
			t.Fatalf("Write(%q) = %d, %v", c, n, err)
		}
	}
	w.flush()

	entries, err := tflogtest.MultilineJSONDecode(&out)
	if err != nil {
		t.Fatalf("decode log output: %v", err)
	}
	want := []struct{ level, action, msg string }{
		{"warn", "create", "disk almost full"},
		{"debug", "create", "step 1"},
		{"debug", "create", "  continued detail"}, // inherits VERBOSE -> debug
		{"info", "read", "hello"},
		{"error", "delete", "boom"},
		{"error", "delete", "tail without newline"},
	}
	if len(entries) != len(want) {
		t.Fatalf("got %d log entries, want %d: %v", len(entries), len(want), entries)
	}
	for i, wnt := range want {
		e := entries[i]
		if e["@level"] != wnt.level || e["action"] != wnt.action || e["@message"] != wnt.msg {
			t.Errorf("entry %d = level %v action %v msg %q; want %s %s %q",
				i, e["@level"], e["action"], e["@message"], wnt.level, wnt.action, wnt.msg)
		}
		if e["@module"] != "provider.pshost" {
			t.Errorf("entry %d @module = %v, want provider.pshost", i, e["@module"])
		}
	}
}
