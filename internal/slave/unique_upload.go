package slave

import (
	"crypto/sha256"
	"io"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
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
	pattern   [256]byte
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
	for i := range b.pattern {
		b.pattern[i] = b.fill ^ byte(i)
	}
	return b
}

func (b *uniqueUploadBody) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if b.remaining <= 0 {
		return 0, io.EOF
	}
	n := int64(len(p))
	if n > b.remaining {
		n = b.remaining
	}
	written := 0
	// 前 32 字节是唯一前缀；剩余内容按 256 字节周期填充。
	if b.offset < int64(len(b.header)) {
		headerLeft := int64(len(b.header)) - b.offset
		chunk := int(headerLeft)
		if chunk > int(n) {
			chunk = int(n)
		}
		copy(p[:chunk], b.header[b.offset:])
		written = chunk
	}
	for written < int(n) {
		start := int((b.offset + int64(written)) & 255)
		chunk := 256 - start
		if left := int(n) - written; chunk > left {
			chunk = left
		}
		copy(p[written:written+chunk], b.pattern[start:start+chunk])
		written += chunk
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

// uniquePathSeq 为同纳秒内的多次请求提供额外唯一性。
var uniquePathSeq atomic.Uint64

// nextUniquePathSuffix 返回一次请求的文件名后缀。
func nextUniquePathSuffix() string {
	return strconv.FormatInt(time.Now().UnixNano(), 36) + "-" + strconv.FormatUint(uniquePathSeq.Add(1), 36)
}

// appendUniquePathSuffix 在 URL 文件名中插入唯一后缀，保留扩展名和查询参数。
// 例如 /1.data?x=1 -> /1-<suffix>.data?x=1。
func appendUniquePathSuffix(raw, suffix string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	ext := path.Ext(u.Path)
	base := strings.TrimSuffix(u.Path, ext)
	if ext == "" {
		u.Path = base + "-" + suffix
	} else {
		u.Path = base + "-" + suffix + ext
	}
	return u.String(), nil
}
