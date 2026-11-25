package master

import (
	"bytes"
	"encoding/json"
	"sync"
)

// SSE 事件类型。
const (
	EventMetrics = "metrics"
	EventSlaves  = "slaves"
	EventTask    = "task"
)

// EventBus 是 SSE 事件总线：订阅、广播、快照节流。
type EventBus struct {
	mu     sync.RWMutex
	subs   map[int]chan []byte
	nextID int
	closed bool
}

// NewEventBus 创建事件总线。
func NewEventBus() *EventBus {
	return &EventBus{subs: map[int]chan []byte{}}
}

// Subscribe 订阅事件，返回事件通道与取消函数。
//
// 订阅者应尽快消费通道；通道缓冲满时事件会被丢弃（宁可丢事件也不能阻塞发布方）。
func (b *EventBus) Subscribe() (<-chan []byte, func()) {
	b.mu.Lock()
	defer b.mu.Unlock()

	id := b.nextID
	b.nextID++
	ch := make(chan []byte, 32)
	b.subs[id] = ch

	cancel := func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if sub, ok := b.subs[id]; ok {
			delete(b.subs, id)
			close(sub)
		}
	}
	return ch, cancel
}

// Publish 广播一个事件。
func (b *EventBus) Publish(event string, data any) {
	frame := buildSSEFrame(event, data)
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, ch := range b.subs {
		select {
		case ch <- frame:
		default:
			// 订阅者消费不及时：丢弃该事件。
		}
	}
}

// buildSSEFrame 构造 SSE 帧：event: <name>\ndata: <json>\n\n。
func buildSSEFrame(event string, data any) []byte {
	raw, err := json.Marshal(data)
	if err != nil {
		raw = []byte("{}")
	}
	var buf bytes.Buffer
	buf.WriteString("event: ")
	buf.WriteString(event)
	buf.WriteString("\ndata: ")
	buf.Write(raw)
	buf.WriteString("\n\n")
	return buf.Bytes()
}

// Close 关闭事件总线（断开全部订阅）。
func (b *EventBus) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for id, ch := range b.subs {
		delete(b.subs, id)
		close(ch)
	}
}
