package naming

import (
	"context"
	"sync"
	"testing"

	"github.com/go-kratos/kratos/v2/registry"
	"github.com/nacos-group/nacos-sdk-go/v2/model"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
)

type fakeNaming struct {
	mu         sync.Mutex                 // 保护实例快照及订阅回调。
	reg        vo.RegisterInstanceParam   // 收到的最近一次注册参数。
	dereg      vo.DeregisterInstanceParam // 收到的最近一次注销参数。
	subscribe  *vo.SubscribeParam         // 测试发布实例变更时使用的回调参数。
	subCount   int                        // 建立订阅的次数。
	unsubCount int                        // 解除订阅的次数。
	hosts      []model.Instance           // 查询时返回的当前实例快照。
}

// RegisterInstance 记录注册参数供测试断言。
func (f *fakeNaming) RegisterInstance(p vo.RegisterInstanceParam) (bool, error) {
	f.reg = p
	return true, nil
}

// DeregisterInstance 记录注销参数供测试断言。
func (f *fakeNaming) DeregisterInstance(p vo.DeregisterInstanceParam) (bool, error) {
	f.dereg = p
	return true, nil
}

// GetService 返回当前模拟实例快照。
func (f *fakeNaming) GetService(_ vo.GetServiceParam) (model.Service, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return model.Service{Hosts: f.hosts}, nil
}

// Subscribe 保存回调并累计订阅次数。
func (f *fakeNaming) Subscribe(p *vo.SubscribeParam) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subscribe = p
	f.subCount++
	return nil
}

// Unsubscribe 累计 SDK 收到的退订次数。
func (f *fakeNaming) Unsubscribe(_ *vo.SubscribeParam) error {
	f.unsubCount++
	return nil
}

// publish 更新实例快照，再触发订阅回调。
func (f *fakeNaming) publish(hosts []model.Instance) {
	f.mu.Lock()
	f.hosts = hosts
	callback := f.subscribe.SubscribeCallback
	f.mu.Unlock()
	callback(hosts, nil)
}

// TestRegistrationRoundTrip 验证双端口通过一条实例记录发布，并可还原及注销。
func TestRegistrationRoundTrip(t *testing.T) {
	f := &fakeNaming{}
	r := &Registry{client: f, group: "VIDEOWEB"}
	ctx := context.Background()
	s := &registry.ServiceInstance{Name: "vw_gateway", Version: "test",
		Endpoints: []string{"http://10.0.0.1:8001", "grpc://10.0.0.1:9000?isSecure=false"}}
	if err := r.Register(ctx, s); err != nil {
		t.Fatal(err)
	}
	p := f.reg
	if p.ServiceName != s.Name || p.Ip != "10.0.0.1" || p.Port != 9000 || p.GroupName != "VIDEOWEB" || !p.Ephemeral {
		t.Fatalf("注册参数错误: %+v", p)
	}
	f.hosts = []model.Instance{{InstanceId: "registered", Healthy: true, Enable: true, Weight: 1, Metadata: p.Metadata},
		{InstanceId: "unhealthy", Healthy: false, Enable: true, Weight: 1, Metadata: p.Metadata},
		{InstanceId: "invalid", Healthy: true, Enable: true, Weight: 1}}
	got, err := r.GetService(ctx, s.Name)
	if err != nil || len(got) != 1 || !got[0].Equal(&registry.ServiceInstance{
		ID: "registered", Name: s.Name, Version: s.Version, Metadata: p.Metadata, Endpoints: s.Endpoints,
	}) {
		t.Fatalf("发现结果错误: %+v, %v", got, err)
	}
	if err := r.Deregister(ctx, s); err != nil {
		t.Fatal(err)
	}
	if f.dereg.Ip != p.Ip || f.dereg.Port != p.Port || f.dereg.ServiceName != p.ServiceName || !f.dereg.Ephemeral {
		t.Fatalf("注销参数错误: %+v", f.dereg)
	}
}

// TestSharedWatcherLastInstanceGone 验证共享订阅、空实例列表和最后一次退订。
func TestSharedWatcherLastInstanceGone(t *testing.T) {
	f := &fakeNaming{hosts: []model.Instance{{InstanceId: "pod", Healthy: true, Enable: true, Weight: 1,
		Metadata: map[string]string{endpointsMetadata: `["grpc://10.0.0.1:9001"]`}}}}
	r := &Registry{client: f, group: "VIDEOWEB", subscriptions: make(map[string]*subscription)}
	ctx := context.Background()
	first, err := r.Watch(ctx, "videoweb.user.service")
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.Watch(ctx, "videoweb.user.service")
	if err != nil {
		t.Fatal(err)
	}
	watchers := []registry.Watcher{first, second}
	for _, w := range watchers {
		list, err := w.Next()
		if err != nil || len(list) != 1 {
			t.Fatalf("首批实例: %v, %v", list, err)
		}
	}
	if f.subCount != 1 {
		t.Fatalf("订阅次数为 %d", f.subCount)
	}
	if err := first.Stop(); err != nil || f.unsubCount != 0 {
		t.Fatalf("首个 watcher 退出: %v, %d", err, f.unsubCount)
	}
	f.publish(nil)
	if list, err := second.Next(); err != nil || len(list) != 0 {
		t.Fatalf("最后实例下线: %v, %v", list, err)
	}
	if err := second.Stop(); err != nil || f.unsubCount != 1 {
		t.Fatalf("最后一个 watcher 退出: %v, %d", err, f.unsubCount)
	}
}
