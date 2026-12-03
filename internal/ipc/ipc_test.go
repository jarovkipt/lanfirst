package ipc

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestServeRoundTrip(t *testing.T) {
	// Unix socket paths are length-limited; keep it short and never touch the
	// real SocketPath (a running daemon owns it).
	dir, err := os.MkdirTemp("", "lf")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "d.sock")

	stop := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- Serve(path, func(r Request) Response {
			if r.Command != CmdAddExcept {
				return Response{OK: false, Error: "unknown command"}
			}
			return Response{OK: true, Entries: []EntryStatus{{Pattern: r.Pattern, Except: []string{r.Except}}}}
		}, stop)
	}()

	var resp Response
	deadline := time.Now().Add(2 * time.Second)
	for {
		resp, err = CallRequest(path, Request{Command: CmdAddExcept, Pattern: "*.corp.io", Except: "dl"})
		if err == nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("CallRequest: %v", err)
	}
	if !resp.OK || len(resp.Entries) != 1 || resp.Entries[0].Except[0] != "dl" {
		t.Fatalf("resp = %+v", resp)
	}

	if resp, err := Call(path, "bogus"); err != nil || resp.OK || resp.Error != "unknown command" {
		t.Fatalf("Call(bogus) = %+v, %v", resp, err)
	}

	close(stop)
	if err := <-done; err != nil {
		t.Fatalf("Serve: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("socket not removed on stop: %v", err)
	}
}
