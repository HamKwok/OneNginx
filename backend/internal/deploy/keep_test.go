package deploy

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMergePreservedKeepsRuntimeData(t *testing.T) {
	old := t.TempDir()
	newDir := t.TempDir()

	write := func(root, rel, content string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 旧版本含运行数据与上传文件
	write(old, "server.js", "OLD_CODE")
	write(old, "data/app.db", "OLD_DB")
	write(old, "data/app.db-wal", "OLD_WAL")
	write(old, "public/assets/uploads/a.png", "OLD_PNG")
	write(old, "custom/state.json", "OLD_STATE")
	write(old, "node_modules/dep/index.js", "OLD_DEP")

	// 新版本含新代码、自带的新种子库，以及 .deploykeep
	write(newDir, "server.js", "NEW_CODE")
	write(newDir, "data/seed.db", "NEW_SEED_DB")
	write(newDir, ".deploykeep", "custom/state.json\n")
	write(newDir, "node_modules/dep/index.js", "NEW_DEP")

	mergePreserved(old, newDir, "", newKeepRules(newDir, "", []string{"custom/state.json"}))

	read := func(root, rel string) string {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("missing %s: %v", rel, err)
		}
		return string(b)
	}
	if got := read(newDir, "server.js"); got != "NEW_CODE" {
		t.Fatalf("新代码应覆盖旧代码, got %s", got)
	}
	if got := read(newDir, "data/app.db"); got != "OLD_DB" {
		t.Fatalf("旧数据库应保留, got %s", got)
	}
	if got := read(newDir, "data/seed.db"); got != "NEW_SEED_DB" {
		t.Fatalf("新版本自带的数据库应保留, got %s", got)
	}
	// 旧版本独有的数据库 WAL 与上传文件应被保留
	if got := read(newDir, "data/app.db-wal"); got != "OLD_WAL" {
		t.Fatalf("WAL 文件应保留, got %s", got)
	}
	if got := read(newDir, "public/assets/uploads/a.png"); got != "OLD_PNG" {
		t.Fatalf("上传文件应保留, got %s", got)
	}
	if got := read(newDir, "custom/state.json"); got != "OLD_STATE" {
		t.Fatalf(".deploykeep 指定文件应保留, got %s", got)
	}
}
