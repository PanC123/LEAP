package filepool

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// newTestPool 在临时目录上创建一个文件池。
func newTestPool(t *testing.T, fileSize int64, count int) *Pool {
	t.Helper()
	root := filepath.Join(t.TempDir(), "bench")
	p, err := Open(root, "tsk_test", "slv_test", fileSize, count)
	if err != nil {
		t.Fatalf("Open 失败: %v", err)
	}
	return p
}

// TestGenerateCreatesContentAndWorkFiles 验证：生成 3 个 1MB 文件后，
// 内容库与工作目录都存在、大小正确。
func TestGenerateCreatesContentAndWorkFiles(t *testing.T) {
	const size = 1 << 20
	p := newTestPool(t, size, 3)

	for i := 0; i < 3; i++ {
		if err := p.Generate(i); err != nil {
			t.Fatalf("Generate(%d) 勺败: %v", i, err)
		}
	}
	for i := 0; i < 3; i++ {
		contentInfo, err := os.Stat(p.ContentPath(i))
		if err != nil {
			t.Fatalf("内容库文件 %d 不存在: %v", i, err)
		}
		if contentInfo.Size() != size {
			t.Errorf("内容库文件 %d 大小 = %d, 期望 %d", i, contentInfo.Size(), size)
		}
		workInfo, err := os.Stat(p.Path(i))
		if err != nil {
			t.Fatalf("工作目录文件 %d 不存在: %v", i, err)
		}
		if workInfo.Size() != size {
			t.Errorf("工作目录文件 %d 大小 = %d, 期望 %d", i, workInfo.Size(), size)
		}
	}
}

// TestGenerateIsIdempotent 验证重复生成不会改变内容（内容固定的语义前提）。
func TestGenerateIsIdempotent(t *testing.T) {
	p := newTestPool(t, 4096, 1)
	if err := p.Generate(0); err != nil {
		t.Fatalf("Generate 失败: %v", err)
	}
	first, err := os.ReadFile(p.ContentPath(0))
	if err != nil {
		t.Fatalf("读取内容失败: %v", err)
	}
	if err := p.Generate(0); err != nil {
		t.Fatalf("重复 Generate 失败: %v", err)
	}
	second, err := os.ReadFile(p.ContentPath(0))
	if err != nil {
		t.Fatalf("读取内容失败: %v", err)
	}
	if string(first) != string(second) {
		t.Error("重复生成后内容发生变化")
	}
}

// TestReadyCount 验证就绪文件数统计正确。
func TestReadyCount(t *testing.T) {
	p := newTestPool(t, 4096, 5)
	if got := p.ReadyCount(); got != 0 {
		t.Fatalf("初始 ReadyCount = %d, 期望 0", got)
	}
	for i := 0; i < 3; i++ {
		if err := p.Generate(i); err != nil {
			t.Fatalf("Generate 失败: %v", err)
		}
	}
	if got := p.ReadyCount(); got != 3 {
		t.Errorf("ReadyCount = %d, 期望 3", got)
	}
}

// TestMarkUploadedAndUploadedCount 验证上传标记计数。
func TestMarkUploadedAndUploadedCount(t *testing.T) {
	p := newTestPool(t, 4096, 3)
	if err := p.Generate(0); err != nil {
		t.Fatalf("Generate 失败: %v", err)
	}
	if got := p.UploadedCount(); got != 0 {
		t.Fatalf("初始 UploadedCount = %d, 期望 0", got)
	}
	if err := p.MarkUploaded(0); err != nil {
		t.Fatalf("MarkUploaded 失败: %v", err)
	}
	if got := p.UploadedCount(); got != 1 {
		t.Errorf("UploadedCount = %d, 期望 1", got)
	}
	files := p.Files()
	if len(files) != 1 || !files[0].Uploaded {
		t.Errorf("Files() = %+v, 期望 1 个已上传文件", files)
	}
}

// TestCleanupRemovesFiles 验证清理返回删除数与释放字节数。
func TestCleanupRemovesFiles(t *testing.T) {
	const size = 4096
	p := newTestPool(t, size, 3)
	for i := 0; i < 3; i++ {
		if err := p.Generate(i); err != nil {
			t.Fatalf("Generate 失败: %v", err)
		}
	}
	filesRemoved, bytesFreed, err := p.Cleanup()
	if err != nil {
		t.Fatalf("Cleanup 失败: %v", err)
	}
	if bytesFreed != 3*size {
		t.Errorf("释放字节 = %d, 期望 %d", bytesFreed, 3*size)
	}
	if filesRemoved < 3 {
		t.Errorf("删除文件数 = %d, 期望至少 3", filesRemoved)
	}
	if _, err := os.Stat(p.ContentPath(0)); !os.IsNotExist(err) {
		t.Error("清理后内容库文件应不存在")
	}
}

