package slave

import (
	"crypto/sha256"
	"io"
)

// uniqueUploadBody 在流式上传时生成每次唯一的内容。
//
// 不做全量随机：前 32 字节由 task/slave/slot/纳秒时间派生（保证 Artifactory
// checksum 不同，从而不触发内容去重），剩余字节用固定填充，避免把 CPU 全部
// 消耗在随机数上、把「客户端造数据」误当成服务端写入瓶颈。
type uniqueUploadBody struct {
	remaining int64
	header    [32]byte
	fill      byte
	offset    int64
}

func newUniqueUploadBody(size int64, seed string) *uniqueUploadBody {
	if size < 0 {
		size = 0
	}
	sum := sha256.Sum256([]byte(seed))
	b := &uniqueUploadBody{remaining: size, header: sum, fill: 0x5a}
	var n uint64
	for i := 0; i < 8; i++ {
		n = n<<8 | uint64(sum[i])
	}
	b.fill = byte(n)
	return b
}

func (b *uniqueUploadBody) Read(p []byte) (int, error) {
	if b.remaining <= 0 {
		return 0, io.EOF
	}
	n := int64(len(p))
	if n > b.remaining {
		n = b.remaining
	}
	for i := int64(0); i < n; i++ {
		abs := b.offset + i
		if abs < int64(len(b.header)) {
			p[i] = b.header[abs]
		} else {
			p[i] = b.fill ^ byte(abs)
		}
	}
	b.offset += n
	b.remaining -= n
	return int(n), nil
}

// uniqueSeed 生成上传内容种子；纳秒时间保证同一槽位重试也不会重复。
func uniqueSeed(parts ...string) string {
	var b []byte
	for _, p := range parts {
		b = append(b, p...)
		b = append(b, 0)
	}
	sum := sha256.Sum256(b)
	return string(sum[:])
}
