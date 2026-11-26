// Package filepool 实现 slave 的本地文件池。
//
// 采用「内容库 + 测试工作目录」双层结构（架构文档 D-2）：
//   - 内容库 <root>/pool/<slaveID>/<序号>.data：内容生成一次，永久不变，跨测试复用；
//   - 工作目录 <root>/<testID>/<slaveID>/<序号>.data：硬链接指向内容库，按测试隔离。
//
// 因此第 2 次起的测试必然命中 Artifactory 的内容去重，UI 需要给出警告。
package filepool

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 目录与文件名约定。
const (
	// PoolDirName 是内容库在 root 下的目录名。
	PoolDirName = "pool"
	// FileSuffix 是数据文件的扩展名。
	FileSuffix = ".data"
	// UploadedSuffix 是上传标记的扩展名。
	UploadedSuffix = ".uploaded"
	// DefaultFileSize 是未指定文件大小时的兜底值（1MiB）。
	DefaultFileSize int64 = 1 << 20
)

// 错误哨兵。
var (
	// ErrInvalidIndex 表示文件序号越界。
	ErrInvalidIndex = errors.New("文件序号非法")
	// ErrInvalidSize 表示文件大小非法。
	ErrInvalidSize = errors.New("文件大小非法")
	// ErrPoolClosed 表示文件池已被清理。
	ErrPoolClosed = errors.New("文件池已被清理")
)

// File 是文件池中的一个文件。
type File struct {
	Index    int    `json:"index"`
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	Uploaded bool   `json:"uploaded"`
}

// Pool 是 slave 的本地文件池。
type Pool struct {
	mu          sync.Mutex
	root        string // <data-dir>/bench
	contentDir  string // <root>/pool/<slaveID>            内容库：生成一次，永久不变
	workDir     string // <root>/<testID>/<slaveID>          测试工作目录：硬链接到内容库
	fileSize    int64
	targetCount int
	closed      bool
}

// Open 打开（或创建）文件池并扫描已就绪文件。
//
// root 是 <data-dir>/bench 目录；testID 与 slaveID 决定工作目录的隔离维度。
func Open(root, testID, slaveID string, fileSize int64, targetCount int) (*Pool, error) {
	if root == "" {
		return nil, errors.New("文件池根目录不能为空")
	}
	if testID == "" {
		return nil, errors.New("测试 ID 不能为空")
	}
	if slaveID == "" {
		return nil, errors.New("slave ID 不能为空")
	}
	if fileSize <= 0 {
		fileSize = DefaultFileSize
	}
	if targetCount < 0 {
		targetCount = 0
	}

	p := &Pool{
		root:        root,
		contentDir:  filepath.Join(root, PoolDirName, slaveID),
		workDir:     filepath.Join(root, testID, slaveID),
		fileSize:    fileSize,
		targetCount: targetCount,
	}
	if err := os.MkdirAll(p.contentDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建内容库目录失败: %w", err)
	}
	if err := os.MkdirAll(p.workDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建测试工作目录失败: %w", err)
	}
	// 把已存在的内容库文件链接进工作目录，保证「重开文件池即可用」。
	if err := p.linkAll(); err != nil {
		return nil, err
	}
	return p, nil
}

// Root 返回文件池根目录。
func (p *Pool) Root() string { return p.root }

// ContentDir 返回内容库目录。
func (p *Pool) ContentDir() string { return p.contentDir }

// WorkDir 返回测试工作目录。
func (p *Pool) WorkDir() string { return p.workDir }

// FileSize 返回单个文件的大小。
func (p *Pool) FileSize() int64 { return p.fileSize }

// TargetCount 返回本任务计划的文件数。
func (p *Pool) TargetCount() int { return p.targetCount }

// Path 返回测试工作目录中第 idx 个文件的路径。
func (p *Pool) Path(idx int) string {
	return filepath.Join(p.workDir, fileName(idx))
}

// ContentPath 返回内容库中第 idx 个文件的路径。
func (p *Pool) ContentPath(idx int) string {
	return filepath.Join(p.contentDir, fileName(idx))
}

// ReadyCount 返回已就绪（存在且大小正确）的文件数。
//
// 就绪的定义是「内容库中存在且大小正确的文件」：工作目录中的硬链接由内容库派生。
func (p *Pool) ReadyCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.readyCountLocked()
}

// Files 返回当前已就绪文件的清单（按序号升序）。
func (p *Pool) Files() []File {
	p.mu.Lock()
	defer p.mu.Unlock()
	idxs := p.readyIndexesLocked()
	out := make([]File, 0, len(idxs))
	for _, idx := range idxs {
		out = append(out, File{
			Index:    idx,
			Path:     p.Path(idx),
			Size:     p.fileSize,
			Uploaded: p.uploadedLocked(idx),
		})
	}
	return out
}

// PoolBytes 返回内容库累计占用字节。
func (p *Pool) PoolBytes() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	idxs := p.readyIndexesLocked()
	return int64(len(idxs)) * p.fileSize
}

