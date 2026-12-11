package croc

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
)

func TestQuietPathConflictPromptShowsConflictDetails(t *testing.T) {
	client := &Client{
		Options: Options{Quiet: true},
		stop:    newStop(context.Background()),
		mutex:   &sync.Mutex{},
	}
	defer client.stop.Cancel()

	output := withPromptIO(t, "1\n", func(_ *os.File) {
		_, _, err := client.resolvePathConflictGroups(
			[]string{"report.txt", "REPORT.TXT"},
			[][]int{{0, 1}},
			nil,
		)
		if err != nil {
			t.Fatal(err)
		}
	})
	for _, expected := range []string{"path conflicts", "report.txt", "REPORT.TXT", "Resolve conflict group 1"} {
		if !strings.Contains(strings.ToLower(output), strings.ToLower(expected)) {
			t.Fatalf("quiet conflict prompt is missing %q: %q", expected, output)
		}
	}
}
