package openxml

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestClientReplacesTimedOutHelper(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("helper fixture requires a POSIX shell")
	}
	binary := filepath.Join(t.TempDir(), "helper")
	script := `#!/bin/sh
workdir=$2
while IFS= read -r signal; do
    job=${signal#*'"job":"'}
    job=${job%%'"'*}
    jobdir=$workdir/openxml-jobs/$job
    case "$(cat "$jobdir/request.json")" in
		*'"action":"hang"'*)
			printf 'incomplete' > "$workdir/export.docx"
			IFS= read -r unused
			exit
			;;
    esac
    printf '{"ok":true}\n' > "$jobdir/result.json"
    printf '{"v":1,"type":"done","job":"%s","ok":true}\n' "$job"
done
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	client, err := NewClient(t.Context(), Config{
		Binary: binary, PoolSize: 1, JobTimeout: 100 * time.Millisecond, StartTimeout: time.Second,
	}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	worker := <-client.procs
	client.procs <- worker

	exportPath := filepath.Join(t.TempDir(), "export.docx")
	request := map[string]any{"action": "hang"}
	opts := ExecuteOptions{CollectBack: map[string]string{"export.docx": exportPath}}
	if _, err := client.ExecuteWithFiles(t.Context(), request, opts); !errors.Is(err, ErrJobTimeout) {
		t.Fatalf("expected the original timeout, got %v", err)
	}
	if _, err := os.Stat(exportPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("timed-out helper returned an incomplete export: %v", err)
	}
	result, err := client.Execute(t.Context(), map[string]any{"action": "ping"})
	if err != nil || result == nil || !result.OK {
		t.Fatalf("the next job should use a fresh helper: %v, %v", result, err)
	}
	if _, err := os.Stat(worker.workdir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("timed-out helper's workspace was retained: %v", err)
	}
}
