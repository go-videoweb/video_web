package remoteconfig

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-kratos/kratos/v2/config"
	"github.com/go-kratos/kratos/v2/config/file"
	"github.com/go-kratos/kratos/v2/log"
	"google.golang.org/protobuf/proto"
)

// Snapshot 是最近接受的完整配置。静态字段的实际运行值来自启动副本。
type Snapshot[T proto.Message] struct {
	Config     T         // 校验过的独立配置副本。
	Revision   uint64    // 本地启动为零，远程使用文档中的版本。
	Remote     bool      // 标识快照来源，区分本地与远程版本零。
	Pending    []string  // 与启动值不同、需要重启的配置段。
	AcceptedAt time.Time // 最近一次接受新内容或版本的时间。
}

// Manager 管理一个服务的配置，只有后台刷新协程能够发布新快照。
type Manager[T proto.Message] struct {
	latest   atomic.Pointer[Snapshot[T]] // 并发读者始终看到同一份完整版本。
	boot     T                           // 启动时独立保存，比较静态差异时始终使用此基线。
	validate func(T) error               // 模块提供的校验函数，错误仅包含字段名和分类。
	log      *log.Helper                 // 带服务身份的脱敏日志。
	stop     func()                      // 取消长轮询并等待退出。
}

// Current 返回独立副本，避免调用者修改已发布配置。
func (m *Manager[T]) Current() Snapshot[T] {
	s := *m.latest.Load()
	s.Config = proto.Clone(s.Config).(T)
	s.Pending = slices.Clone(s.Pending)
	return s
}

// Close 终止后台订阅及客户端连接，可重复调用。
func (m *Manager[T]) Close() {
	if m.stop != nil {
		m.stop()
	}
}

// Open 优先从 Nacos 载入完整业务配置，必要时才访问本地文件。
// 输入 initial 是调用方新建的空 Bootstrap，启动成功后交给 Wire，只读使用。
func Open[T proto.Message](service, path string, logger log.Logger, initial T, validate func(T) error) (*Manager[T], error) {
	src, err := fromEnv(service)
	if err != nil {
		return nil, err
	}
	m := &Manager[T]{validate: validate, log: log.NewHelper(logger)}
	if src != nil {
		defer func() {
			if m.stop == nil {
				src.client.CloseIdleConnections()
			}
		}()
		raw, readErr := src.read(context.Background())
		if readErr == nil {
			if err := m.accept(raw, initial); err != nil {
				return nil, err
			}
		} else if errors.Is(readErr, ErrMissing) || errors.Is(readErr, ErrUnavailable) {
			m.log.Warnf("配置回退 service=%s reason=%v", service, readErr)
		} else {
			return nil, readErr
		}
	}
	if m.latest.Load() == nil {
		if err := local(path, initial); err != nil {
			return nil, err
		}
		if src != nil {
			if err := validate(initial); err != nil {
				return nil, fmt.Errorf("本地回退配置无效: %w", err)
			}
		}
		m.latest.Store(&Snapshot[T]{Config: proto.Clone(initial).(T), AcceptedAt: time.Now()})
		m.log.Info("使用本地启动配置")
	}
	m.boot = proto.Clone(initial).(T)
	if src != nil {
		m.start(src)
	}
	return m, nil
}

// local 保留 Kratos 的本地目录合并和文件解析规则，读取完成后关闭文件监听。
func local(path string, initial proto.Message) error {
	c := config.New(config.WithSource(file.NewSource(path)))
	defer c.Close()
	if c.Load() != nil || c.Scan(initial) != nil {
		return errors.New("本地配置加载或解析失败")
	}
	return nil
}

// accept 每次完整验证候选对象。允许同版本变更，低版本和无效内容均不改变有效版本。
func (m *Manager[T]) accept(raw []byte, candidate T) error {
	revision, revisionErr := revisionOf(raw)
	previous := m.latest.Load()
	if revisionErr != nil {
		return fmt.Errorf("配置校验失败 observed_revision=%d: %w", revision, revisionErr)
	}
	if previous != nil && revision < previous.Revision {
		return fmt.Errorf("%w: observed_revision=%d accepted_revision=%d", ErrRevision, revision, previous.Revision)
	}
	_, err := decode(raw, candidate)
	if err == nil {
		err = m.validate(candidate)
	}
	if err != nil {
		return fmt.Errorf("配置校验失败 observed_revision=%d: %w", revision, err)
	}
	var pending []string
	if previous != nil {
		if previous.Remote && revision == previous.Revision && proto.Equal(previous.Config, candidate) {
			return nil
		}
		pending = changedSections(m.boot, candidate)
	}
	next := &Snapshot[T]{Config: proto.Clone(candidate).(T), Remote: true, Revision: revision, Pending: pending, AcceptedAt: time.Now()}
	m.latest.Store(next)
	m.log.Infof("配置已接收 source=nacos revision=%d pending_restart=%v accepted_at=%s", revision, pending, next.AcceptedAt.UTC().Format(time.RFC3339Nano))
	return nil
}

// changedSections 比较各顶层消息与启动配置，回滚至启动内容时清除待重启标记。
func changedSections(original, candidate proto.Message) []string {
	a, b := original.ProtoReflect(), candidate.ProtoReflect()
	fields := a.Descriptor().Fields()
	var changed []string
	for i := 0; i < fields.Len(); i++ {
		field := fields.Get(i)
		if a.Has(field) != b.Has(field) || !a.Get(field).Equal(b.Get(field)) {
			changed = append(changed, string(field.Name()))
		}
	}
	return changed
}

// start 长轮询带上上次读取的内容摘要，服务端会立即检测订阅前发生的变化。
// 每次收到通知、监听超时或失败后都重新查询，单协程保证读取顺序并自动合并连续变更。
func (m *Manager[T]) start(src *nacosSource) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	m.stop = sync.OnceFunc(func() { cancel(); <-done; src.client.CloseIdleConnections() })
	go func() {
		defer close(done)
		backoff := time.Second
		for ctx.Err() == nil {
			listenErr := src.listen(ctx)
			if ctx.Err() != nil {
				return
			}
			raw, err := src.read(ctx)
			if ctx.Err() != nil {
				return
			}
			if err == nil {
				fresh := m.boot.ProtoReflect().New().Interface().(T)
				err = m.accept(raw, fresh)
			}
			if err != nil {
				m.log.Warnf("配置刷新失败，保留有效快照 revision=%d reason=%v", m.latest.Load().Revision, err)
			}
			if listenErr == nil && err == nil {
				backoff = time.Second
				continue
			}
			if listenErr != nil {
				m.log.Warnf("配置监听失败，稍后重新订阅: %v", listenErr)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = min(30*time.Second, backoff*2)
		}
	}()
}