// Generate 生成第 idx 个文件的内容到内容库（幂等：已存在则直接返回）。
func (p *Pool) Generate(idx int) error {
	if idx < 0 || idx >= p.targetCount {
		return fmt.Errorf("%w: %d", ErrInvalidIndex, idx)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return ErrPoolClosed
	}
	if p.fileReadyLocked(idx) {
		return p.linkLocked(idx)
	}
	if err := p.writeContentLocked(idx); err != nil {
		return err
	}
	return p.linkLocked(idx)
}

// GenerateUpTo 顺序生成文件直到 readyCount 达到 want 个或遇到磁盘/索引边界。
//
// 返回实际生成的文件数。生成过程是流式的，不会把整个文件读进内存。
func (p *Pool) GenerateUpTo(want int) (int, error) {
	if want <= 0 {
		return 0, nil
	}
	generated := 0
	for idx := 0; idx < p.targetCount; idx++ {
		p.mu.Lock()
		ready := p.readyCountLocked()
		closed := p.closed
		p.mu.Unlock()
		if closed {
			return generated, ErrPoolClosed
		}
		if ready >= want {
			break
		}
		if err := p.Generate(idx); err != nil {
			if errors.Is(err, ErrInvalidIndex) {
				break
			}
			return generated, err
		}
		generated++
	}
	return generated, nil
}

// Link 将内容库文件链接到工作目录（硬链接；失败则复制）。
func (p *Pool) Link(idx int) error {
	if idx < 0 || idx >= p.targetCount {
		return fmt.Errorf("%w: %d", ErrInvalidIndex, idx)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return ErrPoolClosed
	}
	return p.linkLocked(idx)
}

// MarkUploaded 在内容库文件旁写 .uploaded 标记（成功上传后调用）。
func (p *Pool) MarkUploaded(idx int) error {
	if idx < 0 {
		return fmt.Errorf("%w: %d", ErrInvalidIndex, idx)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return ErrPoolClosed
	}
	path := p.uploadedPath(idx)
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		return fmt.Errorf("写上传标记失败: %w", err)
	}
	return nil
}

// UploadedCount 返回内容库中已有上传标记的文件数（去重风险指标）。
func (p *Pool) UploadedCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.uploadedCountLocked()
}

// Cleanup 删除内容库与所有工作目录，返回删除文件数与释放字节数。
func (p *Pool) Cleanup() (filesRemoved int, bytesFreed int64, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, 0, ErrPoolClosed
	}
	// 先统计内容库占用，再整体删除 root 下的 pool/ 与所有测试工作目录。
	idxs := p.readyIndexesLocked()
	bytesFreed = int64(len(idxs)) * p.fileSize

	entries, err := os.ReadDir(p.root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			p.closed = true
			return 0, 0, nil
		}
		return 0, 0, fmt.Errorf("读取文件池根目录失败: %w", err)
	}
	for _, entry := range entries {
		target := filepath.Join(p.root, entry.Name())
		n, err := removePath(target)
		if err != nil {
			return filesRemoved, bytesFreed, fmt.Errorf("删除 %s 失败: %w", target, err)
		}
		filesRemoved += n
	}
	p.closed = true
	return filesRemoved, bytesFreed, nil
}

// CleanupOlderThan 删除 root 下修改时间早于 before 的普通文件。
//
// root 通常是 <data-dir>/bench，包含内容库 pool/ 与各测试工作目录。
// 只删除普通文件（不跟随/删除符号链接），随后尽力清理空目录；返回删除
// 的文件数与释放的字节数。目录不存在视为已经清理完成。
func CleanupOlderThan(root string, before time.Time) (filesRemoved int, bytesFreed int64, err error) {
	if root == "" {
		return 0, 0, errors.New("清理根目录不能为空")
	}
	info, statErr := os.Stat(root)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return 0, 0, nil
		}
		return 0, 0, fmt.Errorf("读取清理根目录失败: %w", statErr)
	}
	if !info.IsDir() {
		return 0, 0, fmt.Errorf("清理根目录不是目录: %s", root)
	}

	var dirs []string
	walkErr := filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if info.IsDir() {
			dirs = append(dirs, path)
			return nil
		}
		// 只处理普通文件；符号链接等特殊条目保持原样。
		if !info.Mode().IsRegular() {
			return nil
		}
		if !info.ModTime().Before(before) {
			return nil
		}
		if removeErr := os.Remove(path); removeErr != nil {
			return removeErr
		}
		filesRemoved++
		bytesFreed += info.Size()
		return nil
	})
	if walkErr != nil {
		return filesRemoved, bytesFreed, fmt.Errorf("清理文件池失败: %w", walkErr)
	}

	// 从最深目录往上删，仅删除已经变空的目录；非空目录会自然失败。
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, dir := range dirs {
		if dir == root {
			continue
		}
		_ = os.Remove(dir)
	}
	return filesRemoved, bytesFreed, nil
}

// DiskUsage 返回文件池所在文件系统的总量与已用量（statfs）。
func (p *Pool) DiskUsage() (totalBytes uint64, usedBytes uint64, err error) {
	return diskUsage(p.contentDir)
}

