package naming

import (
	"context"
	"fmt"
	"sync"

	"github.com/go-kratos/kratos/v2/registry"
	"github.com/nacos-group/nacos-sdk-go/v2/model"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
)

type subscription struct {
	params   vo.SubscribeParam     // 注册及解除回调所用的订阅参数。
	mu       sync.Mutex            // 保护 watcher 集合，供回调和订阅生命周期共用。
	watchers map[*watcher]struct{} // 接收同一服务变更的 watcher 集合。
}

type watcher struct {
	registry *Registry          // 提供实例查询和进程内共享订阅。
	name     string             // 当前 watcher 关注的服务名。
	ctx      context.Context    // 控制查询和通知等待的生命周期。
	cancel   context.CancelFunc // 在 Stop 时取消等待。
	changes  chan struct{}      // 容量为 1，标记有待处理的实例变更。
	mu       sync.Mutex         // 串行化当前 watcher 的订阅加入和退出。
	sub      *subscription      // 已加入的共享订阅，订阅前或退订后为 nil。
}

// Watch 创建 Kratos watcher。首次 Next 建立订阅，允许 resolver 先启动并在短暂连接失败后重试。
func (r *Registry) Watch(ctx context.Context, name string) (registry.Watcher, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	return &watcher{registry: r, name: name, ctx: ctx, cancel: cancel, changes: make(chan struct{}, 1)}, nil
}

// Next 等待初次实例列表或 Nacos 推送的变更，包括实例全部下线。
func (w *watcher) Next() ([]*registry.ServiceInstance, error) {
	if err := w.ensureSubscribed(); err != nil {
		return nil, err
	}
	select {
	case <-w.ctx.Done():
		return nil, w.ctx.Err()
	case <-w.changes:
		instances, err := w.registry.GetService(w.ctx, w.name)
		if err != nil && w.ctx.Err() == nil {
			w.signal()
		}
		return instances, err
	}
}

// Stop 取消等待。进程中同一服务的最后一个 watcher 退出时才退订。
func (w *watcher) Stop() error {
	w.cancel()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.sub == nil {
		return nil
	}
	sub := w.sub
	w.sub = nil
	r := w.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	sub.mu.Lock()
	delete(sub.watchers, w)
	empty := len(sub.watchers) == 0
	sub.mu.Unlock()
	if !empty {
		return nil
	}
	delete(r.subscriptions, w.name)
	if err := r.client.Unsubscribe(&sub.params); err != nil {
		return fmt.Errorf("Nacos 退订服务 %s 失败", w.name)
	}
	return nil
}

// ensureSubscribed 在首次读取时加入共享订阅，首个 watcher 负责向 Nacos 订阅。
func (w *watcher) ensureSubscribed() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.ctx.Err(); err != nil {
		return err
	}
	if w.sub != nil {
		return nil
	}
	r := w.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	sub, exists := r.subscriptions[w.name]
	if !exists {
		sub = &subscription{watchers: make(map[*watcher]struct{})}
		sub.params = vo.SubscribeParam{
			ServiceName: w.name, GroupName: r.group,
			SubscribeCallback: func(_ []model.Instance, _ error) {
				sub.mu.Lock()
				defer sub.mu.Unlock()
				for entry := range sub.watchers {
					entry.signal()
				}
			},
		}
		// SDK 先保存回调再请求服务端，失败也要解除回调，避免重试累积。
		if err := r.client.Subscribe(&sub.params); err != nil {
			_ = r.client.Unsubscribe(&sub.params)
			if w.ctx.Err() != nil {
				return w.ctx.Err()
			}
			return fmt.Errorf("Nacos 订阅服务 %s 失败", w.name)
		}
		r.subscriptions[w.name] = sub
	}
	sub.mu.Lock()
	sub.watchers[w] = struct{}{}
	sub.mu.Unlock()
	w.sub = sub
	w.signal()
	return nil
}

// signal 非阻塞地通知 Next 刷新实例，已有通知时合并变更，由 Next 查询最新快照。
func (w *watcher) signal() {
	select {
	case w.changes <- struct{}{}:
	default:
	}
}

var _ registry.Watcher = (*watcher)(nil)
