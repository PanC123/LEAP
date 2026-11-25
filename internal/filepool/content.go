package filepool

import (
	"fmt"
	"hash/fnv"
	"io"
	"os"
)

// chunkSize 是流式写盘的分块大小（64KiB）。
const chunkSize = 64 * 1024

// chunkWriter 是带缓冲的分块写包装器，避免把整个文件读进内存。
type chunkWriter struct {
	f      *os.File
	buf    []byte
	filled int
}

// newChunkWriter 创建一个分块写包装器。
func newChunkWriter(f *os.File) *chunkWriter {
	return &chunkWriter{f: f, buf: make([]byte, chunkSize)}
}

// flush 把缓冲区剩余内容写入文件。
func (w *chunkWriter) flush() error {
	if w.filled == 0 {
		return nil
	}
	if _, err := w.f.Write(w.buf[:w.filled]); err != nil {
		return err
	}
	w.filled = 0
	return nil
}

// rng 是确定性伪随机数生成器（xorshift64*）。
//
// 自研而非使用 math/rand，是为了保证文件内容在不同 Go 版本、不同机器上完全一致
// （内容固定是「跨测试复用、命中 Artifactory 内容去重」语义的前提）。
type rng struct {
	state uint64
}

// newDeterministicRNG 基于「内容库目录 + 文件序号」派生确定性随机源。
func newDeterministicRNG(contentDir string, idx int) *rng {
	h := fnv.New64a()
	_, _ = h.Write([]byte(contentDir))
	_, _ = h.Write([]byte{byte(idx >> 24), byte(idx >> 16), byte(idx >> 8), byte(idx)})
	seed := h.Sum64()
	if seed == 0 {
		seed = 0x9E3779B97F4A7C15
	}
	return &rng{state: seed}
}

// next 返回下一个 64 位随机数。
func (r *rng) next() uint64 {
	x := r.state
	x ^= x >> 12
	x ^= x << 25
	x ^= x >> 27
	r.state = x
	return x * 0x2545F4914F6CDD1D
}

// fill 用随机数据填满 buf。
func (r *rng) fill(buf []byte) {
	for i := 0; i < len(buf); i += 8 {
		v := r.next()
		for j := 0; j < 8 && i+j < len(buf); j++ {
			buf[i+j] = byte(v >> (8 * j))
		}
	}
}

// copyFile 复制文件（硬链接不可用时的回退路径）。
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("打开源文件失败: %w", err)
	}
	defer in.Close()

	out, err := os.Create(dst)
	if err != nil {
		return fmt.Errorf("创建目标文件失败: %w", err)
	}
	defer out.Close()

	if _, err := io.Copy(out, in); err != nil {
		return fmt.Errorf("复制文件内容失败: %w", err)
	}
	return out.Close()
}