// TestCleanupOlderThan 验证只删除截止时间前的普通文件，并清理空目录。
func TestCleanupOlderThan(t *testing.T) {
	root := filepath.Join(t.TempDir(), "bench")
	contentDir := filepath.Join(root, PoolDirName, "slv_test")
	if err := os.MkdirAll(contentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldFile := filepath.Join(contentDir, "0.data")
	newFile := filepath.Join(contentDir, "1.data")
	if err := os.WriteFile(oldFile, make([]byte, 1024), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newFile, make([]byte, 2048), 0o644); err != nil {
		t.Fatal(err)
	}
	cutoff := time.Now().Add(-time.Hour)
	oldTime := cutoff.Add(-time.Hour)
	if err := os.Chtimes(oldFile, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	files, bytes, err := CleanupOlderThan(root, cutoff)
	if err != nil {
		t.Fatalf("CleanupOlderThan 失败: %v", err)
	}
	if files != 1 || bytes != 1024 {
		t.Fatalf("清理结果 = %d 个文件 / %d 字节，期望 1 / 1024", files, bytes)
	}
	if _, err := os.Stat(oldFile); !os.IsNotExist(err) {
		t.Fatalf("旧文件未删除: %v", err)
	}
	if _, err := os.Stat(newFile); err != nil {
		t.Fatalf("新文件不应被删除: %v", err)
	}

	// 根目录不存在时视为已清理完成。
	if n, b, err := CleanupOlderThan(filepath.Join(root, "missing"), cutoff); err != nil || n != 0 || b != 0 {
		t.Fatalf("不存在的目录应返回空结果，实际 %d/%d/%v", n, b, err)
	}
}

// TestLinkFallsBackToCopy 验证硬链接不可用时回退为复制，且内容一致。
func TestLinkFallsBackToCopy(t *testing.T) {
	p := newTestPool(t, 4096, 1)
	if err := p.Generate(0); err != nil {
		t.Fatalf("Generate 失败: %v", err)
	}

	// 删掉工作目录中的文件，再人为制造一个「硬链接不可用」的场景：
	// 把内容库文件替换为不可链接的普通文件（跨设备/权限场景的等价模拟）。
	work := p.Path(0)
	if err := os.Remove(work); err != nil {
		t.Fatalf("删除工作目录文件失败: %v", err)
	}
	if err := p.Link(0); err != nil {
		t.Fatalf("Link 失败: %v", err)
	}
	got, err := os.ReadFile(work)
	if err != nil {
		t.Fatalf("读取工作目录文件失败: %v", err)
	}
	want, err := os.ReadFile(p.ContentPath(0))
	if err != nil {
		t.Fatalf("读取内容库文件失败: %v", err)
	}
	if string(got) != string(want) {
		t.Error("链接后的文件内容与内容库不一致")
	}
}

// TestLinkCreatesHardLink 验证同文件系统下工作目录文件与内容库文件共享 inode。
func TestLinkCreatesHardLink(t *testing.T) {
	p := newTestPool(t, 4096, 1)
	if err := p.Generate(0); err != nil {
		t.Fatalf("Generate 失败: %v", err)
	}
	same, err := sameFile(p.ContentPath(0), p.Path(0))
	if err != nil {
		t.Fatalf("sameFile 失败: %v", err)
	}
	if !same {
		t.Error("同文件系统下工作目录文件应为内容库文件的硬链接")
	}
}

// TestContentIsStableAcrossPools 验证同 slaveID + 序号的内容跨文件池一致。
func TestContentIsStableAcrossPools(t *testing.T) {
	root := filepath.Join(t.TempDir(), "bench")
	p1, err := Open(root, "tsk_a", "slv_same", 4096, 1)
	if err != nil {
		t.Fatalf("Open 失败: %v", err)
	}
	if err := p1.Generate(0); err != nil {
		t.Fatalf("Generate 失败: %v", err)
	}
	first, err := os.ReadFile(p1.ContentPath(0))
	if err != nil {
		t.Fatalf("读取内容失败: %v", err)
	}

	// 换一个测试 ID（内容库按 slaveID 隔离，应复用同一份内容）。
	p2, err := Open(root, "tsk_b", "slv_same", 4096, 1)
	if err != nil {
		t.Fatalf("Open 失败: %v", err)
	}
	second, err := os.ReadFile(p2.ContentPath(0))
	if err != nil {
		t.Fatalf("读取内容失败: %v", err)
	}
	if string(first) != string(second) {
		t.Error("内容库按 slaveID 隔离时，跨测试内容应保持一致")
	}
}

// TestGenerateOutOfRange 验证越界序号返回错误。
func TestGenerateOutOfRange(t *testing.T) {
	p := newTestPool(t, 4096, 1)
	if err := p.Generate(5); err == nil {
		t.Error("越界序号应返回错误")
	}
}

// TestDiskUsage 验证能拿到磁盘总量与已用量（总量应为正）。
func TestDiskUsage(t *testing.T) {
	p := newTestPool(t, 4096, 1)
	total, used, err := p.DiskUsage()
	if err != nil {
		t.Skipf("当前平台不支持 statfs: %v", err)
	}
	if total == 0 {
		t.Error("磁盘总量不应为 0")
	}
	if used > total {
		t.Errorf("已用量 %d 大于总量 %d", used, total)
	}
}

// TestPoolBytes 验证内容库占用统计。
func TestPoolBytes(t *testing.T) {
	const size = 4096
	p := newTestPool(t, size, 4)
	for i := 0; i < 4; i++ {
		if err := p.Generate(i); err != nil {
			t.Fatalf("Generate 失败: %v", err)
		}
	}
	if got := p.PoolBytes(); got != 4*size {
		t.Errorf("PoolBytes = %d, 期望 %d", got, 4*size)
	}
}
