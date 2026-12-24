package cli_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ivolejon/neil/internal/cli"
	"github.com/ivolejon/neil/internal/store"
)

func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	files := make(map[string]string)
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return files
	}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files[rel] = string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestRecruitHelpAndUnknownFlagsDoNotWriteState(t *testing.T) {
	dir := t.TempDir()
	runDir := filepath.Join(dir, "run")
	if err := store.AtomicWrite(filepath.Join(runDir, "run.json"), []byte(`{"initialAgents":2,"maxAgents":3}`)); err != nil {
		t.Fatal(err)
	}
	if err := store.OnboardAgent(runDir, "agent-1"); err != nil {
		t.Fatal(err)
	}
	invoke := func(args ...string) (string, error) {
		env := map[string]string{"NEIL_RUN": runDir, "NEIL_AGENT": "agent-1"}
		return cli.Main(args, func(key string) string { return env[key] }, dir)
	}
	before := snapshotTree(t, runDir)

	for _, args := range [][]string{{"recruit", "--help"}, {"recruit", "-h"}} {
		out, err := invoke(args...)
		if err != nil {
			t.Fatalf("neil %q: %v", args, err)
		}
		for _, want := range []string{"Usage: neil recruit <task>", "neil recruit --status", "--help", "-h"} {
			if !strings.Contains(out, want) {
				t.Fatalf("neil %q output = %q, want it to contain %q", args, out, want)
			}
		}
		if after := snapshotTree(t, runDir); !reflect.DeepEqual(before, after) {
			t.Fatalf("neil %q wrote run state:\nbefore=%v\nafter=%v", args, before, after)
		}
	}

	invalid := []struct {
		args []string
		flag string
	}{
		{[]string{"recruit", "--bogus"}, "--bogus"},
		{[]string{"recruit", "--bogus", "do work"}, "--bogus"},
		{[]string{"recruit", "do work", "--bogus"}, "--bogus"},
		{[]string{"recruit", "-x"}, "-x"},
		{[]string{"recruit", "--status", "--bogus"}, "--bogus"},
	}
	for _, tc := range invalid {
		out, err := invoke(tc.args...)
		if err == nil || !strings.Contains(err.Error(), "unknown option") || !strings.Contains(err.Error(), tc.flag) {
			t.Fatalf("neil %q: got output %q, err %v; want unknown option error naming %s", tc.args, out, err, tc.flag)
		}
		if out != "" {
			t.Fatalf("neil %q: got output %q, want no output", tc.args, out)
		}
		if after := snapshotTree(t, runDir); !reflect.DeepEqual(before, after) {
			t.Fatalf("neil %q wrote run state:\nbefore=%v\nafter=%v", tc.args, before, after)
		}
	}

	// Help and invalid flags must work before run setup and must not create it.
	missingRun := filepath.Join(dir, "missing-run")
	missingEnv := map[string]string{"NEIL_RUN": missingRun, "NEIL_AGENT": "agent-1"}
	invokeMissing := func(args ...string) (string, error) {
		return cli.Main(args, func(key string) string { return missingEnv[key] }, dir)
	}
	if out, err := invokeMissing("recruit", "--help"); err != nil || !strings.Contains(out, "Usage: neil recruit") {
		t.Fatalf("recruit --help with missing run: output = %q, err = %v", out, err)
	}
	if _, err := invokeMissing("recruit", "--bogus"); err == nil || !strings.Contains(err.Error(), "unknown option --bogus") {
		t.Fatalf("recruit --bogus with missing run: err = %v", err)
	}
	noEnv := func(string) string { return "" }
	if out, err := cli.Main([]string{"recruit", "--help"}, noEnv, ""); err != nil || !strings.Contains(out, "Usage: neil recruit") {
		t.Fatalf("recruit --help without environment: output = %q, err = %v", out, err)
	}
	if _, err := os.Stat(missingRun); !os.IsNotExist(err) {
		t.Fatalf("help or invalid flags created run directory: %v", err)
	}
}

func TestRecruitNormalAndStatusStillWork(t *testing.T) {
	dir := t.TempDir()
	if err := store.AtomicWrite(filepath.Join(dir, "run.json"), []byte(`{"initialAgents":2,"maxAgents":3}`)); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"agent-1", "agent-2"} {
		if err := store.OnboardAgent(dir, id); err != nil {
			t.Fatal(err)
		}
	}
	invoke := func(args ...string) (string, error) {
		env := map[string]string{"NEIL_RUN": dir, "NEIL_AGENT": "agent-1"}
		return cli.Main(args, func(key string) string { return env[key] }, dir)
	}
	check := func(want string, args ...string) {
		t.Helper()
		out, err := invoke(args...)
		if err != nil || !strings.Contains(out, want) {
			t.Fatalf("neil %q: got output %q, err %v; want %q", args, out, err, want)
		}
	}
	checkError := func(want string, args ...string) {
		t.Helper()
		out, err := invoke(args...)
		if err == nil || !strings.Contains(err.Error(), want) || out != "" {
			t.Fatalf("neil %q: got output %q, err %v; want an error containing %q", args, out, err, want)
		}
	}

	check("Team: 2 active / 3 concurrent limit · 1 free", "recruit", "--status")
	check("no recruit requests", "recruit", "--status")
	checkError("one concrete", "recruit")
	checkError("one concrete", "recruit", "two", "args")
	checkError("must not be empty", "recruit", "  \n ")
	check("queued recruit request RQ1 (not accepted yet)", "recruit", "fix the parser")
	check(`[RQ1 agent-1] queued (not accepted) — "fix the parser"`, "recruit", "--status")
}
