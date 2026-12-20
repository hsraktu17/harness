package eval

import (
	"os"
	"path/filepath"
	"testing"
)

// FuzzLoad feeds arbitrary suite files to Load: it must never panic, and a
// suite it accepts must have every required field set.
func FuzzLoad(f *testing.F) {
	for _, s := range []string{
		`{"name":"s","tasks":[{"id":"a","repo":".","prompt":"p","test":"true"}]}`,
		`{"name":"s","tasks":[{"id":"a","repo":"https://x/y.git","prompt":"p","test":"t","commit":"abc"}]}`,
		`{"tasks":[{}]}`, `{}`, `[]`, `{`, `null`, ``,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		path := filepath.Join(t.TempDir(), "suite.json")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := Load(path)
		if err != nil {
			return
		}
		for i, task := range s.Tasks {
			if task.ID == "" || task.Repo == "" || task.Prompt == "" || task.Test == "" || task.Commit == "" {
				t.Fatalf("task %d accepted with a missing field: %+v", i, task)
			}
			if !isURL(task.Repo) && !filepath.IsAbs(task.Repo) {
				t.Fatalf("task %d repo %q is neither a URL nor absolute", i, task.Repo)
			}
		}
	})
}