// readyCountLocked 统计已就绪文件数（调用方需持有锁）。
func (p *Pool) readyCountLocked() int {
	return len(p.readyIndexesLocked())
}

// readyIndexesLocked 返回已就绪文件的序号（升序）。
func (p *Pool) readyIndexesLocked() []int {
	entries, err := os.ReadDir(p.contentDir)
	if err != nil {
		return nil
	}
	var idxs []int
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, FileSuffix) || strings.HasSuffix(name, UploadedSuffix) {
			continue
		}
		idx, err := parseIndex(name)
		if err != nil {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.Size() != p.fileSize {
			continue
		}
		idxs = append(idxs, idx)
	}
	sort.Ints(idxs)
	return idxs
}

// fileReadyLocked 判断内容库中第 idx 个文件是否就绪。
func (p *Pool) fileReadyLocked(idx int) bool {
	info, err := os.Stat(p.ContentPath(idx))
	if err != nil {
		return false
	}
	return info.Size() == p.fileSize
}

// uploadedLocked 判断第 idx 个文件是否有上传标记。
func (p *Pool) uploadedLocked(idx int) bool {
	_, err := os.Stat(p.uploadedPath(idx))
	return err == nil
}

// uploadedCountLocked 统计有上传标记的文件数。
func (p *Pool) uploadedCountLocked() int {
	entries, err := os.ReadDir(p.contentDir)
	if err != nil {
		return 0
	}
	count := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if strings.HasSuffix(entry.Name(), UploadedSuffix) {
			count++
		}
	}
	return count
}

// uploadedPath 返回上传标记文件路径。
func (p *Pool) uploadedPath(idx int) string {
	return filepath.Join(p.contentDir, strconv.Itoa(idx)+UploadedSuffix)
}

// linkAll 把内容库中所有已就绪文件链接到工作目录。
func (p *Pool) linkAll() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, idx := range p.readyIndexesLocked() {
		if err := p.linkLocked(idx); err != nil {
			return err
		}
	}
	return nil
}

// linkLocked 把内容库文件链接到工作目录（硬链接；跨文件系统时回退复制）。
func (p *Pool) linkLocked(idx int) error {
	src := p.ContentPath(idx)
	dst := p.Path(idx)
	if _, err := os.Stat(src); err != nil {
		return fmt.Errorf("内容库文件不存在: %w", err)
	}
	// 已经是同一个 inode（硬链接成功过）则无需处理。
	if same, err := sameFile(src, dst); err == nil && same {
		return nil
	}
	_ = os.Remove(dst)
	if err := os.Link(src, dst); err == nil {
		return nil
	}
	// 硬链接失败（跨文件系统等）→ 回退为复制。
	if err := copyFile(src, dst); err != nil {
		return fmt.Errorf("回退复制文件失败: %w", err)
	}
	return nil
}

// writeContentLocked 流式生成第 idx 个文件的内容（确定性 PRNG，不整块进内存）。
func (p *Pool) writeContentLocked(idx int) error {
	path := p.ContentPath(idx)
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return fmt.Errorf("创建文件失败: %w", err)
	}
	w := newChunkWriter(f)
	r := newDeterministicRNG(p.contentDir, idx)
	for written := int64(0); written < p.fileSize; {
		n := int64(len(w.buf)) - int64(w.filled)
		if n == 0 {
			if err := w.flush(); err != nil {
				f.Close()
				os.Remove(tmp)
				return fmt.Errorf("写文件失败: %w", err)
			}
			n = int64(len(w.buf))
		}
		remain := p.fileSize - written
		if n > remain {
			n = remain
		}
		r.fill(w.buf[w.filled : w.filled+int(n)])
		w.filled += int(n)
		written += n
	}
	if err := w.flush(); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("写文件失败: %w", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("关闭文件失败: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("重命名文件失败: %w", err)
	}
	return nil
}

// fileName 返回第 idx 个数据文件名。
func fileName(idx int) string {
	return strconv.Itoa(idx) + FileSuffix
}

// parseIndex 从文件名解析文件序号。
func parseIndex(name string) (int, error) {
	base := strings.TrimSuffix(name, FileSuffix)
	return strconv.Atoi(base)
}

// sameFile 判断两个路径是否指向同一个 inode。
func sameFile(a, b string) (bool, error) {
	sa, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	sb, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(sa, sb), nil
}

// removePath 删除文件或目录，返回删除的文件数。
func removePath(path string) (int, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	if !info.IsDir() {
		if err := os.Remove(path); err != nil {
			return 0, err
		}
		return 1, nil
	}
	count := 0
	entries, err := os.ReadDir(path)
	if err != nil {
		return 0, err
	}
	for _, entry := range entries {
		n, err := removePath(filepath.Join(path, entry.Name()))
		if err != nil {
			return count, err
		}
		count += n
	}
	if err := os.Remove(path); err != nil {
		return count, err
	}
	return count, nil
}
