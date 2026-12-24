package shellctx

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCollectScansPathAndMergesShellNames(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "my_custom_aishell_tool")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "not_executable_tool"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	info := Collect(context.Background(), Options{
		Cwd:        "/tmp",
		LastCmd:    "bad",
		ZshVersion: "5.9",
		LastExit:   1,
		Aliases:    []string{"myalias"},
		Functions:  []string{"_hidden_func", "myfunc"},
		Builtins:   []string{"mybuiltin"},
	})

	got := make(map[string]bool, len(info.Commands))
	for _, name := range info.Commands {
		got[name] = true
	}
	for _, want := range []string{"my_custom_aishell_tool", "myalias", "myfunc", "mybuiltin", "echo"} {
		if !got[want] {
			t.Errorf("missing command %q", want)
		}
	}
	for _, unwanted := range []string{"not_executable_tool", "_hidden_func"} {
		if got[unwanted] {
			t.Errorf("unexpected command %q", unwanted)
		}
	}

	index := func(name string) int {
		for i, n := range info.Commands {
			if n == name {
				return i
			}
		}
		return -1
	}
	if index("ls") < 0 || index("my_custom_aishell_tool") < 0 || index("ls") > index("my_custom_aishell_tool") {
		t.Fatalf("expected common tools first: ls=%d custom=%d", index("ls"), index("my_custom_aishell_tool"))
	}
	if info.OS == "" || info.ZshVersion != "5.9" || info.Cwd != "/tmp" || info.LastExit != 1 {
		t.Fatalf("unexpected info: %+v", info)
	}
}
